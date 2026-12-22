package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
	"github.com/open-conduit/open-conduit/storage"
)

// Outline is the wiring of a configuration with no opaque config and no
// references: what GET /config shows of it.
type Outline struct {
	Connections []OutlineConnection `json:"connections"`
	Scopes      []OutlineScope      `json:"scopes"`
}

type OutlineConnection struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type OutlineScope struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Parent     string   `json:"parent_id,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	Bindings   []string `json:"bindings,omitempty"`
	Routes     []string `json:"routes,omitempty"`
}

// outline reads a config document's wiring: connection IDs and types, scope
// IDs and names, entry types, binding and route names.
func outline(doc map[string]any) Outline {
	out := Outline{Connections: []OutlineConnection{}, Scopes: []OutlineScope{}}
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	list := func(v any) []map[string]any {
		var out []map[string]any
		items, _ := v.([]any)
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	for _, c := range list(doc["connections"]) {
		out.Connections = append(out.Connections, OutlineConnection{ID: str(c, "id"), Type: str(c, "type")})
	}
	for _, s := range list(doc["scopes"]) {
		o := OutlineScope{ID: str(s, "id"), Name: str(s, "name"), Parent: str(s, "parent_id")}
		for _, e := range list(s["extensions"]) {
			o.Extensions = append(o.Extensions, str(e, "name")+" ("+str(e, "type")+")")
		}
		for _, b := range list(s["bindings"]) {
			o.Bindings = append(o.Bindings, str(b, "name")+" ("+str(b, "executor")+")")
		}
		for _, r := range list(s["routes"]) {
			o.Routes = append(o.Routes, str(r, "name")+" ("+str(r, "handler")+")")
		}
		out.Scopes = append(out.Scopes, o)
	}
	return out
}

// touched are the scopes and connections a change set's changes reach.
func touched(cs changeSet) (scopes, connections map[string]bool) {
	scopes, connections = map[string]bool{}, map[string]bool{}
	var edits []edit
	for _, c := range cs.Changes {
		edits = append(edits, c.Edits...)
	}
	for _, e := range edits {
		parts := strings.Split(e.Pointer, "/")
		if len(parts) < 2 {
			continue
		}
		id := ""
		if len(parts) >= 3 {
			id = strings.ReplaceAll(strings.ReplaceAll(parts[2], "~1", "/"), "~0", "~")
		}
		if id == "-" || id == "" {
			// An appended scope or connection: its own id says which.
			var v struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(e.Value, &v)
			id = v.ID
		}
		switch parts[1] {
		case "scopes":
			scopes[id] = true
		case "connections":
			connections[id] = true
		}
	}
	return scopes, connections
}

// parseRead reads setup.read's input; no input at all names nothing.
func parseRead(data []byte) (readInput, error) {
	var in readInput
	if len(bytes.TrimSpace(data)) == 0 {
		return in, nil
	}
	err := decode(data, &in, "{scopes?, connections?}, each a list of IDs")
	return in, err
}

// inFull are the scopes and connections of doc to show in full, by
// "scopes/ID" and "connections/ID", redacted: those the call names and those
// cs touches. An ID the call names that doc doesn't have is refused, not as
// not_found, which the host reads as its own and answers with a 403.
func inFull(doc map[string]any, cs changeSet, in readInput) (map[string]json.RawMessage, error) {
	scopes, connections := touched(cs)
	full := map[string]json.RawMessage{}
	for _, k := range []struct {
		kind, one string
		touched   map[string]bool
		named     []string
	}{{"scopes", "scope", scopes, in.Scopes}, {"connections", "connection", connections, in.Connections}} {
		ids := []string{}
		items, _ := doc[k.kind].([]any)
		for _, it := range items {
			m, _ := it.(map[string]any)
			id, _ := m["id"].(string)
			ids = append(ids, id)
			if k.touched[id] || slices.Contains(k.named, id) {
				b, _ := json.Marshal(m)
				full[k.kind+"/"+id] = redact("/"+k.kind+"/-", b)
			}
		}
		for _, id := range k.named {
			if !slices.Contains(ids, id) {
				return nil, refuse("unknown_"+k.one, "no %s %q in the configuration with the approved changes; its %s are: %s", k.one, id, k.kind, strings.Join(ids, ", "))
			}
		}
	}
	return full, nil
}

// read returns what a session may read of the configuration: the outline of
// the candidate (the base plus the approved changes), its settings, and in
// full the scopes and connections the call names or the change set touches,
// each redacted (secret_refs values become [redacted]). Nothing else of the
// config.
func (t *Tools) read(ctx context.Context, a extension.Authority, in domain.Payload) (domain.Payload, error) {
	input, err := parseRead(in.Data)
	if err != nil {
		return domain.Payload{}, err
	}
	base, err := t.o.Config.Base(ctx)
	if err != nil {
		return domain.Payload{}, refuse("unavailable", "the configuration can't be read now")
	}
	var text []byte
	var w domain.Work
	var cs changeSet
	var st map[string]string
	if err = t.o.Store.Transact(ctx, storage.Guard{Now: t.o.Now()}, func(tx storage.Tx) error {
		var err error
		if w, err = t.session(tx, a); err != nil {
			return err
		}
		if cs, err = t.changeSetFor(ctx, tx, w, base); err != nil {
			return err
		}
		if st, err = states(tx, w, cs); err != nil {
			return err
		}
		cand, _, _ := candidate(ctx, t.o.Config, cs, st)
		text = cand.Text
		return nil
	}); err != nil {
		return domain.Payload{}, err
	}
	var doc map[string]any
	if json.Unmarshal(text, &doc) != nil {
		return domain.Payload{}, refuse("unavailable", "the configuration can't be read now")
	}
	full, err := inFull(doc, cs, input)
	if err != nil {
		return domain.Payload{}, err
	}
	changes := []map[string]any{}
	for _, c := range cs.Changes {
		changes = append(changes, map[string]any{"change": c.ID, "title": c.Title, "state": st[c.ID], "edits": c.redacted()})
	}
	settings, _ := json.Marshal(doc["settings"])
	out := map[string]any{"generation": cs.BaseGeneration, "outline": outline(doc), "settings": json.RawMessage(settings), "changes": changes,
		"note": "this is the configuration with the approved changes; the scopes and connections you name, and those your changes touch, are shown in full, reference text redacted. Read a scope in full before you propose a change to it"}
	out["session"] = sessionInfo(doc, w)
	out["probes"] = probeInfos(t.probes(ctx, a.ScopeID))
	if len(full) > 0 {
		out["full"] = full
	}
	if looksLikeSecret(out) {
		return domain.Payload{}, refuse("looks_like_secret", "the configuration holds text that looks like a secret; ask the operator to replace it with a reference")
	}
	return payload(SchemaTool, out), nil
}

// modelEnv are the variables through which Claude Code takes a model
// credential.
var modelEnv = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}

// Credential is a model credential the session itself runs with: a secret
// its scope gives a reference for, already stored, which the session
// proposes for the work scope rather than asking the operator for it again.
// Only the name is shown: reference text never reaches the extension.
type Credential struct {
	Secret string `json:"secret"`
	// For is what takes it: a Claude Code variable (ANTHROPIC_API_KEY), or
	// chat-completions for an endpoint's bearer token.
	For     string `json:"for"`
	BaseURL string `json:"base_url,omitempty"`
}

// sessionInfo is what setup.read says of the session itself: the executor
// it runs on and the model credentials it runs with, from its scope's
// setup binding in the config document doc (the operator's grants for the
// session included). Reference text stays out.
func sessionInfo(doc map[string]any, w domain.Work) map[string]any {
	var s Session
	if w.Context.Schema == SchemaContext {
		_ = json.Unmarshal(w.Context.Data, &s)
	}
	out := map[string]any{"executor": s.Executor, "credentials": []Credential{}}
	if s.Model != "" {
		out["model"] = s.Model
	}
	var scope map[string]any
	items, _ := doc["scopes"].([]any)
	for _, it := range items {
		if m, _ := it.(map[string]any); m != nil && m["id"] == string(w.ScopeID) {
			scope = m
		}
	}
	if scope == nil {
		return out
	}
	maps := func(v any) []map[string]any {
		var out []map[string]any
		list, _ := v.([]any)
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	strs := func(v any) []string {
		var out []string
		list, _ := v.([]any)
		for _, it := range list {
			if s, ok := it.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	name := ""
	for _, r := range maps(scope["routes"]) {
		if r["handler"] == Type {
			name, _ = r["binding"].(string)
			break
		}
	}
	var b map[string]any
	for _, m := range maps(scope["bindings"]) {
		if m["name"] == name {
			b = m
		}
	}
	if b == nil {
		return out
	}
	executor, _ := b["executor"].(string)
	out["executor"] = executor
	refs, _ := scope["secret_refs"].(map[string]any)
	config, _ := b["config"].(map[string]any)
	names := strs(b["secret_names"])
	for _, g := range maps(b["grants"]) {
		if gn, _ := g["name"].(string); slices.Contains(s.Grants, gn) {
			names = append(names, strs(g["secret_names"])...)
		}
	}
	var creds []Credential
	add := func(c Credential) {
		if _, ok := refs[c.Secret]; ok && slices.Contains(names, c.Secret) && !slices.ContainsFunc(creds, func(x Credential) bool { return x.Secret == c.Secret }) {
			creds = append(creds, c)
		}
	}
	switch executor {
	case ChatCompletions:
		if key, _ := config["api_key_secret"].(string); key != "" {
			url, _ := config["base_url"].(string)
			add(Credential{Secret: key, For: ChatCompletions, BaseURL: url})
		}
	case Executor:
		env, _ := config["secret_env"].(map[string]any)
		for _, n := range names {
			v, _ := env[n].(string)
			if v == "" {
				v = strings.ToUpper(strings.ReplaceAll(n, "-", "_"))
			}
			if slices.Contains(modelEnv, v) {
				add(Credential{Secret: n, For: v})
			}
		}
	}
	if len(creds) > 0 {
		out["credentials"] = creds
	}
	return out
}

package setup

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
)

func TestValidate(t *testing.T) {
	if ValidateExtension(nil, nil) != nil || ValidateExtension(json.RawMessage(`{}`), nil) != nil || ValidateRoute(nil, nil) != nil {
		t.Fatal("refused an empty config")
	}
	if ValidateExtension(nil, []string{"token"}) == nil || ValidateExtension(json.RawMessage(`{"x":1}`), nil) == nil || ValidateRoute(json.RawMessage(`{"x":1}`), nil) == nil {
		t.Fatal("accepted secrets or unknown fields")
	}
}

func routeIn(e domain.Event, w *domain.Work) extension.RouteInput {
	return extension.RouteInput{Event: domain.AcceptedEvent{Event: e}, Work: w, Route: domain.Route{Name: Type, Handler: Type, Binding: "agent"},
		Scope: domain.Scope{ID: "setup", Bindings: []domain.Binding{{Name: "agent", Executor: ChatCompletions}}}}
}

func TestRoute(t *testing.T) {
	key := SessionKey("setup", "abc")
	start := domain.Event{Type: TypeStart, Source: extension.ActionSource, CorrelationKey: &key, Data: payload(SchemaStart, Start{Model: "sonnet"})}
	d, err := Route{}.Match(context.Background(), routeIn(start, nil))
	if err != nil || !d.Match || d.Kind != WorkKind || d.CreateID != "setup/setup/abc" || d.Display == nil || d.Context.Schema != SchemaContext || string(d.Context.Data) != `{"model":"sonnet","executor":"chat-completions"}` || d.Grants != nil {
		t.Fatalf("start: %+v %v", d, err)
	}
	granted := start
	granted.Data = payload(SchemaStart, Start{Model: "sonnet", Grants: []string{"shell"}})
	if d, err := (Route{}).Match(context.Background(), routeIn(granted, nil)); err != nil || strings.Join(d.Grants, ",") != "shell" {
		t.Fatalf("a session started with a shell: %+v %v", d, err)
	}
	asked := start
	asked.Data = payload(SchemaStart, Start{Opening: "Add acme/web"})
	if d, err := (Route{}).Match(context.Background(), routeIn(asked, nil)); err != nil || string(d.Context.Data) != `{"text":"Add acme/web","executor":"chat-completions"}` {
		t.Fatalf("a session started with a request: %+v %v", d, err)
	}
	session := &domain.Work{ID: d.CreateID, Kind: WorkKind, ScopeID: "setup", CorrelationKeys: []domain.CorrelationKey{key}}
	other := &domain.Work{ID: "x", Kind: "github.issue", ScopeID: "setup"}
	elsewhere := SessionKey("eng", "abc")
	agent := domain.Event{Type: TypeMessage, Source: "execution/x", CorrelationKey: &key}
	for name, c := range map[string]struct {
		e     domain.Event
		w     *domain.Work
		match bool
	}{
		"message":              {domain.Event{Type: TypeMessage, Source: extension.ActionSource, CorrelationKey: &key}, session, true},
		"answer":               {domain.Event{Type: TypeAnswer, Source: extension.ActionSource, CorrelationKey: &key}, session, true},
		"the agent's own":      {agent, session, false},
		"a second start":       {start, session, false},
		"a message unowned":    {domain.Event{Type: TypeMessage, Source: extension.ActionSource, CorrelationKey: &key}, nil, false},
		"other Work's key":     {domain.Event{Type: TypeMessage, Source: extension.ActionSource, CorrelationKey: &key}, other, false},
		"another scope's key":  {domain.Event{Type: TypeStart, Source: extension.ActionSource, CorrelationKey: &elsewhere, Data: start.Data}, nil, false},
		"a start with no key":  {domain.Event{Type: TypeStart, Source: extension.ActionSource, Data: start.Data}, nil, false},
		"a posted start event": {domain.Event{Type: TypeStart, Source: "core.manual", CorrelationKey: &key, Data: start.Data}, nil, false},
	} {
		d, err := Route{}.Match(context.Background(), routeIn(c.e, c.w))
		if err != nil || d.Match != c.match || d.Reason == "" {
			t.Errorf("%s: %+v %v", name, d, err)
		}
	}
}

// TestRouteWakes: what the operator says, a rejection and the apply wake the
// session from any wait, only a message renews spent retries, and an
// approval is recorded without becoming input.
func TestRouteWakes(t *testing.T) {
	key := SessionKey("setup", "abc")
	session := &domain.Work{ID: WorkID("setup", "abc"), Kind: WorkKind, ScopeID: "setup", CorrelationKeys: []domain.CorrelationKey{key}}
	for name, c := range map[string]struct {
		typ, source string
		data        domain.Payload
		wake, renew bool
		deliver     extension.RouteDelivery
	}{
		"a message":              {typ: TypeMessage, wake: true, renew: true},
		"an answer":              {typ: TypeAnswer, wake: true},
		"an approval":            {typ: TypeDecision, data: payload(SchemaDecision, Decision{Changes: []string{"c1"}, Decision: StateApproved}), deliver: extension.DeliverNone},
		"a rejection":            {typ: TypeDecision, data: payload(SchemaDecision, Decision{Changes: []string{"c1"}, Decision: StateRejected}), wake: true},
		"an unreadable decision": {typ: TypeDecision, wake: true},
		"a validation":           {typ: TypeChecks},
		"the apply":              {typ: TypeApplied, source: Type, wake: true},
	} {
		if c.source == "" {
			c.source = extension.ActionSource
		}
		d, err := Route{}.Match(context.Background(), routeIn(domain.Event{Type: c.typ, Source: c.source, CorrelationKey: &key, Data: c.data}, session))
		if err != nil || !d.Match || d.Wake != c.wake || d.Renew != c.renew || d.Deliver != c.deliver {
			t.Errorf("%s: %+v %v", name, d, err)
		}
	}
	// A wait that listed setup.decision could take an approval the host
	// hasn't routed yet for its wake.
	if slices.Contains(askWakes, TypeDecision) || slices.Contains(applyWakes, TypeDecision) {
		t.Errorf("a wait lists setup.decision: %v %v", askWakes, applyWakes)
	}
}

// TestRouteTitles: a session is titled with the first line of what the
// operator asked for, at the start or in their first message or answer, and
// keeps it.
func TestRouteTitles(t *testing.T) {
	key := SessionKey("setup", "abc")
	match := func(typ, schema string, data any, w *domain.Work) *domain.WorkDisplay {
		t.Helper()
		e := domain.Event{Type: typ, Source: extension.ActionSource, CorrelationKey: &key, Data: payload(schema, data)}
		d, err := Route{}.Match(context.Background(), routeIn(e, w))
		if err != nil || !d.Match {
			t.Fatalf("%s: %+v %v", typ, d, err)
		}
		if err := extension.ValidateDisplay(d.Display); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		return d.Display
	}
	start := func(opening string) *domain.WorkDisplay {
		t.Helper()
		return match(TypeStart, SchemaStart, Start{Opening: opening}, nil)
	}
	long := strings.Repeat("请", extension.MaxDisplayTitle)
	for opening, want := range map[string]string{
		"":                               "Setup session",
		" \n\t":                          "Setup session",
		"Add acme/web":                   "Add acme/web",
		"\nAdd acme/web\nand acme/api\n": "Add acme/web",
		long:                             extension.Clip(long, extension.MaxDisplayTitle),
	} {
		if d := start(opening); d == nil || d.Title != want {
			t.Errorf("a start with %q: %+v", opening, d)
		}
	}

	session := func(d *domain.WorkDisplay) *domain.Work {
		return &domain.Work{ID: WorkID("setup", "abc"), Kind: WorkKind, ScopeID: "setup", CorrelationKeys: []domain.CorrelationKey{key}, Display: d}
	}
	say := func(text string, w *domain.Work) *domain.WorkDisplay {
		t.Helper()
		return match(TypeMessage, SchemaMessage, Message{Role: RoleOperator, Text: text}, w)
	}
	first := say("Add acme/web\nplease", session(start("")))
	if first == nil || first.Title != "Add acme/web" {
		t.Fatalf("the first message: %+v", first)
	}
	if d := say("And acme/api", session(first)); d != nil {
		t.Errorf("a later message retitled the session: %+v", d)
	}
	if d := say("And acme/api", session(start("Add acme/web"))); d != nil {
		t.Errorf("a message retitled a session started with a request: %+v", d)
	}
	answered := match(TypeAnswer, SchemaAnswer, Answer{Answer: "Triage issues\nin acme/web"}, session(start("")))
	if answered == nil || answered.Title != "Triage issues" {
		t.Fatalf("the first answer: %+v", answered)
	}
	if d := say("And acme/api", session(answered)); d != nil {
		t.Errorf("a message retitled a session titled with an answer: %+v", d)
	}
	if d := match(TypeAnswer, SchemaAnswer, Answer{Answer: "2"}, session(first)); d != nil {
		t.Errorf("an answer retitled a session titled with a message: %+v", d)
	}
	if d := match(TypeAnswer, SchemaAnswer, Answer{Answer: "The secret token is stored.", Secret: "token"}, session(start(""))); d != nil {
		t.Errorf("a stored secret titled the session: %+v", d)
	}
}

func TestModelsAndChoose(t *testing.T) {
	scope := domain.Scope{ID: "setup",
		Routes:   []domain.Route{{Name: "other", Handler: "github", Binding: "run"}, {Name: "setup", Handler: Type, Binding: "agent"}},
		Bindings: []domain.Binding{{Name: "run"}, {Name: "agent", Config: domain.Payload{Data: json.RawMessage(`{"models":["opus","sonnet"]}`)}}}}
	if got := strings.Join(Models(scope), ","); got != "opus,sonnet" {
		t.Fatalf("models: %q", got)
	}
	if Models(domain.Scope{}) != nil {
		t.Fatal("models without a setup route")
	}
	for in, want := range map[string]string{"2": "sonnet", "Opus": "opus", " sonnet ": "sonnet"} {
		if got, ok := choose(Models(scope), in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "0", "3", "haiku"} {
		if got, ok := choose(Models(scope), in); ok {
			t.Errorf("%q chose %q", in, got)
		}
	}
}

// TestGrants: the setup binding's grants come from the scope the host
// sends, with nothing read from the configuration text.
func TestGrants(t *testing.T) {
	scope := domain.Scope{ID: "setup",
		Routes:   []domain.Route{{Name: "setup", Handler: Type, Binding: "agent"}},
		Bindings: []domain.Binding{{Name: "agent", Grants: []domain.BindingGrant{{Name: "shell", Label: "A shell"}}}}}
	if g := Grants(scope); len(g) != 1 || g[0].Name != "shell" || g[0].Label != "A shell" {
		t.Fatalf("grants: %+v", g)
	}
	if Grants(domain.Scope{}) != nil {
		t.Fatal("grants without a setup route")
	}
}

// TestParseStart: the start input names at most one model and +name for
// each grant to turn on; a model left out is the first offered.
func TestParseStart(t *testing.T) {
	models := []string{"opus", "sonnet"}
	grants := []domain.BindingGrant{{Name: "shell"}, {Name: "connectors"}}
	for in, want := range map[string]Start{
		"":                          {Model: "opus"},
		"sonnet":                    {Model: "sonnet"},
		"+shell":                    {Model: "opus", Grants: []string{"shell"}},
		"sonnet +connectors +Shell": {Model: "sonnet", Grants: []string{"connectors", "shell"}},
		"+shell sonnet +shell":      {Model: "sonnet", Grants: []string{"shell"}},
	} {
		got, err := parseStart(in, models, grants)
		if err != nil || got.Model != want.Model || strings.Join(got.Grants, ",") != strings.Join(want.Grants, ",") {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"haiku", "opus sonnet", "+web", "opus +"} {
		var oe *extension.OperationError
		if _, err := parseStart(in, models, grants); !errors.As(err, &oe) || !strings.Contains(oe.Message, "+shell") {
			t.Errorf("%q: %v", in, err)
		}
	}
	if s, err := parseStart("", nil, nil); err != nil || s.Model != "" || s.Grants != nil {
		t.Fatalf("no models or grants: %+v %v", s, err)
	}
}

func TestInvokeRefusesWithoutTheStore(t *testing.T) {
	w := domain.Work{ID: "x", Kind: "github.issue", ScopeID: "setup"}
	for name, c := range map[string]extension.ActionCall{
		"not the operator": {Action: ActionStart, Caller: extension.Caller{Kind: "slack_user", ID: "U1"}},
		"unknown action":   {Action: "apply", Caller: extension.LocalOperator},
		"start on Work":    {Action: ActionStart, Target: extension.ActionTarget{Work: &w}, Caller: extension.LocalOperator},
		"message, no Work": {Action: ActionMessage, Caller: extension.LocalOperator},
		"other Work":       {Action: ActionMessage, Target: extension.ActionTarget{Work: &w}, Input: "hi", Caller: extension.LocalOperator},
	} {
		var oe *extension.OperationError
		if _, err := (Actions{}).Invoke(context.Background(), c); !errors.As(err, &oe) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRenderEvent(t *testing.T) {
	for _, c := range []struct {
		e    domain.Event
		want string
	}{
		{domain.Event{Type: TypeStart, Data: payload(SchemaStart, Start{Model: "opus"})}, "started a setup session (on opus)"},
		{domain.Event{Type: TypeStart, Data: payload(SchemaStart, Start{Opening: "Add acme/web"})}, "work from that instead of asking what they want.\n\n### The operator says\nAdd acme/web"},
		{domain.Event{Type: TypeMessage, Data: payload(SchemaMessage, Message{Role: RoleOperator, Text: "use the work account"})}, "The operator says\nuse the work account"},
		{domain.Event{Type: TypeAnswer, Data: payload(SchemaAnswer, Answer{Question: "q", Answer: "octo/widgets"})}, "answered your question\nocto/widgets"},
	} {
		if got, ok := RenderEvent(c.e); !ok || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.e.Type, got)
		}
	}
	if got, _ := RenderEvent(domain.Event{Type: TypeStart, Data: payload(SchemaStart, Start{})}); strings.Contains(got, "operator says") {
		t.Errorf("a start with no request: %q", got)
	}
	if _, ok := RenderEvent(domain.Event{Type: TypeMessage, Data: payload(SchemaMessage, Message{Role: RoleAgent, Text: "hi"})}); ok {
		t.Error("rendered the agent's own message")
	}
}

func TestValidateBinding(t *testing.T) {
	ok := extension.RouteBinding{Executor: Executor, Operations: []string{"read_context", "wait", "declare_outcome", OpSay, OpAsk}, Config: json.RawMessage(`{"builtin_tools":[],"models":["opus"]}`)}
	if err := ValidateBinding(ok); err != nil {
		t.Fatalf("refused: %v", err)
	}
	// An executor that runs no process is judged by that, whatever its
	// name: the agent reaches the world only through the toolbelt.
	chat := extension.RouteBinding{Executor: ChatCompletions, Capabilities: domain.Capabilities{Toolbelt: "sdk", NoProcess: true}, Operations: ok.Operations,
		Config: json.RawMessage(`{"base_url":"https://openrouter.ai/api/v1","model":"m","models":["m"],"api_key_secret":"model-api-key"}`)}
	renamed := chat
	renamed.Executor = "my-chat-loop"
	for name, b := range map[string]extension.RouteBinding{"chat-completions": chat, "another no_process executor": renamed} {
		if err := ValidateBinding(b); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	for name, b := range map[string]extension.RouteBinding{
		"a shell":              {Executor: "shell", Capabilities: domain.Capabilities{Toolbelt: "cli"}, Config: json.RawMessage(`{"command":"true"}`)},
		"codex":                {Executor: "codex", Capabilities: domain.Capabilities{Toolbelt: "mcp", Sandbox: true}, Config: json.RawMessage(`{"builtin_tools":[],"sandbox":"read-only"}`)},
		"unregistered":         {Executor: ChatCompletions, Config: chat.Config},
		"no_process, more ops": {Executor: ChatCompletions, Capabilities: chat.Capabilities, Config: chat.Config, Operations: []string{"github.issue.comment"}},
		"built-in tools unset": {Executor: Executor, Config: json.RawMessage(`{}`)},
		"built-in tools on":    {Executor: Executor, Config: json.RawMessage(`{"builtin_tools":["Bash"]}`)},
		"an unreadable config": {Executor: Executor, Config: json.RawMessage(`[]`)},
		"another extension's":  {Executor: Executor, Config: ok.Config, Operations: []string{"github.issue.comment"}},
		"core emit":            {Executor: Executor, Config: ok.Config, Operations: []string{"emit"}},
		"core create_work":     {Executor: Executor, Config: ok.Config, Operations: []string{"create_work"}},
	} {
		if err := ValidateBinding(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestSecretRequestLimits: the reason fits the action's Detail.
func TestSecretRequestLimits(t *testing.T) {
	input := func(why string) domain.Payload {
		b, _ := json.Marshal(map[string]string{"name": "github-token", "why": why})
		return domain.Payload{Data: b}
	}
	var oe *extension.OperationError
	if _, err := (&Tools{}).askSecret(context.Background(), extension.Authority{}, input(strings.Repeat("x", maxSecretWhy+1))); !errors.As(err, &oe) || oe.Code != "invalid_input" {
		t.Fatalf("a reason over Detail's limit: %v", err)
	}
}

func TestInitSetup(t *testing.T) {
	r, err := Setup{}.Setup(context.Background(), nil, nil)
	if err != nil || len(r.Connections) != 0 || len(r.Next) == 0 {
		t.Fatalf("setup: %+v %v", r, err)
	}
	var scope struct {
		ID       string
		Bindings []struct {
			Executor   string
			Operations []string
			Config     json.RawMessage
			Grants     []struct{ Name string }
		}
		Routes []struct{ Handler, Binding string }
	}
	if err = json.Unmarshal(r.Scope, &scope); err != nil || scope.ID != DefaultScopeID || len(scope.Bindings) != 1 || len(scope.Routes) != 1 || scope.Routes[0].Handler != Type {
		t.Fatalf("scope: %s %v", r.Scope, err)
	}
	b := scope.Bindings[0]
	var names []string
	for _, g := range b.Grants {
		names = append(names, g.Name)
	}
	if strings.Join(names, ",") != "shell,connectors,model" {
		t.Errorf("the scope's binding offers %v", names)
	}
	if !strings.Contains(string(b.Config), `"strict_mcp":true`) {
		t.Errorf("the scope's agent loads MCP servers besides the toolbelt: %s", b.Config)
	}
	if err = ValidateBinding(extension.RouteBinding{Executor: b.Executor, Operations: b.Operations, Config: b.Config}); err != nil {
		t.Fatalf("the scope's own binding is refused: %v", err)
	}
	if r, err = (Setup{}).Setup(context.Background(), nil, []string{"--scope", "web-setup"}); err != nil || !strings.Contains(string(r.Scope), `"id":"web-setup"`) {
		t.Fatalf("--scope: %s %v", r.Scope, err)
	}
	// On an OpenAI-compatible endpoint: a chat-completions binding whose
	// models the start action offers, with a stored key it sends.
	r, err = Setup{}.Setup(context.Background(), nil, []string{"--base-url", "https://openrouter.ai/api/v1", "--models", "anthropic/claude-sonnet-4, openai/gpt-5"})
	if err != nil {
		t.Fatal(err)
	}
	var chat struct {
		Bindings []struct {
			Executor    string
			Operations  []string
			SecretNames []string `json:"secret_names"`
			Config      json.RawMessage
			Grants      []any
		}
		SecretRefs map[string]string `json:"secret_refs"`
	}
	if err = json.Unmarshal(r.Scope, &chat); err != nil || len(chat.Bindings) != 1 {
		t.Fatalf("chat scope: %s %v", r.Scope, err)
	}
	cb := chat.Bindings[0]
	if cb.Executor != ChatCompletions || strings.Join(cb.SecretNames, ",") != ChatSecret || chat.SecretRefs[ChatSecret] != "stored:"+ChatSecret || len(cb.Grants) != 0 ||
		string(cb.Config) != `{"api_key_secret":"model-api-key","args":"session","base_url":"https://openrouter.ai/api/v1","model":"anthropic/claude-sonnet-4","models":["anthropic/claude-sonnet-4","openai/gpt-5"],"playbook":"setup"}` {
		t.Fatalf("chat binding: %s", r.Scope)
	}
	if !strings.Contains(strings.Join(r.Summary, " "), "Secrets page") {
		t.Errorf("the summary doesn't say to store the key: %q", r.Summary)
	}
	if err = ValidateBinding(extension.RouteBinding{Executor: cb.Executor, Capabilities: domain.Capabilities{NoProcess: true}, Operations: cb.Operations, Config: cb.Config}); err != nil {
		t.Fatalf("the chat scope's own binding is refused: %v", err)
	}
	if got := Models(scopeOf(t, r.Scope)); strings.Join(got, ",") != "anthropic/claude-sonnet-4,openai/gpt-5" {
		t.Errorf("the start action offers %v", got)
	}
	r, err = Setup{}.Setup(context.Background(), nil, []string{"--base-url", "http://localhost:4000/v1", "--models", "llama", "--no-api-key"})
	if err != nil || strings.Contains(string(r.Scope), "api_key_secret") || !strings.Contains(string(r.Scope), `"secret_refs":{}`) {
		t.Fatalf("--no-api-key: %s %v", r.Scope, err)
	}
	if r, err = (Setup{}).Setup(context.Background(), nil, []string{"--base-url", "https://x.example/v1", "--models", "m", "--api-key-secret", "router-key"}); err != nil || !strings.Contains(string(r.Scope), `"router-key":"stored:router-key"`) {
		t.Fatalf("--api-key-secret: %s %v", r.Scope, err)
	}
	for _, args := range [][]string{{"--scope", "Bad ID"}, {"--scope"}, {"--force-ish"}, {"extra"}, {"--no-api-key", "extra"},
		{"--models", "m"}, {"--base-url", "https://x.example/v1"}, {"--base-url", "ftp://x.example", "--models", "m"},
		{"--base-url", "https://u:p@x.example/v1", "--models", "m"}, {"--base-url", "https://x.example/v1", "--models", "m", "--api-key-secret", "Bad"},
		{"--base-url", "https://x.example/v1", "--models", "m", "--api-key-secret", "k", "--no-api-key"}, {"--base-url", "https://x.example/v1", "--models", "a b"}} {
		if _, err = (Setup{}).Setup(context.Background(), nil, args); !errors.Is(err, extension.ErrSetupUsage) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// `init setup --help` explains every flag the usage line names, in its
// order, and the usage line names every flag the setup takes.
func TestInitSetupFlags(t *testing.T) {
	info := Setup{}.SetupInfo()
	named := regexp.MustCompile(`--[a-z][a-z0-9-]*`).FindAllString(info.Usage, -1)
	var explained []string
	for _, f := range info.Flags {
		explained = append(explained, "--"+f.Name)
		if strings.TrimSpace(f.Summary) == "" {
			t.Errorf("--%s has no summary", f.Name)
		}
		// The help shows the value a flag takes as the usage line does.
		if f.Value != "" && !strings.Contains(info.Usage, "--"+f.Name+" "+f.Value) {
			t.Errorf("--%s takes %s, which the usage line doesn't say: %s", f.Name, f.Value, info.Usage)
		}
	}
	if want := []string{"--scope", "--base-url", "--models", "--api-key-secret", "--no-api-key"}; !slices.Equal(named, want) || !slices.Equal(explained, want) {
		t.Errorf("the usage line names %v and the help explains %v, want %v", named, explained, want)
	}
}

// scopeOf is the domain scope of a config scope's bindings and routes, as
// the host hands it to the extension.
func scopeOf(t *testing.T, raw json.RawMessage) domain.Scope {
	t.Helper()
	var c struct {
		Bindings []struct {
			Name, Executor string
			Config         json.RawMessage
		}
		Routes []struct{ Name, Handler, Binding string }
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	var s domain.Scope
	for _, b := range c.Bindings {
		s.Bindings = append(s.Bindings, domain.Binding{Name: b.Name, Executor: b.Executor, Config: domain.Payload{Data: b.Config}})
	}
	for _, r := range c.Routes {
		s.Routes = append(s.Routes, domain.Route{Name: r.Name, Handler: r.Handler, Binding: r.Binding})
	}
	return s
}

// The note names each secret to store and where, and any failure other than
// the secret not being stored.
func TestStoreFirst(t *testing.T) {
	for _, c := range []struct {
		missing []extension.UnresolvedSecret
		want    string
	}{
		{[]extension.UnresolvedSecret{{Name: "openrouter", Code: "stored_missing"}},
			"Store `openrouter` on the Secrets page first: a setup session's model can't answer without it."},
		{[]extension.UnresolvedSecret{{Name: "a", Code: "unknown_secret"}, {Name: "b", Code: "env_missing"}, {Name: "c"}},
			"Store `a`, `b` (env_missing) and `c` on the Secrets page first: a setup session's model can't answer without them."},
	} {
		if got := storeFirst(c.missing); got != c.want {
			t.Errorf("storeFirst(%+v) = %q", c.missing, got)
		}
	}
}

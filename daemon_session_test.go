package setup_test

// The setup package in the real daemon: extensiontest builds Open Conduit
// at the version go.mod pins, installs the package built from this
// repository, and runs each session's agent as a scripted stand-in for the
// Claude Code CLI (FakeClaude). The setup route refuses any binding but
// Claude Code with its built-in tools off, so these tests give their own
// config rather than the generated scope.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	setup "github.com/open-conduit/extension-setup"
	"github.com/open-conduit/open-conduit/client"
	"github.com/open-conduit/open-conduit/extension"
	"github.com/open-conduit/open-conduit/extensiontest"
)

// setupBinding is a setup session's agent: Claude Code (binary, keeping
// its state under root) with its built-in tools off and only the operations
// a session may have, offering a shell the operator may turn on for one
// session.
func setupBinding(root, binary string) map[string]any {
	return map[string]any{"name": "agent", "executor": "claude-code", "requires": map[string]any{"toolbelt": "mcp", "inject": true, "resume": true},
		"operations": []string{"read_context", "wait", "declare_outcome", "setup.say", "setup.ask"}, "secret_names": []any{},
		"config": map[string]any{"binary": binary, "playbook": "-", "builtin_tools": []string{}, "model": "opus", "models": []string{"opus", "sonnet"}, "cold_turns": "resume",
			"env": map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(root, "claude-config")}},
		"grants": []any{map[string]any{"name": "shell", "label": "A shell", "config": map[string]any{"builtin_tools": []string{"Bash"}}}}}
}

// setupDaemonConfig is a scope with a `setup` entry and route bound to
// binding.
func setupDaemonConfig(binding map[string]any) []byte {
	ops := binding["operations"]
	cfg := map[string]any{
		"version": 1, "settings": map[string]any{}, "connections": []any{},
		"scopes": []any{map[string]any{
			"id": "setup", "name": "Setup",
			"authorization": map[string]any{"connections": []string{}, "operations": ops, "read_scopes": []any{}},
			"bindings":      []any{binding},
			"routes": []any{map[string]any{"name": "setup", "handler": "setup", "binding": "agent", "active_policy": "inject",
				"unsupported_fallback": "queue", "error_fallback": "queue", "config": map[string]any{}}},
			"extensions":  []any{map[string]any{"name": "setup", "type": "setup", "secret_names": []any{}, "config": map[string]any{}}},
			"secret_refs": map[string]any{},
		}},
	}
	b, _ := json.Marshal(cfg)
	return b
}

// TestDaemonSetupSession drives a setup session through the composed
// daemon: the operator starts it from the scope on the model they chose,
// the agent's message and question arrive as typed Events on its Work, a
// message typed instead of an answer resumes it as the reply, and the
// answer to the question it asks again resumes it once more. The shell the operator turned on is in every turn.
// An agent with a shell for every session is refused.
func TestDaemonSetupSession(t *testing.T) {
	fake := t.TempDir()
	// The first turn says hello and asks a question; the message that
	// wakes it gets an answer and the question again; the answer to that
	// finishes.
	ask := extensiontest.Call{Operation: "setup.ask", RequestID: "repo", Input: map[string]any{"question": "Which repository?", "choices": []string{"octo/widgets", "octo/gadgets"}}}
	claude, err := extensiontest.FakeClaude(fake,
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{
			{Operation: "setup.say", RequestID: "hello", Input: map[string]any{"text": "Claude Code is installed and signed in."}},
			ask,
		}},
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{
			{Operation: "setup.say", RequestID: "noted", Input: map[string]any{"text": "Noted: the work account."}},
			{Operation: "setup.ask", RequestID: "repo-again", Input: ask.Input},
		}},
		extensiontest.Turn{State: "finished"},
	)
	if err != nil {
		t.Fatal(err)
	}
	d := extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: setupDaemonConfig(setupBinding(fake, claude.Path))})
	c := d.Client()
	ctx := context.Background()
	for name, b := range map[string]map[string]any{
		"a shell": {"name": "agent", "executor": "shell", "requires": map[string]any{"toolbelt": "cli"}, "operations": []string{"read_context"},
			"secret_names": []any{}, "config": map[string]any{"command": "true"}},
		// A sandbox still lets the agent run commands and read files.
		"codex in a read-only sandbox": {"name": "agent", "executor": "codex", "requires": map[string]any{"toolbelt": "mcp"}, "operations": []string{"read_context"},
			"secret_names": []any{}, "config": map[string]any{"sandbox": "read-only"}},
		"built-in tools on": func() map[string]any {
			b := setupBinding(fake, claude.Path)
			delete(b["config"].(map[string]any), "builtin_tools")
			return b
		}(),
	} {
		if _, err := c.ValidateConfig(ctx, setupDaemonConfig(b)); err == nil || !strings.Contains(err.Error(), "binding_refused") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if cfg, err := c.Config(ctx); err != nil || len(cfg.Scopes) != 1 || len(cfg.Scopes[0].Bindings) != 1 || len(cfg.Scopes[0].Bindings[0].Grants) != 1 || cfg.Scopes[0].Bindings[0].Grants[0].Label != "A shell" {
		t.Fatalf("the config view's grants: %+v %v", cfg, err)
	}
	scope := client.ActionTarget{ScopeID: "setup"}
	ids := func(target client.ActionTarget) string {
		acts, _ := c.Actions(ctx, target)
		var out []string
		for _, a := range acts {
			if a.Provider == "setup" {
				out = append(out, a.ID)
			}
		}
		return strings.Join(out, ",")
	}
	if got := ids(scope); got != "start" {
		t.Fatalf("scope actions: %q", got)
	}
	// The setup extension declares its page: a session of setup.session
	// work, started by the start action through the setup route, whose
	// binding offers the shell grant (above).
	pages, err := c.Pages(ctx)
	if err != nil || len(pages) != 1 {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	if p := pages[0]; p.Extension != "setup" || p.ID != "setup" || p.Title != "Setup" || p.WorkKind != "setup.session" || p.Start != "start" || p.Route != "setup" {
		t.Fatalf("the setup page: %+v", p)
	}
	if _, err := c.InvokeAction(ctx, scope, "setup", "start", "sonnet +web", "bad-start"); err == nil || !strings.Contains(err.Error(), "+shell") {
		t.Fatalf("a grant the binding doesn't offer: %v", err)
	}
	res, err := c.InvokeAction(ctx, scope, "setup", "start", "sonnet +shell", "start")
	if err != nil || res.Event.Type != "setup.start" || !strings.HasPrefix(res.Event.RoutedWorkID, "setup/setup/") {
		t.Fatalf("start: %+v %v", res, err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	work := func() client.Work {
		w, _ := c.Work(ctx, session.WorkID)
		return w
	}
	if w := work(); w.Kind != "setup.session" || w.Display == nil || w.Display.Title != "Setup session" || w.Context == nil || string(w.Context.Data) != `{"model":"sonnet","grants":["shell"],"executor":"claude-code"}` {
		t.Fatalf("session: %+v", w)
	}
	if got := ids(scope); got != "" {
		t.Fatalf("a second start is offered while the session is open: %q", got)
	}
	d.Until("the agent parked on its question", 30*time.Second, func() bool { return work().State == "waiting" && ids(session) == "answer,message" })

	events := func(typ string) []client.Event {
		page, _ := c.Events(ctx, url.Values{"work_id": {session.WorkID}, "type": {typ}})
		return page.Items
	}
	said, asked := events("setup.message"), events("setup.question")
	if len(said) != 1 || !strings.Contains(string(said[0].Data.Data), "signed in") || said[0].CorrelationKey != nil {
		t.Fatalf("said: %+v", said)
	}
	if len(asked) != 1 || !strings.Contains(string(asked[0].Data.Data), `"choices":["octo/widgets","octo/gadgets"]`) {
		t.Fatalf("asked: %+v", asked)
	}
	// The session draws itself as panels: a conversation of the agent's
	// message, then its question with the choices (the answer action,
	// above, answers it), and the model and access the operator chose.
	panels, err := c.Panels(ctx, session)
	if err != nil || len(panels) != 2 || panels[0].ID != "conversation" || panels[1].ID != "session" {
		t.Fatalf("panels: %s %v", mustJSONString(panels), err)
	}
	var messages []client.PanelMessage
	for _, s := range panels[0].Sections {
		messages = append(messages, s.Messages...)
	}
	if len(messages) != 2 || messages[0].From != "agent" || !strings.Contains(messages[0].Text, "signed in") {
		t.Fatalf("the conversation: %s", mustJSONString(messages))
	}
	if q := messages[1]; q.Label != "Assistant asks" || q.Text != "Which repository?" || strings.Join(q.Choices, ",") != "octo/widgets,octo/gadgets" || q.Chosen != "" {
		t.Fatalf("the question: %s", mustJSONString(q))
	}
	if got := mustJSONString(panels[1].Sections); !strings.Contains(got, `{"name":"Model","value":"sonnet"}`) || !strings.Contains(got, `{"name":"Extra access","value":"A shell"}`) {
		t.Fatalf("the session's panel: %s", got)
	}

	if _, err = c.InvokeAction(ctx, session, "setup", "message", "I use the work account.", "msg"); err != nil {
		t.Fatalf("message: %v", err)
	}
	// The message is the reply: it wakes the session, which answers and
	// asks again.
	d.Until("the message woke the session, which asked again", 30*time.Second, func() bool {
		return len(claude.Turns()) == 2 && work().State == "waiting" && ids(session) == "answer,message"
	})
	// Choices are suggestions, so only a blank answer is refused.
	if _, err = c.InvokeAction(ctx, session, "setup", "answer", "   ", "bad"); err == nil || !strings.Contains(err.Error(), "invalid_input") {
		t.Fatalf("invalid answer: %v", err)
	}
	if _, err = c.InvokeAction(ctx, session, "setup", "answer", "2", "answer"); err != nil {
		t.Fatalf("answer: %v", err)
	}
	d.Until("the session finished", 30*time.Second, func() bool { return work().State == "completed" })
	turns := claude.Turns()
	if len(turns) != 3 {
		t.Fatalf("turns: %+v", turns)
	}
	if w := work(); w.Display == nil || w.Display.Title != "I use the work account." {
		t.Fatalf("the session isn't titled with the first message: %+v", w.Display)
	}
	if resumed := turns[1].Input; !strings.Contains(resumed, "The operator says") || !strings.Contains(resumed, "work account") {
		t.Fatalf("resumed by the message with: %s", resumed)
	}
	if resumed := turns[2].Input; !strings.Contains(resumed, "answered your question") || !strings.Contains(resumed, "octo/gadgets") || strings.Contains(resumed, "work account") {
		t.Fatalf("resumed by the answer with: %s", resumed)
	}
	for _, turn := range turns {
		if line := strings.Join(turn.Args, " "); !strings.Contains(line, "--model sonnet") || !strings.Contains(line, " --tools Bash") {
			t.Fatalf("a turn ran with: %s", line)
		}
	}
	if got := ids(scope); got != "start" {
		t.Fatalf("scope actions once the session ended: %q", got)
	}
}

// TestDaemonSecretRequest: the agent asks for a secret by name, the operator
// stores it through the action's contract, and the agent is resumed knowing
// only the name. The canary value is in no Event, panel, turn or daemon log.
func TestDaemonSecretRequest(t *testing.T) {
	const canary = "canary-value-7f3a91d2"
	fake := t.TempDir()
	claude, err := extensiontest.FakeClaude(fake,
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{
			{Operation: "setup.ask_secret", RequestID: "token", Input: map[string]any{"name": "github-token", "why": "The GitHub connection needs a token."}},
		}},
		extensiontest.Turn{State: "finished"},
	)
	if err != nil {
		t.Fatal(err)
	}
	binding := setupBinding(fake, claude.Path)
	binding["operations"] = []string{"read_context", "wait", "declare_outcome", "setup.say", "setup.ask", "setup.ask_secret"}
	d := extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: setupDaemonConfig(binding)})
	c := d.Client()
	ctx := context.Background()
	res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", "opus", "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	offered := func() (client.Action, bool) {
		acts, _ := c.Actions(ctx, session)
		for _, a := range acts {
			if a.Provider == "setup" && a.ID == "secret" {
				return a, true
			}
		}
		return client.Action{}, false
	}
	d.Until("the agent asked for the secret", 30*time.Second, func() bool { _, ok := offered(); return ok })
	if a, _ := offered(); a.Secret != "github-token" || a.Prompt == "" {
		t.Fatalf("the action: %+v", a)
	}
	// A value sent as either action's input is refused, and not repeated.
	for _, action := range []string{"secret", "answer"} {
		if _, err = c.InvokeAction(ctx, session, "setup", action, canary, "bad-"+action); err == nil || strings.Contains(err.Error(), canary) {
			t.Fatalf("%s took the value as input: %v", action, err)
		}
	}
	if _, err = c.SetSecret(ctx, "github-token", canary, "file"); err != nil {
		t.Fatalf("store: %v", err)
	}
	if _, err = c.InvokeAction(ctx, session, "setup", "secret", "github-token", "stored"); err != nil {
		t.Fatalf("secret: %v", err)
	}
	d.Until("the session finished", 30*time.Second, func() bool {
		w, _ := c.Work(ctx, session.WorkID)
		return w.State == "completed"
	})
	turns := claude.Turns()
	if len(turns) != 2 || !strings.Contains(turns[1].Input, "github-token") {
		t.Fatalf("turns: %+v", turns)
	}
	if w, err := c.Work(ctx, session.WorkID); err != nil || w.Display == nil || w.Display.Title != "Setup session" {
		t.Fatalf("a stored secret titled the session: %+v %v", w.Display, err)
	}
	page, err := c.Events(ctx, url.Values{"work_id": {session.WorkID}})
	if err != nil {
		t.Fatal(err)
	}
	panels, err := c.Panels(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"events": mustJSONString(page.Items), "panels": mustJSONString(panels), "turns": mustJSONString(turns), "log": d.Log()} {
		if strings.Contains(got, canary) {
			t.Errorf("the secret's value is in the %s", name)
		}
	}
}

// TestDaemonModelCredential runs the scope first run writes, with no value
// stored. A session without the model grant runs and has no API key. Once
// the operator stores the key, a session with the grant gets it in its
// environment, and the value is in no Event, panel, turn or daemon log.
func TestDaemonModelCredential(t *testing.T) {
	const canary = "canary-model-key-52c8e1"
	fake := t.TempDir()
	claude, err := extensiontest.FakeClaude(fake, extensiontest.Turn{State: "finished"}, extensiontest.Turn{State: "finished"})
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in records only whether the session got the key.
	seen := filepath.Join(fake, "seen")
	wrapper := filepath.Join(fake, "claude-wrapper")
	script := "#!/bin/sh\nif [ \"$ANTHROPIC_API_KEY\" = '" + canary + "' ]; then echo key >> '" + seen + "'; else echo none >> '" + seen + "'; fi\nexec '" + claude.Path + "' \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var scope map[string]any
	if err := json.Unmarshal(setup.Scope("setup"), &scope); err != nil {
		t.Fatal(err)
	}
	binding := scope["bindings"].([]any)[0].(map[string]any)
	binding["requires"] = map[string]any{"toolbelt": "mcp", "inject": true, "resume": true}
	config := binding["config"].(map[string]any)
	config["binary"], config["playbook"], config["cold_turns"] = wrapper, "-", "resume"
	config["env"] = map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(fake, "claude-config")}
	file, _ := json.Marshal(map[string]any{"version": 1, "settings": map[string]any{}, "connections": []any{}, "scopes": []any{scope}})

	d := extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: file})
	c := d.Client()
	ctx := context.Background()
	run := func(input, key string) string {
		t.Helper()
		res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", input, key)
		if err != nil {
			t.Fatalf("start %q: %v", input, err)
		}
		id := res.Event.RoutedWorkID
		d.Until("the session finished", 30*time.Second, func() bool {
			w, _ := c.Work(ctx, id)
			return w.State == "completed"
		})
		return id
	}
	first := run("opus", "without")
	if _, err := c.SetSecret(ctx, setup.ModelSecret, canary, "file"); err != nil {
		t.Fatalf("store: %v", err)
	}
	second := run("opus +model", "with")
	got, err := os.ReadFile(seen)
	if err != nil || strings.Join(strings.Fields(string(got)), ",") != "none,key" {
		t.Fatalf("what the sessions got: %q %v", got, err)
	}
	for _, id := range []string{first, second} {
		page, err := c.Events(ctx, url.Values{"work_id": {id}})
		if err != nil {
			t.Fatal(err)
		}
		panels, err := c.Panels(ctx, client.ActionTarget{WorkID: id})
		if err != nil {
			t.Fatal(err)
		}
		for name, s := range map[string]string{"events": mustJSONString(page.Items), "panels": mustJSONString(panels), "turns": mustJSONString(claude.Turns()), "log": d.Log()} {
			if strings.Contains(s, canary) {
				t.Errorf("the key is in the %s", name)
			}
		}
	}
}

// TestDaemonChatSetupSession runs a session to its end on the
// chat-completions executor, which runs no process, against a fake
// OpenAI-compatible endpoint, with the scope `init setup --base-url`
// writes: the binding check takes it for its no_process, every request uses
// the model the operator chose from the binding's models and sends the key,
// read_context says which executor the session runs on, and the agent's
// message arrives as on Claude Code.
func TestDaemonChatSetupSession(t *testing.T) {
	const key = "sk-setup-chat-9d2e"
	chat := newFakeChat(t,
		chatCall("c1", "read_context", `{}`),
		chatCall("c2", "setup_say", `{"text":"I run on a Chat Completions endpoint, so there is no Claude Code to check."}`),
		chatCall("c3", "declare_outcome", `{"kind":"completed","summary":"said hello"}`),
	)
	d := chatDaemon(t, chat, key)
	c := d.Client()
	ctx := context.Background()

	res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", "fake-b", "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	work := func() client.Work {
		w, _ := c.Work(ctx, session.WorkID)
		return w
	}
	if w := work(); w.Context == nil || string(w.Context.Data) != `{"model":"fake-b","executor":"chat-completions"}` {
		t.Fatalf("session: %+v", w)
	}
	d.Until("the session finished", 30*time.Second, func() bool { return work().State == "completed" })
	page, _ := c.Events(ctx, url.Values{"work_id": {session.WorkID}, "type": {"setup.message"}})
	if len(page.Items) != 1 || !strings.Contains(string(page.Items[0].Data.Data), "Chat Completions endpoint") {
		t.Fatalf("said: %+v", page.Items)
	}

	got := chat.requests()
	if len(got) != 3 {
		t.Fatalf("requests: %d", len(got))
	}
	for i, r := range got {
		if r.Model != "fake-b" || r.Auth != "Bearer "+key {
			t.Errorf("request %d: model %q, auth %q", i, r.Model, r.Auth)
		}
		if !slices.Contains(r.Tools, "setup_ask") || slices.ContainsFunc(r.Tools, func(n string) bool {
			return !strings.HasPrefix(n, "setup_") && !slices.Contains([]string{"read_context", "wait", "declare_outcome"}, n)
		}) {
			t.Errorf("request %d offered %v", i, r.Tools)
		}
	}
	if !strings.Contains(got[1].Messages, `\"executor\":\"chat-completions\"`) {
		t.Errorf("read_context didn't say the executor: %s", got[1].Messages)
	}
	if strings.Contains(d.Log(), key) {
		t.Error("the key is in the daemon log")
	}
}

// TestDaemonStartWithARequest: the start action offers an opening message,
// and one of as many characters as the host allows, in a script whose
// characters take three bytes each, starts a session. It is in the session's
// context, the first request to the model and the conversation, as the
// operator's first message.
func TestDaemonStartWithARequest(t *testing.T) {
	chat := newFakeChat(t, chatCall("c1", "declare_outcome", `{"kind":"completed","summary":"done"}`))
	d := chatDaemon(t, chat, "sk-setup-request")
	c := d.Client()
	ctx := context.Background()
	scope := client.ActionTarget{ScopeID: "setup"}
	acts, err := c.Actions(ctx, scope)
	if err != nil || !slices.ContainsFunc(acts, func(a client.Action) bool {
		return a.Provider == "setup" && a.ID == "start" && a.Opening == "What do you want to set up?"
	}) {
		t.Fatalf("start asks for no opening message: %+v %v", acts, err)
	}
	const lead = "让 Slack 助手在 acme/web 中提交代码"
	opening := lead + strings.Repeat("请", extension.MaxActionOpening-utf8.RuneCountInString(lead))
	res, err := c.InvokeActionOpening(ctx, scope, "setup", "start", "fake-b", opening, "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	var w client.Work
	d.Until("the session finished", 30*time.Second, func() bool {
		w, _ = c.Work(ctx, session.WorkID)
		return w.State == "completed"
	})
	var started setup.Session
	if w.Context == nil || json.Unmarshal(w.Context.Data, &started) != nil || started.Opening != opening || started.Model != "fake-b" {
		t.Fatalf("the session's context: %+v", w.Context)
	}
	if want := extension.Clip(opening, extension.MaxDisplayTitle); w.Display == nil || w.Display.Title != want {
		t.Fatalf("the session isn't titled with the request: %+v", w.Display)
	}
	if got := chat.requests(); len(got) != 1 || !strings.Contains(got[0].Messages, opening) {
		t.Fatalf("the request didn't reach the first turn whole: %d requests", len(got))
	}
	panels, err := c.Panels(ctx, session)
	if err != nil || len(panels) != 2 {
		t.Fatalf("panels: %+v %v", panels, err)
	}
	if m := panels[0].Sections[0].Messages; len(m) != 1 || m[0].From != "operator" || !strings.HasPrefix(m[0].Text, lead) {
		t.Fatalf("the conversation: %s", mustJSONString(m))
	}
}

// TestDaemonChatSetupAsk: a session on chat-completions asks a question,
// parks until the operator answers, and resumes with the answer in its
// conversation; it then asks for a secret, parks until the operator stores
// it, and resumes knowing only the name, then finishes. The endpoint is
// asked nothing while the session waits, and the secret's value is in no
// Event, panel, request or daemon log.
func TestDaemonChatSetupAsk(t *testing.T) {
	const key, canary = "sk-setup-chat-4b71", "canary-chat-secret-e83c05"
	chat := newFakeChat(t,
		chatCall("c1", "setup_ask", `{"question":"Which repository?","choices":["octo/widgets","octo/gadgets"]}`),
		chatCall("c2", "setup_ask_secret", `{"name":"github-token","why":"The GitHub connection needs a token."}`),
		chatCall("c3", "declare_outcome", `{"kind":"completed","summary":"asked and was answered"}`),
	)
	d := chatDaemon(t, chat, key)
	c := d.Client()
	ctx := context.Background()

	res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", "fake-a", "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	work := func() client.Work {
		w, _ := c.Work(ctx, session.WorkID)
		return w
	}
	offered := func() []string {
		acts, _ := c.Actions(ctx, session)
		var out []string
		for _, a := range acts {
			if a.Provider == "setup" {
				out = append(out, a.ID)
			}
		}
		return out
	}
	// The question parks the session: the executor ends its turn on
	// setup.ask rather than asking the model on.
	d.Until("the agent parked on its question", 30*time.Second, func() bool {
		return work().State == "waiting" && slices.Contains(offered(), "answer")
	})
	if n := len(chat.requests()); n != 1 {
		t.Fatalf("the endpoint was asked %d times before the answer", n)
	}
	if _, err = c.InvokeAction(ctx, session, "setup", "answer", "octo/gadgets", "answer"); err != nil {
		t.Fatalf("answer: %v", err)
	}
	// The negative control: a session that doesn't resume never asks the
	// endpoint again, and one that resumed without the wake doesn't carry
	// the answer.
	d.Until("the agent asked for the secret", 30*time.Second, func() bool {
		return work().State == "waiting" && slices.Contains(offered(), "secret")
	})
	got := chat.requests()
	if len(got) != 2 || !strings.Contains(got[1].Messages, "octo/gadgets") {
		t.Fatalf("the answer didn't reach the model: %d requests, %+v", len(got), got)
	}
	if _, err = c.InvokeAction(ctx, session, "setup", "secret", canary, "bad-secret"); err == nil || strings.Contains(err.Error(), canary) {
		t.Fatalf("secret took the value as input: %v", err)
	}
	if _, err = c.SetSecret(ctx, "github-token", canary, "file"); err != nil {
		t.Fatalf("store: %v", err)
	}
	if _, err = c.InvokeAction(ctx, session, "setup", "secret", "github-token", "stored"); err != nil {
		t.Fatalf("secret: %v", err)
	}
	d.Until("the session finished", 30*time.Second, func() bool { return work().State == "completed" })

	got = chat.requests()
	if len(got) != 3 || !strings.Contains(got[2].Messages, "github-token") {
		t.Fatalf("the stored secret's name didn't reach the model: %d requests, %+v", len(got), got)
	}
	for i, r := range got {
		if r.Model != "fake-a" || r.Auth != "Bearer "+key {
			t.Errorf("request %d: model %q, auth %q", i, r.Model, r.Auth)
		}
	}
	page, err := c.Events(ctx, url.Values{"work_id": {session.WorkID}})
	if err != nil {
		t.Fatal(err)
	}
	panels, err := c.Panels(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"events": mustJSONString(page.Items), "panels": mustJSONString(panels), "requests": mustJSONString(got), "log": d.Log()} {
		if strings.Contains(s, canary) {
			t.Errorf("the secret's value is in the %s", name)
		}
	}
	if strings.Contains(d.Log(), key) {
		t.Error("the endpoint's key is in the daemon log")
	}
}

// chatRequest is what a fake Chat Completions endpoint was sent.
type chatRequest struct {
	Auth, Model string
	Tools       []string
	// Functions are the tools' function definitions, by name.
	Functions map[string]json.RawMessage
	Messages  string
}

// fakeChat is an OpenAI-compatible Chat Completions endpoint that answers
// each request with the next scripted reply and records what it was sent.
type fakeChat struct {
	*httptest.Server
	mu      sync.Mutex
	got     []chatRequest
	replies []string
}

func newFakeChat(t *testing.T, replies ...string) *fakeChat {
	f := &fakeChat{replies: replies}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Model string `json:"model"`
			Tools []struct {
				Function json.RawMessage `json:"function"`
			} `json:"tools"`
			Messages json.RawMessage `json:"messages"`
		}
		_ = json.Unmarshal(raw, &body)
		req := chatRequest{Auth: r.Header.Get("Authorization"), Model: body.Model, Messages: string(body.Messages), Functions: map[string]json.RawMessage{}}
		for _, tool := range body.Tools {
			var fn struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(tool.Function, &fn)
			req.Tools = append(req.Tools, fn.Name)
			req.Functions[fn.Name] = tool.Function
		}
		f.mu.Lock()
		f.got = append(f.got, req)
		reply := `{"error":{"message":"script exhausted"}}`
		if len(f.replies) > 0 {
			reply, f.replies = f.replies[0], f.replies[1:]
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeChat) requests() []chatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

// chatCall is a Chat Completions reply that calls one tool.
func chatCall(id, name, args string) string {
	b, _ := json.Marshal(args)
	return `{"model":"x","choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + string(b) + `}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`
}

// chatDaemon runs the daemon on the scope `init setup --base-url` writes for
// chat, with the key in the environment rather than the store and no
// playbook text.
func chatDaemon(t *testing.T, chat *fakeChat, key string) *extensiontest.Instance {
	return chatScopeDaemon(t, setup.Endpoint{BaseURL: chat.URL + "/v1", Models: []string{"fake-a", "fake-b"}, Secret: "router"},
		map[string]any{"router": "env:SETUP_CHAT_KEY"}, "SETUP_CHAT_KEY="+key)
}

// chatScopeDaemon runs the daemon on the scope `init setup --base-url`
// writes for e, with no playbook text; refs, when given, replace its
// secret_refs.
func chatScopeDaemon(t *testing.T, e setup.Endpoint, refs map[string]any, env ...string) *extensiontest.Instance {
	var scope map[string]any
	if err := json.Unmarshal(setup.ChatScope("setup", e), &scope); err != nil {
		t.Fatal(err)
	}
	if refs != nil {
		scope["secret_refs"] = refs
	}
	binding := scope["bindings"].([]any)[0].(map[string]any)
	binding["config"].(map[string]any)["playbook"] = "-"
	file, _ := json.Marshal(map[string]any{"version": 1, "settings": map[string]any{}, "connections": []any{}, "scopes": []any{scope}})
	return extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: file, Env: env})
}

// toolResult is the content of the tool message answering call id in a
// Chat Completions request's messages.
func toolResult(t *testing.T, messages, id string) string {
	var list []struct {
		Role       string `json:"role"`
		ToolCallID string `json:"tool_call_id"`
		Content    any    `json:"content"`
	}
	if err := json.Unmarshal([]byte(messages), &list); err != nil {
		t.Fatalf("messages: %v", err)
	}
	for _, m := range list {
		if m.Role == "tool" && m.ToolCallID == id {
			if s, ok := m.Content.(string); ok {
				return s
			}
			return mustJSONString(m.Content)
		}
	}
	t.Fatalf("no result for %s in %s", id, messages)
	return ""
}

// TestDaemonCredentialOnce: a session started with the stored model key
// learns from setup.read which secret its credential is, without the
// reference, and proposes that secret for the work scope. The operator
// stored it once, on the Secrets page, and is never asked for it again.
func TestDaemonCredentialOnce(t *testing.T) {
	fake := t.TempDir()
	turn := extensiontest.Turn{State: "finished", Calls: []extensiontest.Call{
		{Operation: "setup.read", RequestID: "r1", Input: map[string]any{}},
		{Operation: "setup.propose", RequestID: "p1", Input: map[string]any{"title": "Set up the Work project", "edits": []any{map[string]any{"op": "add", "pointer": "/scopes/-",
			"value": map[string]any{"id": "work", "name": "Work", "secret_refs": map[string]any{setup.ModelSecret: "stored:" + setup.ModelSecret}}}},
			"why": "this machine has no Claude login, so the project's agent uses the key you stored for this session"}},
	}}
	claude, err := extensiontest.FakeClaude(fake, turn, turn)
	if err != nil {
		t.Fatal(err)
	}
	var scope map[string]any
	if err := json.Unmarshal(setup.Scope("setup"), &scope); err != nil {
		t.Fatal(err)
	}
	binding := scope["bindings"].([]any)[0].(map[string]any)
	binding["requires"] = map[string]any{"toolbelt": "mcp", "inject": true, "resume": true}
	config := binding["config"].(map[string]any)
	config["binary"], config["playbook"], config["cold_turns"] = claude.Path, "-", "resume"
	config["env"] = map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(fake, "claude-config")}
	file, _ := json.Marshal(map[string]any{"version": 1, "settings": map[string]any{}, "connections": []any{}, "scopes": []any{scope}})
	d := extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: file})
	c := d.Client()
	ctx := context.Background()
	if _, err := c.SetSecret(ctx, setup.ModelSecret, "sk-ant-once", "file"); err != nil {
		t.Fatalf("store: %v", err)
	}
	// Without the grant the session runs on the Claude login and has no
	// credential of its own to offer.
	for n, input := range []string{"opus", "opus +model"} {
		res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", input, "start-"+strconv.Itoa(n))
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		id := res.Event.RoutedWorkID
		d.Until("the session finished", 30*time.Second, func() bool {
			w, _ := c.Work(ctx, id)
			return w.State == "completed"
		})
		played, _ := claude.Turn(n + 1)
		results := map[string]extensiontest.Result{}
		for _, r := range played.Results {
			results[r.RequestID] = r
		}
		var read struct {
			Data struct {
				Session struct {
					Executor    string
					Credentials []setup.Credential
				}
			}
		}
		want := []setup.Credential{}
		if input != "opus" {
			want = []setup.Credential{{Secret: setup.ModelSecret, For: "ANTHROPIC_API_KEY"}}
		}
		if err := json.Unmarshal([]byte(results["r1"].Text), &read); err != nil || read.Data.Session.Executor != "claude-code" || mustJSONString(read.Data.Session.Credentials) != mustJSONString(want) {
			t.Fatalf("%s: setup.read's session: %s %v", input, results["r1"].Text, err)
		}
		if strings.Contains(results["r1"].Text, "stored:") || results["p1"].IsError {
			t.Fatalf("%s: read %s, propose %+v", input, results["r1"].Text, results["p1"])
		}
		review, err := c.WorkConfigCandidate(ctx, id)
		if err != nil || len(review.Changes) != 1 || review.Changes[0].State != "proposed" {
			t.Fatalf("%s: the proposed change: %s %v", input, mustJSONString(review), err)
		}
		page, _ := c.Events(ctx, url.Values{"work_id": {id}})
		if all := mustJSONString(page.Items); strings.Contains(all, "stored:") || strings.Contains(all, "setup.question") {
			t.Fatalf("%s: an Event carries the reference, or the session asked: %s", input, all)
		}
	}
}

// TestDaemonChatCredentialOnce: a session on a chat-completions binding
// whose key the operator stored once learns from setup.read which secret
// that key is, what takes it and the endpoint's base URL, never the
// reference, and proposes that secret for the work scope without asking for
// it again. The negative control: a binding that takes no key lists no
// credential.
func TestDaemonChatCredentialOnce(t *testing.T) {
	const key = "sk-chat-once-71c4"
	for _, secret := range []string{"router", ""} {
		t.Run("secret="+secret, func(t *testing.T) {
			name := secret
			if name == "" {
				name = "unused"
			}
			chat := newFakeChat(t,
				chatCall("r1", "setup_read", `{}`),
				chatCall("p1", "setup_propose", mustJSONString(map[string]any{"title": "Set up the Work project", "edits": []any{map[string]any{"op": "add", "pointer": "/scopes/-",
					"value": map[string]any{"id": "work", "name": "Work", "secret_refs": map[string]any{name: "stored:" + name}}}},
					"why": "the project's agent uses the endpoint key you stored for this session"})),
				chatCall("c1", "declare_outcome", `{"kind":"completed","summary":"proposed the stored key"}`),
			)
			e := setup.Endpoint{BaseURL: chat.URL + "/v1", Models: []string{"fake-a"}, Secret: secret}
			d := chatScopeDaemon(t, e, nil)
			c := d.Client()
			ctx := context.Background()
			if _, err := c.SetSecret(ctx, name, key, "file"); err != nil {
				t.Fatalf("store: %v", err)
			}
			res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", "fake-a", "start")
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			id := res.Event.RoutedWorkID
			d.Until("the session finished", 30*time.Second, func() bool {
				w, _ := c.Work(ctx, id)
				return w.State == "completed"
			})
			got := chat.requests()
			if len(got) != 3 {
				t.Fatalf("requests: %d", len(got))
			}
			wantAuth := ""
			if secret != "" {
				wantAuth = "Bearer " + key
			}
			for i, r := range got {
				if r.Auth != wantAuth {
					t.Errorf("request %d: auth %q", i, r.Auth)
				}
			}
			text := toolResult(t, got[1].Messages, "r1")
			// The executor hands the agent the operation's data itself.
			var read struct {
				Session struct {
					Executor    string
					Credentials []setup.Credential
				}
			}
			want := []setup.Credential{}
			if secret != "" {
				want = []setup.Credential{{Secret: secret, For: setup.ChatCompletions, BaseURL: chat.URL + "/v1"}}
			}
			if err := json.Unmarshal([]byte(text), &read); err != nil || read.Session.Executor != setup.ChatCompletions || mustJSONString(read.Session.Credentials) != mustJSONString(want) {
				t.Fatalf("setup.read's session: %s %v", text, err)
			}
			if strings.Contains(text, "stored:") || strings.Contains(text, key) {
				t.Fatalf("setup.read carries the reference or the key: %s", text)
			}
			if secret == "" {
				return
			}
			if p := toolResult(t, got[2].Messages, "p1"); strings.Contains(strings.ToLower(p), "error") {
				t.Fatalf("propose: %s", p)
			}
			review, err := c.WorkConfigCandidate(ctx, id)
			if err != nil || len(review.Changes) != 1 || review.Changes[0].State != "proposed" {
				t.Fatalf("the proposed change: %s %v", mustJSONString(review), err)
			}
			page, _ := c.Events(ctx, url.Values{"work_id": {id}})
			if all := mustJSONString(page.Items); strings.Contains(all, "stored:") || strings.Contains(all, "setup.question") || strings.Contains(all, key) {
				t.Fatalf("an Event carries the reference or the key, or the session asked: %s", all)
			}
			if strings.Contains(d.Log(), key) {
				t.Error("the key is in the daemon log")
			}
		})
	}
}

func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// isStatus reports whether err is the management API's answer with status.
func isStatus(err error, status int) bool {
	var api *client.Error
	return errors.As(err, &api) && api.Status == status
}

// TestDaemonStartNeedsTheModelKey: while the key a chat-completions setup
// binding sends isn't stored, the scope offers no start, says on a panel
// which secret to store and where, and refuses a start invoked anyway; once
// the operator stores it, start is offered and the note is gone. A scope
// with no reference for the key names it the same way.
func TestDaemonStartNeedsTheModelKey(t *testing.T) {
	ctx := context.Background()
	scope := client.ActionTarget{ScopeID: "setup"}
	held := func(t *testing.T, c *client.Client) {
		t.Helper()
		acts, err := c.Actions(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range acts {
			if a.Provider == "setup" {
				t.Errorf("offered %s without the key", a.ID)
			}
		}
		panels, err := c.Panels(ctx, scope)
		if err != nil || !strings.Contains(mustJSONString(panels), "Store `router` on the Secrets page first") {
			t.Errorf("the scope's panels: %s %v", mustJSONString(panels), err)
		}
		if _, err := c.InvokeAction(ctx, scope, "setup", "start", "fake-a", "start-anyway"); err == nil || !strings.Contains(err.Error(), "missing_secret") || !strings.Contains(err.Error(), "`router`") {
			t.Errorf("start without the key: %v", err)
		}
	}
	e := setup.Endpoint{BaseURL: "http://127.0.0.1:1/v1", Models: []string{"fake-a"}, Secret: "router"}
	c := chatScopeDaemon(t, e, nil).Client()
	held(t, c)
	if _, err := c.SetSecret(ctx, "router", "sk-start-needs-4b1e", "file"); err != nil {
		t.Fatalf("store: %v", err)
	}
	acts, err := c.Actions(ctx, scope)
	if err != nil || !slices.ContainsFunc(acts, func(a client.Action) bool { return a.Provider == "setup" && a.ID == "start" }) {
		t.Fatalf("start once the key is stored: %+v %v", acts, err)
	}
	if panels, err := c.Panels(ctx, scope); err != nil || strings.Contains(mustJSONString(panels), "Secrets page") {
		t.Fatalf("the note once the key is stored: %s %v", mustJSONString(panels), err)
	}
}

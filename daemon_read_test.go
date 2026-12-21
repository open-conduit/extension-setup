package setup_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	setup "github.com/open-conduit/extension-setup"
	"github.com/open-conduit/open-conduit/client"
	"github.com/open-conduit/open-conduit/extensiontest"
)

// TestDaemonReadScope: a session reads another scope and a connection in
// full by naming them, with only their references redacted and before it
// has proposed anything. A read that names nothing shows neither, and an
// ID the configuration doesn't have is refused with those it has.
func TestDaemonReadScope(t *testing.T) {
	chat := newFakeChat(t,
		chatCall("r1", "setup_read", `{}`),
		chatCall("r2", "setup_read", `{"scopes":["web"],"connections":["code"]}`),
		chatCall("r3", "setup_read", `{"scopes":["wbe"]}`),
		chatCall("c1", "declare_outcome", `{"kind":"completed","summary":"read"}`),
	)
	const key = "sk-read-scope"
	var own map[string]any
	if err := json.Unmarshal(setup.ChatScope("setup", setup.Endpoint{BaseURL: chat.URL + "/v1", Models: []string{"fake-a"}, Secret: "router"}), &own); err != nil {
		t.Fatal(err)
	}
	own["secret_refs"] = map[string]any{"router": "env:SETUP_CHAT_KEY"}
	own["bindings"].([]any)[0].(map[string]any)["config"].(map[string]any)["playbook"] = "-"
	var web map[string]any
	if err := json.Unmarshal(setup.ChatScope("web", setup.Endpoint{BaseURL: "http://127.0.0.1:1/web-endpoint", Models: []string{"web-model"}, Secret: "web-key"}), &web); err != nil {
		t.Fatal(err)
	}
	web["secret_refs"] = map[string]any{"web-key": "env:WEB_SCOPE_KEY"}
	file, _ := json.Marshal(map[string]any{"version": 1, "settings": map[string]any{}, "scopes": []any{own, web},
		"connections": []any{map[string]any{"id": "code", "type": "github", "config": map[string]any{"api_url": "http://127.0.0.1:1/code-api"},
			"secret_refs": map[string]any{"token": "env:CODE_TOKEN"}}}})
	d := extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: file,
		Env: []string{"SETUP_CHAT_KEY=" + key, "WEB_SCOPE_KEY=x", "CODE_TOKEN=x"}})
	c := d.Client()
	ctx := context.Background()
	res, err := c.InvokeAction(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", "fake-a", "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	d.Until("the session finished", 30*time.Second, func() bool {
		w, _ := c.Work(ctx, res.Event.RoutedWorkID)
		return w.State == "completed"
	})
	got := chat.requests()
	if len(got) != 4 {
		t.Fatalf("requests: %d", len(got))
	}
	full := func(call string, request int) (string, map[string]json.RawMessage) {
		text := toolResult(t, got[request].Messages, call)
		var read struct{ Full map[string]json.RawMessage }
		if err := json.Unmarshal([]byte(text), &read); err != nil {
			t.Fatalf("%s: %s %v", call, text, err)
		}
		return text, read.Full
	}
	if text, f := full("r1", 1); len(f) != 0 || !strings.Contains(text, `"web"`) {
		t.Errorf("a read naming nothing: %s", text)
	}
	text, f := full("r2", 2)
	if len(f) != 2 || !strings.Contains(string(f["scopes/web"]), "web-endpoint") || !strings.Contains(string(f["scopes/web"]), `"web-key":"[redacted]"`) ||
		!strings.Contains(string(f["connections/code"]), "code-api") || !strings.Contains(string(f["connections/code"]), `"token":"[redacted]"`) {
		t.Errorf("the named scope and connection: %s", text)
	}
	if strings.Contains(text, "WEB_SCOPE_KEY") || strings.Contains(text, "CODE_TOKEN") {
		t.Errorf("a read carries reference text: %s", text)
	}
	if text := toolResult(t, got[3].Messages, "r3"); !strings.Contains(text, "unknown_scope") || !strings.Contains(text, `no scope "wbe"`) || !strings.Contains(text, "setup, web") {
		t.Errorf("an unknown scope: %s", text)
	}
}

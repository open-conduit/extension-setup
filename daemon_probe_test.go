package setup_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	setup "github.com/open-conduit/extension-setup"
	"github.com/open-conduit/open-conduit/client"
)

// TestDaemonChatProbeHelp: a chat-completions session's tools carry their
// summaries and input schemas, so the model sees which fields setup.say,
// setup.ask and setup.probe take. A call shaped wrong is refused with what
// was wrong and, for a probe it names, the arguments that probe takes;
// setup.read lists every probe with its arguments; and a probe that fails
// says how, by code, in its result and its setup.probe event.
func TestDaemonChatProbeHelp(t *testing.T) {
	chat := newFakeChat(t,
		chatCall("p1", "setup_probe", `{"probe":"setup.fs.list","args":{"dir":["~"]},"why":"look around"}`),
		chatCall("r1", "setup_read", `{"args":{"scope":"setup"}}`),
		chatCall("r2", "setup_read", `{}`),
		chatCall("p2", "setup_probe", `{"probe":"setup.fs.list","args":{"folder":"~"},"why":"look around"}`),
		chatCall("p3", "setup_probe", `{"probe":"setup.fs.list","args":{"dir":"/"},"why":"look around"}`),
		chatCall("c1", "declare_outcome", `{"kind":"completed","summary":"looked"}`),
	)
	d := chatDaemon(t, chat, "sk-probe-help")
	c := d.Client()
	ctx := context.Background()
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
	if len(got) != 6 {
		t.Fatalf("requests: %d", len(got))
	}

	type function struct {
		Description string
		Parameters  struct {
			Properties map[string]struct {
				Description          string
				AdditionalProperties map[string]any
			}
			Required []string
		}
	}
	fn := func(name string) function {
		var f function
		if err := json.Unmarshal(got[0].Functions[name], &f); err != nil {
			t.Fatalf("%s: %s %v", name, got[0].Functions[name], err)
		}
		return f
	}
	for name, field := range map[string]string{"setup_say": "text", "setup_ask": "question", "setup_probe": "probe"} {
		f := fn(name)
		if f.Description == "" || strings.HasPrefix(f.Description, "The toolbelt operation") || !strings.Contains(strings.Join(f.Parameters.Required, ","), field) || f.Parameters.Properties[field].Description == "" {
			t.Errorf("%s's tool: %s", name, got[0].Functions[name])
		}
	}
	if args := fn("setup_probe").Parameters.Properties["args"]; args.AdditionalProperties["type"] != "string" || !strings.Contains(args.Description, "object") {
		t.Errorf("setup_probe's args: %+v", args)
	}

	for call, want := range map[string][]string{
		"p1": {"args must be an object whose values are all strings", "not a list", "setup.fs.list takes dir (required)"},
		"r1": {`there is no field "args"`, "give {scopes?, connections?}"},
		"p2": {`no argument "folder"`, "setup.fs.list takes dir (required)", "depth"},
		"p3": {`"code":"invalid_input"`, "under the home directory"},
	} {
		text := ""
		for _, r := range got[1:] {
			if strings.Contains(r.Messages, `"tool_call_id":"`+call+`"`) {
				text = toolResult(t, r.Messages, call)
				break
			}
		}
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in %s", call, w, text)
			}
		}
	}

	var read struct {
		Probes []setup.ProbeInfo
	}
	text := toolResult(t, got[3].Messages, "r2")
	if err := json.Unmarshal([]byte(text), &read); err != nil {
		t.Fatalf("setup.read: %s %v", text, err)
	}
	listed := map[string]setup.ProbeInfo{}
	for _, p := range read.Probes {
		listed[p.Name] = p
	}
	if p := listed["setup.fs.list"]; len(p.Args) != 2 || p.Args[0].Name != "dir" || !p.Args[0].Required || p.Args[1].Required {
		t.Errorf("setup.read's setup.fs.list: %+v (all: %s)", p, text)
	}
	if _, ok := listed["setup.tools"]; !ok {
		t.Errorf("setup.read's probes: %s", text)
	}

	page, _ := c.Events(ctx, url.Values{"work_id": {id}, "type": {"setup.probe"}})
	if len(page.Items) != 1 || !strings.Contains(string(page.Items[0].Data.Data), `"code":"invalid_input"`) {
		t.Fatalf("probe events: %s", mustJSONString(page.Items))
	}
}

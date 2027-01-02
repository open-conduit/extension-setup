package setup_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-conduit/open-conduit/client"
	"github.com/open-conduit/open-conduit/extensiontest"
)

// TestDaemonConversationNamesTheOperator: one operator (ada) starts a
// session with a request, approves a change, validates, writes a message,
// rejects another change and answers. Another (bob), who can only view,
// reads each of those lines as ada's; ada reads them as their own; and
// neither reads "You" in a line's text, or a name on what the assistant did.
func TestDaemonConversationNamesTheOperator(t *testing.T) {
	ask := func(id string) extensiontest.Call {
		return extensiontest.Call{Operation: "setup.ask", RequestID: id, Input: map[string]any{"question": "Which repository?"}}
	}
	d, claude := wakeDaemon(t,
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{
			proposeCall("c1", "/settings/reconcile_seconds", 600),
			proposeCall("c2", "/settings/max_active", 2),
			ask("ask-1"),
		}},
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{ask("ask-2")}},
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{ask("ask-3")}},
		extensiontest.Turn{State: "finished"},
	)
	ctx := context.Background()
	operator := func(name, role string) *client.Client {
		t.Helper()
		f, err := d.Client().AddOperator(ctx, name, role)
		if err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
		c, err := client.New(d.Socket(), f.Token)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	ada, bob := operator("ada", "admin"), operator("bob", "view")

	res, err := ada.InvokeActionOpening(ctx, client.ActionTarget{ScopeID: "setup"}, "setup", "start", "opus", "Check for new work less often", "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	// Each step leaves the session as it was or gives the agent its next
	// turn; either way it settles with turns turns played.
	settled := func(turns int, state string) {
		t.Helper()
		d.Until("turn "+strconv.Itoa(turns)+" to settle", 30*time.Second, func() bool {
			w, _ := ada.Work(ctx, session.WorkID)
			return len(claude.Turns()) == turns && w.State == state
		})
	}
	settled(1, "waiting")
	for _, step := range []struct {
		action, input string
		turns         int
		state         string
	}{
		{"approve_c1", "", 1, "waiting"},
		{"validate", "", 1, "waiting"},
		{"message", "the work account", 2, "waiting"},
		{"reject_c2", "not yet", 3, "waiting"},
		{"answer", "octo/widgets", 4, "completed"},
	} {
		if _, err := ada.InvokeAction(ctx, session, "setup", step.action, step.input, step.action); err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		settled(step.turns, step.state)
	}

	did := []string{
		"Check for new work less often",
		"Approved c1",
		"Validated the approved changes: 1 change, valid",
		"the work account",
		"Rejected c2: not yet",
		"octo/widgets",
	}
	for name, reader := range map[string]struct {
		c   *client.Client
		own bool
	}{"ada": {ada, true}, "bob": {bob, false}} {
		panels, err := reader.c.Panels(ctx, session)
		if err != nil || len(panels) == 0 || panels[0].ID != "conversation" {
			t.Fatalf("%s's panels: %s %v", name, mustJSONString(panels), err)
		}
		var named []string
		for _, m := range panels[0].Sections[0].Messages {
			if strings.Contains(m.Text, "You ") {
				t.Errorf("%s reads %q", name, m.Text)
			}
			if m.Author == "" && !m.Own {
				continue
			}
			named = append(named, m.Text)
			if m.Author != "ada" || m.Own != reader.own {
				t.Errorf("%s reads %q by %q, own %v", name, m.Text, m.Author, m.Own)
			}
		}
		if strings.Join(named, "\n") != strings.Join(did, "\n") {
			t.Errorf("%s reads these as an operator's: %q, want %q", name, named, did)
		}
	}
}

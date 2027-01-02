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

// A waiting setup session always answers its operator: whether it is
// parked on a question or on the apply, a message they type and a
// rejection each give it a turn, and the rejection of its last open change
// tells it nothing is left to apply.

// wakeDaemon is a daemon whose setup sessions' agent plays turns, with the
// operations to propose and wait on the apply.
func wakeDaemon(t *testing.T, turns ...extensiontest.Turn) (*extensiontest.Instance, *extensiontest.Claude) {
	t.Helper()
	fake := t.TempDir()
	claude, err := extensiontest.FakeClaude(fake, turns...)
	if err != nil {
		t.Fatal(err)
	}
	binding := setupBinding(fake, claude.Path)
	binding["operations"] = []string{"read_context", "wait", "declare_outcome", "setup.say", "setup.ask", "setup.propose", "setup.await_apply"}
	return extensiontest.Daemon(t, extensiontest.Package("."), extensiontest.Options{Config: setupDaemonConfig(binding)}), claude
}

// wakeSession starts a session on a wakeDaemon, and returns the session and
// whether its Work is parked (waiting) or done (completed).
func wakeSession(t *testing.T, turns ...extensiontest.Turn) (*extensiontest.Instance, *extensiontest.Claude, client.ActionTarget, func() bool) {
	t.Helper()
	d, claude := wakeDaemon(t, turns...)
	c := d.Client()
	res, err := c.InvokeAction(context.Background(), client.ActionTarget{ScopeID: "setup"}, "setup", "start", "opus", "start")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	session := client.ActionTarget{WorkID: res.Event.RoutedWorkID}
	settled := func() bool {
		w, _ := c.Work(context.Background(), session.WorkID)
		return w.State == "waiting" || w.State == "completed"
	}
	return d, claude, session, settled
}

func proposeCall(id, pointer string, value any) extensiontest.Call {
	return extensiontest.Call{Operation: "setup.propose", RequestID: id, Input: map[string]any{"title": "Change " + id, "why": "for the test",
		"edits": []any{map[string]any{"op": "add", "pointer": pointer, "value": value}}}}
}

// wakes invokes the operator's action on the parked session and returns
// the input of the turn it started (turn n), once that turn has parked the
// session again or finished it.
func wakes(t *testing.T, d *extensiontest.Instance, claude *extensiontest.Claude, session client.ActionTarget, settled func() bool, n int, action, input string) string {
	t.Helper()
	if _, err := d.Client().InvokeAction(context.Background(), session, "setup", action, input, "wake-"+strconv.Itoa(n)); err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	var turn extensiontest.TurnRecord
	d.Until("turn "+strconv.Itoa(n)+" after "+action, 30*time.Second, func() bool {
		var ok bool
		turn, ok = claude.Turn(n)
		return ok && settled()
	})
	return turn.Input
}

func TestDaemonQuestionWakesOnMessageAndRejection(t *testing.T) {
	ask := func(id string) extensiontest.Call {
		return extensiontest.Call{Operation: "setup.ask", RequestID: id, Input: map[string]any{"question": "Which repository?"}}
	}
	d, claude, session, settled := wakeSession(t,
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{
			proposeCall("c1", "/settings/reconcile_seconds", 600),
			proposeCall("c2", "/settings/max_active", 2),
			ask("ask-1"),
		}},
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{ask("ask-2")}},
		extensiontest.Turn{State: "help", Calls: []extensiontest.Call{ask("ask-3")}},
		extensiontest.Turn{State: "finished"},
	)
	d.Until("the agent parked on its question", 30*time.Second, func() bool { return len(claude.Turns()) == 1 && settled() })

	if in := wakes(t, d, claude, session, settled, 2, "message", "scopes can create work - why didn't we do that?"); !strings.Contains(in, "The operator says") || !strings.Contains(in, "scopes can create work") {
		t.Fatalf("the message resumed the question with: %s", in)
	}
	if in := wakes(t, d, claude, session, settled, 3, "reject_c1", "not that"); !strings.Contains(in, "rejected c1") || !strings.Contains(in, "not that") || strings.Contains(in, "No change of yours is left") {
		t.Fatalf("the rejection resumed the question with: %s", in)
	}
	if in := wakes(t, d, claude, session, settled, 4, "reject_c2", ""); !strings.Contains(in, "rejected c2") || !strings.Contains(in, "No change of yours is left") || !strings.Contains(in, "ask what they want next") {
		t.Fatalf("the last rejection resumed the question with: %s", in)
	}
}

func TestDaemonApplyWaitWakesOnMessageAndRejection(t *testing.T) {
	await := func(id string) extensiontest.Call {
		return extensiontest.Call{Operation: "setup.await_apply", RequestID: id, Input: map[string]any{}}
	}
	d, claude, session, settled := wakeSession(t,
		extensiontest.Turn{State: "review", Calls: []extensiontest.Call{
			// Nothing proposed yet, so nothing to wait for.
			await("too-soon"),
			proposeCall("c1", "/settings/reconcile_seconds", 600),
			proposeCall("c2", "/settings/max_active", 2),
			await("await-1"),
		}},
		extensiontest.Turn{State: "review", Calls: []extensiontest.Call{await("await-2")}},
		extensiontest.Turn{State: "review", Calls: []extensiontest.Call{await("await-3")}},
		extensiontest.Turn{State: "finished", Calls: []extensiontest.Call{await("await-4")}},
	)
	d.Until("the agent parked on the apply", 30*time.Second, func() bool { return len(claude.Turns()) == 1 && settled() })
	first, _ := claude.Turn(1)
	if r := first.Results[0]; !r.IsError || !strings.Contains(r.Text, "nothing_to_apply") {
		t.Fatalf("a wait for the apply with nothing proposed: %+v", r)
	}
	if r := first.Results[3]; r.IsError || !strings.Contains(r.Text, `"c1"`) || !strings.Contains(r.Text, `"c2"`) {
		t.Fatalf("the wait for the apply: %+v", r)
	}

	if in := wakes(t, d, claude, session, settled, 2, "message", "answer godammit"); !strings.Contains(in, "The operator says") || !strings.Contains(in, "answer godammit") {
		t.Fatalf("the message resumed the apply wait with: %s", in)
	}
	if in := wakes(t, d, claude, session, settled, 3, "reject_c1", ""); !strings.Contains(in, "rejected c1") || strings.Contains(in, "No change of yours is left") {
		t.Fatalf("the rejection resumed the apply wait with: %s", in)
	}
	in := wakes(t, d, claude, session, settled, 4, "reject_c2", "")
	if !strings.Contains(in, "rejected c2") || !strings.Contains(in, "No change of yours is left") {
		t.Fatalf("the last rejection resumed the apply wait with: %s", in)
	}
	last, _ := claude.Turn(4)
	if r := last.Results[0]; !r.IsError || !strings.Contains(r.Text, "nothing_to_apply") {
		t.Fatalf("a wait for the apply once every change is rejected: %+v", r)
	}
}

// TestDaemonBareWait: a session parked with core's wait, on setup.applied
// alone, still answers a message. An approval starts no turn, there or in
// the turn's input after it, and the apply that follows starts one.
func TestDaemonBareWait(t *testing.T) {
	wait := func(id string) extensiontest.Call {
		return extensiontest.Call{Operation: "wait", RequestID: id, Input: map[string]any{"match": map[string]any{"types": []string{"setup.applied"}}}}
	}
	d, claude, session, settled := wakeSession(t,
		extensiontest.Turn{State: "review", Calls: []extensiontest.Call{proposeCall("c1", "/settings/reconcile_seconds", 600), wait("wait-1")}},
		extensiontest.Turn{State: "review", Calls: []extensiontest.Call{wait("wait-2")}},
		extensiontest.Turn{State: "finished"},
	)
	d.Until("the agent parked on a bare wait", 30*time.Second, func() bool { return len(claude.Turns()) == 1 && settled() })
	first, _ := claude.Turn(1)
	if r := first.Results[1]; r.IsError {
		t.Fatalf("the bare wait: %+v", r)
	}
	if in := wakes(t, d, claude, session, settled, 2, "message", "are you there?"); !strings.Contains(in, "are you there?") {
		t.Fatalf("the message resumed the bare wait with: %s", in)
	}

	c, ctx := d.Client(), context.Background()
	if _, err := c.InvokeAction(ctx, session, "setup", "approve_c1", "", "approve"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Input an Event queues is queued by the time the action returns.
	if w, err := c.Work(ctx, session.WorkID); err != nil || w.State != "waiting" || w.Inputs == nil || *w.Inputs != 0 || len(claude.Turns()) != 2 {
		t.Fatalf("the approval reached the agent: %+v after %d turns, %v", w, len(claude.Turns()), err)
	}
	cand, err := c.WorkConfigCandidate(ctx, session.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.ApplyConfigText(ctx, []byte(cand.ConfigText), cand.CandidateHash, cand.BaseGeneration, "apply"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	var third extensiontest.TurnRecord
	d.Until("the apply woke the session", 30*time.Second, func() bool {
		var ok bool
		third, ok = claude.Turn(3)
		return ok && settled()
	})
	if !strings.Contains(third.Input, "applied your changes") || strings.Contains(third.Input, "The operator approved") {
		t.Fatalf("the turn after the apply: %s", third.Input)
	}
}

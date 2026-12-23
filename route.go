package setup

import (
	"context"
	"encoding/json"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
)

// Route is the `setup` route handler. It takes only the Events the
// extension's own actions produce (source core.action) on a session key of
// the route's scope: setup.start gives an unowned key its session Work,
// with the chosen model as the Work's context, and setup.message and
// setup.answer are more input for the session that owns the key. Nothing
// the agent emits is taken, so its own words never wake it.
//
// What the operator says, a rejection and the apply wake the session from
// any wait, whatever types the agent chose to wait for. An approval is only
// recorded on the session: until the apply there is nothing for the agent
// to do about it, so it starts no turn.
type Route struct{}

var (
	_ extension.RouteHandler = Route{}
	_ extension.RouteSampler = Route{}
)

func (Route) Match(_ context.Context, in extension.RouteInput) (extension.RouteDecision, error) {
	e := in.Event.Event
	applied := e.Source == Type && e.Type == TypeApplied
	if e.Source != extension.ActionSource && !applied {
		return extension.Skip("only the operator's setup actions, and the generation that applies a session's changes, reach a session"), nil
	}
	if e.CorrelationKey == nil {
		return extension.Skip("the event names no setup session"), nil
	}
	id, ok := sessionID(in.Scope.ID, *e.CorrelationKey)
	if !ok {
		return extension.Skip("not a setup session of this scope"), nil
	}
	if in.Work == nil {
		if e.Type != TypeStart {
			return extension.Skip("no setup session owns this key"), nil
		}
		var s Start
		if e.Data.Schema != SchemaStart || json.Unmarshal(e.Data.Data, &s) != nil {
			return extension.Skip("the start is unreadable"), nil
		}
		return extension.RouteDecision{Match: true, Kind: WorkKind, CreateID: WorkID(in.Scope.ID, id),
			Context: payload(SchemaContext, Session{Start: s, Executor: executorOf(in.Scope, in.Route.Binding)}), Grants: s.Grants, Display: &domain.WorkDisplay{Title: title(s.Opening)},
			Reason: "the operator started a setup session"}, nil
	}
	if in.Work.Kind != WorkKind {
		return extension.Skip("the key is owned by other Work"), nil
	}
	switch e.Type {
	case TypeMessage:
		return extension.RouteDecision{Match: true, Wake: true, Renew: true, Display: retitled(*in.Work, e), Reason: "the operator's message to the session"}, nil
	case TypeAnswer:
		return extension.RouteDecision{Match: true, Wake: true, Display: retitled(*in.Work, e), Reason: "the operator's answer to the session"}, nil
	case TypeDecision:
		var d Decision
		if e.Data.Schema == SchemaDecision && json.Unmarshal(e.Data.Data, &d) == nil && d.Decision == StateApproved {
			return extension.RouteDecision{Match: true, Deliver: extension.DeliverNone, Reason: "the operator's approval, recorded on the session; the apply is what wakes it"}, nil
		}
		return extension.RouteDecision{Match: true, Wake: true, Reason: "the operator's rejection of a change of the session"}, nil
	case TypeChecks:
		return extension.RouteDecision{Match: true, Reason: "the operator's validation of the session's changes"}, nil
	case TypeApplied:
		return extension.RouteDecision{Match: true, Wake: true, Reason: "the operator applied the session's changes"}, nil
	}
	return extension.Skip("the session has already started"), nil
}

// untitled is a session's title until the operator says what they want.
const untitled = "Setup session"

// title is the title of a session whose operator asked for request: its
// first line, or untitled when it has no text.
func title(request string) string {
	if t := extension.Clip(request, extension.MaxDisplayTitle); t != "" {
		return t
	}
	return untitled
}

// said is what the operator said in e, a message or an answer; empty when
// it is neither, or the answer only says that a secret is stored.
func said(e domain.Event) string {
	switch e.Data.Schema {
	case SchemaMessage:
		var m Message
		if json.Unmarshal(e.Data.Data, &m) == nil {
			return m.Text
		}
	case SchemaAnswer:
		var a Answer
		if json.Unmarshal(e.Data.Data, &a) == nil && a.Secret == "" {
			return a.Answer
		}
	}
	return ""
}

// retitled is the display that titles w with the operator's message or
// answer e, or nil to keep the one it has: a session already titled with
// what the operator said keeps that title.
func retitled(w domain.Work, e domain.Event) *domain.WorkDisplay {
	var d domain.WorkDisplay
	if w.Display != nil {
		d = *w.Display
	}
	if d.Title != "" && d.Title != untitled {
		return nil
	}
	if d.Title = title(said(e)); d.Title == untitled {
		return nil
	}
	return &d
}

// Samples offers starting a session.
func (Route) Samples(_ context.Context, in extension.SampleInput) []extension.RouteSample {
	key := SessionKey(in.Scope.ID, "example")
	return []extension.RouteSample{{ID: "session-started", Title: "The operator starts a setup session",
		Event: domain.Event{Type: TypeStart, Source: extension.ActionSource, CorrelationKey: &key, Data: payload(SchemaStart, Start{})}}}
}

// executorOf is the executor of the scope's binding named name.
func executorOf(scope domain.Scope, name string) string {
	for _, b := range scope.Bindings {
		if b.Name == name {
			return b.Executor
		}
	}
	return ""
}

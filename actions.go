package setup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
	"github.com/open-conduit/open-conduit/extension/inproc"
	"github.com/open-conduit/open-conduit/storage"
)

// Action IDs.
const (
	ActionStart   = "start"
	ActionMessage = "message"
	ActionAnswer  = "answer"
	// ActionSecret answers a request for a secret. The host stores the value
	// and invokes it with the name alone.
	ActionSecret = "secret"
)

// Actions is a `setup` entry's extension.ActionProvider. On the scope it
// offers "start" while the scope has no open session and the secrets a
// session needs are stored (a panel names any that aren't). On an open session's
// Work it offers "message", and "answer" while the session waits on its
// question. Once the agent proposes changes it also offers approve and
// reject for each, Approve all and validate (decide.go). Ending a session
// is the operator's cancellation of its Work.
type Actions struct {
	Store storage.Store
	Now   func() time.Time
	// Config validates the change set's candidate.
	Config inproc.ConfigHost
	// Unresolved reports which secrets the scope's setup binding gives its
	// runs, with the named grants on, that don't resolve now
	// (inproc.Host.UnresolvedBindingSecrets). Nil, or a host that can't
	// answer, doesn't hold a session back.
	Unresolved func(ctx context.Context, scope domain.ID, binding string, grants []string) ([]extension.UnresolvedSecret, error)
}

var (
	_ extension.ActionProvider = Actions{}
	_ extension.PanelProvider  = Actions{}
)

func (a Actions) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a Actions) transact(ctx context.Context, fn func(storage.Tx) error) error {
	return a.Store.Transact(ctx, storage.Guard{Now: a.now()}, fn)
}

// binding is the scope's setup binding: the one the first route this
// handler serves binds.
func binding(scope domain.Scope) (domain.Binding, bool) {
	for _, r := range scope.Routes {
		if r.Handler != Type {
			continue
		}
		for _, b := range scope.Bindings {
			if b.Name == r.Binding {
				return b, true
			}
		}
		return domain.Binding{}, false
	}
	return domain.Binding{}, false
}

// missing are the secrets a session with these grants would need that the
// scope doesn't hold yet. Without a setup binding, or when the host can't
// say, it is none: the session starts and its turns say what failed.
func (a Actions) missing(ctx context.Context, scope domain.Scope, grants []string) []extension.UnresolvedSecret {
	b, ok := binding(scope)
	if !ok || a.Unresolved == nil {
		return nil
	}
	out, err := a.Unresolved(ctx, scope.ID, b.Name, grants)
	if err != nil {
		return nil
	}
	return out
}

// storeFirst tells the operator what to store before a session can run:
// each missing secret by name, and where to store it.
func storeFirst(missing []extension.UnresolvedSecret) string {
	names := make([]string, 0, len(missing))
	for _, m := range missing {
		n := "`" + m.Name + "`"
		// Not stored, or no reference to it: storing it is the fix. Any
		// other failure is named, for the operator to look into.
		if m.Code != "" && m.Code != "unknown_secret" && m.Code != "stored_missing" {
			n += " (" + m.Code + ")"
		}
		names = append(names, n)
	}
	list, pronoun := names[0], "it"
	if len(names) > 1 {
		list, pronoun = strings.Join(names[:len(names)-1], ", ")+" and "+names[len(names)-1], "them"
	}
	return "Store " + list + " on the Secrets page first: a setup session's model can't answer without " + pronoun + "."
}

// Models are the models the scope's setup binding lets a session choose:
// its executor config's "models".
func Models(scope domain.Scope) []string {
	b, ok := binding(scope)
	if !ok {
		return nil
	}
	var c struct {
		Models []string `json:"models"`
	}
	_ = json.Unmarshal(b.Config.Data, &c)
	return c.Models
}

// Grants are what the scope's setup binding offers a session beyond talking,
// which the operator turns on when starting it.
func Grants(scope domain.Scope) []domain.BindingGrant {
	b, ok := binding(scope)
	if !ok {
		return nil
	}
	return b.Grants
}

// parseStart reads the start action's input: at most one of models and a
// "+name" for each grant to turn on, in any order and separated by spaces
// ("opus +shell"). With models offered and none named, it is the first.
func parseStart(input string, models []string, grants []domain.BindingGrant) (Start, error) {
	var s Start
	for _, tok := range strings.Fields(input) {
		if name, ok := strings.CutPrefix(tok, "+"); ok {
			i := slices.IndexFunc(grants, func(g domain.BindingGrant) bool { return strings.EqualFold(g.Name, name) })
			if i < 0 {
				return s, &extension.OperationError{Code: "invalid_input", Message: "this setup binding offers no grant " + name + startUsage(models, grants)}
			}
			if !slices.Contains(s.Grants, grants[i].Name) {
				s.Grants = append(s.Grants, grants[i].Name)
			}
			continue
		}
		m, ok := choose(models, tok)
		if !ok || s.Model != "" {
			return s, &extension.OperationError{Code: "invalid_input", Message: "give one model" + startUsage(models, grants)}
		}
		s.Model = m
	}
	if s.Model == "" && len(models) > 0 {
		s.Model = models[0]
	}
	return s, nil
}

// startUsage says what the start action's input may hold.
func startUsage(models []string, grants []domain.BindingGrant) string {
	var parts []string
	if len(models) > 0 {
		parts = append(parts, "one of "+strings.Join(models, ", "))
	}
	if len(grants) > 0 {
		names := make([]string, 0, len(grants))
		for _, g := range grants {
			names = append(names, "+"+g.Name)
		}
		parts = append(parts, "any of "+strings.Join(names, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, ", then ")
}

// openSession reports whether the scope has a session that has not ended.
func openSession(tx storage.Tx, scope domain.ID) (bool, error) {
	works, err := tx.ListWorks()
	if err != nil {
		return false, err
	}
	for _, w := range works {
		if w.ScopeID == scope && w.Kind == WorkKind && !w.State.Terminal() {
			return true, nil
		}
	}
	return false, nil
}

// question is the session's question when the operator can answer it now:
// the session is parked on its answer and none has been accepted yet.
func question(tx storage.Tx, w domain.Work) (Question, bool, error) {
	if w.Kind != WorkKind || w.State != domain.WorkWaiting {
		return Question{}, false, nil
	}
	q, err := latestQuestion(tx, w.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return q, false, nil
	}
	if err != nil {
		return q, false, err
	}
	// A package can't read Waits, so "parked on the answer" is read from
	// the record: the session is waiting, its latest question is on it, and
	// no attempt has started since it was asked (the asking attempt ends on
	// the wait; any later one was started by something else).
	key, _ := sessionKey(w)
	after, err := tx.Events(q.Sequence, 0)
	if err != nil {
		return q, false, err
	}
	var asked uint64
	for _, e := range after {
		var p Answer
		if e.Event.Type == TypeAnswer && e.Event.CorrelationKey != nil && *e.Event.CorrelationKey == key &&
			json.Unmarshal(e.Event.Data.Data, &p) == nil && p.Question == q.ID {
			return q, false, nil
		}
		var x Question
		if asked == 0 && e.Event.Type == TypeQuestion && e.Event.WorkID == w.ID && json.Unmarshal(e.Event.Data.Data, &x) == nil && x.ID == q.ID {
			asked = e.Sequence
		}
	}
	if asked == 0 {
		return q, false, nil
	}
	if trigger, err := lastTrigger(tx, w.ID); err == nil {
		if t, err := tx.Event(trigger); err == nil && t.Sequence > asked {
			return q, false, nil
		}
	}
	return q, true, nil
}

func (a Actions) Actions(ctx context.Context, t extension.ActionTarget) ([]extension.Action, error) {
	var out []extension.Action
	err := a.transact(ctx, func(tx storage.Tx) error {
		if t.Work == nil {
			open, err := openSession(tx, t.Scope.ID)
			if err != nil || open {
				return err
			}
			start := extension.Action{ID: ActionStart, Label: "Start a setup session", Opening: "What do you want to set up?"}
			models, grants := Models(t.Scope), Grants(t.Scope)
			if len(models) > 0 {
				start.Prompt, start.Choices = "the model the agent uses", models
			}
			if len(grants) > 0 {
				// The prompt says how to turn grants on; a choice alone
				// still starts a session with none.
				start.Prompt = "the model the agent uses" + startUsage(models, grants)
				if len(models) == 0 {
					start.Prompt = "what to turn on" + startUsage(models, grants)
				}
				if len(start.Prompt) > 200 {
					start.Prompt = "the model, then +name for each grant to turn on"
				}
			}
			out = append(out, start)
			return nil
		}
		if t.Work.Kind != WorkKind || t.Work.State.Terminal() {
			return nil
		}
		out = append(out, extension.Action{ID: ActionMessage, Label: "Send the agent a message", Prompt: "your message"})
		cs, st, err := sessionChanges(tx, *t.Work)
		if err != nil {
			return err
		}
		out = append(out, changeActions(cs, st)...)
		q, ok, err := question(tx, *t.Work)
		if err != nil || !ok {
			return err
		}
		if q.Secret != "" {
			out = append(out, extension.Action{ID: ActionSecret, Label: "Store the secret the assistant asked for",
				Prompt: "the value of " + q.Secret, Secret: q.Secret, Detail: q.Text, Awaited: true})
			return nil
		}
		prompt := "your answer"
		if len(q.Choices) > 0 {
			prompt = "a choice (" + strings.Join(q.Choices, ", ") + ") or your own answer"
		}
		if len(prompt) > 200 {
			prompt = "a choice or your own answer"
		}
		out = append(out, extension.Action{ID: ActionAnswer, Label: "Answer the agent's question", Prompt: prompt, Choices: q.Choices})
		return nil
	})
	// A session that can't reach its model only fails turn after turn, so
	// start isn't offered until the secrets it needs are stored.
	if err == nil && t.Work == nil && len(out) > 0 && len(a.missing(ctx, t.Scope, nil)) > 0 {
		out = nil
	}
	return out, err
}

func refuseAction(code, message string) (extension.ActionPlan, error) {
	return extension.ActionPlan{}, &extension.OperationError{Code: code, Message: message}
}

func (a Actions) Invoke(ctx context.Context, c extension.ActionCall) (extension.ActionPlan, error) {
	if c.Caller.Kind != extension.CallerOperator {
		return refuseAction("not_allowed", "only the operator drives a setup session")
	}
	switch {
	case c.Action == ActionStart && c.Target.Work == nil:
		return a.start(ctx, c)
	case c.Action == ActionMessage && c.Target.Work != nil:
		return a.message(ctx, c)
	case c.Action == ActionAnswer && c.Target.Work != nil:
		return a.answer(ctx, c)
	case c.Action == ActionSecret && c.Target.Work != nil:
		return a.secretStored(ctx, c)
	case c.Target.Work != nil && c.Target.Work.Kind == WorkKind && !c.Target.Work.State.Terminal():
		if plan, err, ok := a.decide(ctx, c); ok {
			return plan, err
		}
	}
	return refuseAction("unknown_action", "setup offers no action "+c.Action+" here")
}

func (a Actions) start(ctx context.Context, c extension.ActionCall) (extension.ActionPlan, error) {
	var open bool
	if err := a.transact(ctx, func(tx storage.Tx) error {
		var e error
		open, e = openSession(tx, c.Target.Scope.ID)
		return e
	}); err != nil {
		return extension.ActionPlan{}, err
	}
	if open {
		return refuseAction("session_open", "this scope already has a setup session; end it before starting another")
	}
	s, err := parseStart(c.Input, Models(c.Target.Scope), Grants(c.Target.Scope))
	if err != nil {
		return extension.ActionPlan{}, err
	}
	// The host bounds it, in characters; any it passes on is taken.
	s.Opening = strings.TrimSpace(c.Opening)
	if m := a.missing(ctx, c.Target.Scope, s.Grants); len(m) > 0 {
		return refuseAction("missing_secret", storeFirst(m))
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	key := SessionKey(c.Target.Scope.ID, hex.EncodeToString(b[:]))
	message := "started a setup session"
	if s.Model != "" {
		message += " on " + s.Model
	}
	if len(s.Grants) > 0 {
		message += " with " + strings.Join(s.Grants, ", ")
	}
	return extension.ActionPlan{Event: domain.Event{Type: TypeStart, CorrelationKey: &key, Data: payload(SchemaStart, s)}, Message: message}, nil
}

func (a Actions) message(_ context.Context, c extension.ActionCall) (extension.ActionPlan, error) {
	w := *c.Target.Work
	key, ok := sessionKey(w)
	if w.Kind != WorkKind || w.State.Terminal() || !ok {
		return refuseAction("not_a_session", "this Work is not an open setup session")
	}
	msg := strings.TrimSpace(c.Input)
	if msg == "" || len(msg) > maxText {
		return refuseAction("invalid_input", "give a message of at most 8192 bytes")
	}
	return extension.ActionPlan{Event: domain.Event{Type: TypeMessage, CorrelationKey: &key, Data: payload(SchemaMessage, Message{Role: RoleOperator, Text: msg})}, Message: "sent"}, nil
}

func (a Actions) answer(ctx context.Context, c extension.ActionCall) (extension.ActionPlan, error) {
	w := *c.Target.Work
	var q Question
	var ok bool
	if err := a.transact(ctx, func(tx storage.Tx) error {
		var e error
		q, ok, e = question(tx, w)
		return e
	}); err != nil {
		return extension.ActionPlan{}, err
	}
	if !ok {
		return refuseAction("not_outstanding", "the session has no open question to answer")
	}
	if q.Secret != "" {
		// Text typed here would land in an Event, so a value never may.
		return refuseAction("secret_requested", "the assistant asked for a secret: store it in the page's secret form, not as an answer")
	}
	// Choices are suggestions: one picked by its text or number is given
	// as written, and anything else is the operator's own answer.
	answer := strings.TrimSpace(c.Input)
	if picked, ok := choose(q.Choices, answer); ok {
		answer = picked
	}
	if answer == "" || len(answer) > maxText {
		return refuseAction("invalid_input", "give an answer of at most 8192 bytes")
	}
	key, _ := sessionKey(w)
	return extension.ActionPlan{Event: domain.Event{Type: TypeAnswer, CorrelationKey: &key, Data: payload(SchemaAnswer, Answer{Question: q.ID, Answer: answer})}, Message: "answered: " + answer}, nil
}

// secretStored answers a request for a secret once the host has stored it.
// Its input is the name; anything else is refused without being repeated,
// and the answer the agent gets holds only the name.
func (a Actions) secretStored(ctx context.Context, c extension.ActionCall) (extension.ActionPlan, error) {
	w := *c.Target.Work
	var q Question
	var ok bool
	if err := a.transact(ctx, func(tx storage.Tx) error {
		var e error
		q, ok, e = question(tx, w)
		return e
	}); err != nil {
		return extension.ActionPlan{}, err
	}
	if !ok || q.Secret == "" {
		return refuseAction("not_outstanding", "the session is not waiting for a secret")
	}
	if c.Input != q.Secret {
		return refuseAction("invalid_input", "give the name of the stored secret")
	}
	key, _ := sessionKey(w)
	msg := "The secret " + q.Secret + " is in the daemon's secret store. Its value is not available to you."
	return extension.ActionPlan{Event: domain.Event{Type: TypeAnswer, CorrelationKey: &key, Data: payload(SchemaAnswer, Answer{Question: q.ID, Answer: msg, Secret: q.Secret})}, Message: "passed the name to the assistant"}, nil
}

// choose matches input against choices: a choice's text (case-insensitive)
// or its number from 1.
func choose(choices []string, input string) (string, bool) {
	input = strings.TrimSpace(input)
	if n, err := strconv.Atoi(input); err == nil && n >= 1 && n <= len(choices) {
		return choices[n-1], true
	}
	i := slices.IndexFunc(choices, func(c string) bool { return strings.EqualFold(c, input) })
	if i < 0 {
		return "", false
	}
	return choices[i], true
}

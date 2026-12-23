package setup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
	"github.com/open-conduit/open-conduit/extension/inproc"
	"github.com/open-conduit/open-conduit/storage"
)

// Limits on one change: its values together, its edits and its title.
const (
	maxValue = 64 << 10
	maxEdits = 50
	maxTitle = 200
)

// accept records an Event of the extension's own family on the calling
// session, with no key, so it never routes back to it.
func (t *Tools) accept(tx storage.Tx, a extension.Authority, typ, schema, id string, data any) error {
	now := t.o.Now()
	return t.o.Accept(tx, a.ScopeID, a.TriggerID, domain.Event{Type: typ, Source: Type,
		DeliveryID: strings.TrimPrefix(typ, Type+".") + "/" + id, OccurredAt: now, ReceivedAt: now, WorkID: a.WorkID, Data: payload(schema, data)})
}

func parsePropose(data []byte) (proposeInput, error) {
	var in proposeInput
	if err := decode(data, &in, "{title, why, edits: [{op, pointer, value?}, ...]}", map[string]string{"edits": "a list of {op, pointer, value?} objects"}); err != nil {
		return in, err
	}
	var err error
	if in.Title, err = text(in.Title, maxTitle, "title"); err != nil {
		return in, err
	}
	if strings.ContainsAny(in.Title, "\r\n") {
		return in, refuse("invalid_input", "title must be one line")
	}
	if in.Why, err = text(in.Why, maxContext, "why"); err != nil {
		return in, err
	}
	if err = scanText(in.Title, in.Why); err != nil {
		return in, err
	}
	if len(in.Edits) == 0 || len(in.Edits) > maxEdits {
		return in, refuse("invalid_input", "edits is a list of 1 to %d edits, each {op, pointer, value?}", maxEdits)
	}
	size := 0
	for i, e := range in.Edits {
		if in.Edits[i], err = parseEdit(e); err != nil {
			var oe *extension.OperationError
			if errors.As(err, &oe) && len(in.Edits) > 1 {
				return in, refuse(oe.Code, "edit %d: %s", i+1, oe.Message)
			}
			return in, err
		}
		size += len(e.Value)
	}
	if size > maxValue {
		return in, refuse("invalid_input", "a change's values may hold at most %d bytes together", maxValue)
	}
	return in, nil
}

// parseEdit checks one edit of a proposal.
func parseEdit(in editInput) (editInput, error) {
	if err := scanText(string(in.Value)); err != nil {
		return in, err
	}
	if !strings.HasPrefix(in.Pointer, "/") || len(in.Pointer) > 512 || strings.ContainsAny(in.Pointer, "\r\n") {
		return in, refuse("invalid_input", "pointer is a JSON pointer into the config file, such as /scopes/web/bindings/agent/config/model")
	}
	switch in.Op {
	case OpAdd, OpReplace:
		if len(in.Value) == 0 || len(in.Value) > maxValue || !json.Valid(in.Value) {
			return in, refuse("invalid_input", "%s needs a JSON value of at most %d bytes", in.Op, maxValue)
		}
		if err := checkReferences(in.Pointer, in.Value); err != nil {
			return in, err
		}
		in.Value = compact(in.Value)
	case OpRemove:
		if len(in.Value) > 0 {
			return in, refuse("invalid_input", "remove takes no value")
		}
	default:
		return in, refuse("invalid_input", "op is add, replace or remove")
	}
	return in, nil
}

// propose adds a proposed change to the session's change set. Its edits are
// made in order to the candidate (the base plus the approved changes), each
// one's before being what it found at its pointer. If one can't be made the
// change is refused whole. The result is validated once and the diagnostics
// attached. A change that doesn't validate on its own is still recorded,
// since it may need another the operator hasn't approved yet.
func (t *Tools) propose(ctx context.Context, a extension.Authority, in domain.Payload) (domain.Payload, error) {
	input, err := parsePropose(in.Data)
	if err != nil {
		return domain.Payload{}, err
	}
	base, err := t.o.Config.Base(ctx)
	if err != nil {
		return domain.Payload{}, refuse("unavailable", "the configuration can't be read now")
	}
	req := requestID(ctx, a)
	var c change
	var handle string
	var count int
	var done bool
	if err = t.o.Store.Transact(ctx, storage.Guard{Now: t.o.Now()}, func(tx storage.Tx) error {
		w, err := t.session(tx, a)
		if err != nil {
			return err
		}
		cs, err := t.changeSetFor(ctx, tx, w, base)
		if err != nil {
			return err
		}
		for _, x := range cs.Changes {
			if x.Request == req {
				c, done = x, true
				return nil
			}
		}
		edits := make([]edit, len(input.Edits))
		for i, e := range input.Edits {
			if inFolder(cs, e.Pointer) {
				return refuse("in_folder", "the scope at %s comes from an included folder, whose text is in another file; ask the operator to change it there", e.Pointer)
			}
			edits[i] = edit{Op: e.Op, Pointer: e.Pointer, Value: e.Value}
		}
		st, err := states(tx, w, cs)
		if err != nil {
			return err
		}
		cand, _, _ := candidate(ctx, t.o.Config, cs, st)
		made, befores, err := makeEdits(ctx, t.o.Config, cand.Handle, edits)
		if errors.Is(err, inproc.ErrConfigHandle) {
			return refuse("unavailable", "the configuration moved meanwhile; propose again")
		}
		if err != nil {
			return refuse("invalid_pointer", "%s; nothing was proposed", err.Error())
		}
		for i := range edits {
			edits[i].Before = befores[i]
		}
		latest, err := tx.LatestSequence()
		if err != nil {
			return err
		}
		c = change{ID: nextChangeID(cs), Request: req, Title: input.Title, Edits: edits, Why: input.Why, Since: latest}
		handle, count = made.Handle, len(cs.Changes)
		return nil
	}); err != nil {
		return domain.Payload{}, err
	}
	if !done {
		_, diags, err := t.o.Config.Validate(ctx, handle)
		if err != nil {
			return domain.Payload{}, refuse("unavailable", "the configuration can't be validated now")
		}
		c.Diagnostics = diags
		if err = t.o.Store.Transact(ctx, storage.Guard{Now: t.o.Now()}, func(tx storage.Tx) error {
			w, err := t.session(tx, a)
			if err != nil {
				return err
			}
			cs, err := t.changeSetFor(ctx, tx, w, base)
			if err != nil {
				return err
			}
			if len(cs.Changes) != count {
				return refuse("change_set_moved", "another change landed meanwhile; propose again")
			}
			cs.Changes = append(cs.Changes, c)
			if err = saveChangeSet(tx, w.ID, cs); err != nil {
				return err
			}
			return t.accept(tx, a, TypeProposal, SchemaProposal, req, Proposal{Change: c.ID, Title: c.Title, Edits: c.redacted(), Why: c.Why, Diagnostics: c.Diagnostics})
		}); err != nil {
			return domain.Payload{}, err
		}
	}
	out := map[string]any{"change": c.ID, "state": StateProposed, "valid": len(c.Diagnostics) == 0,
		"next": "the operator approves or rejects it, and applies what they approved, in the conversation; once you've proposed what you mean to, call setup.await_apply and end your turn: their apply, a rejection, a validation or a message resumes you. An approval alone doesn't: setup.read shows what is approved"}
	if len(c.Diagnostics) > 0 {
		out["diagnostics"] = c.Diagnostics
	}
	return payload(SchemaTool, out), nil
}

// withdraw takes back a change the operator hasn't decided.
func (t *Tools) withdraw(ctx context.Context, a extension.Authority, in domain.Payload) (domain.Payload, error) {
	var input withdrawInput
	if err := decode(in.Data, &input, "{change, reason?}"); err != nil {
		return domain.Payload{}, err
	}
	if err := scanText(input.Reason); err != nil {
		return domain.Payload{}, err
	}
	if len(input.Reason) > maxContext {
		return domain.Payload{}, refuse("invalid_input", "reason must be at most %d bytes", maxContext)
	}
	req := requestID(ctx, a)
	err := t.o.Store.Transact(ctx, storage.Guard{Now: t.o.Now()}, func(tx storage.Tx) error {
		w, err := t.session(tx, a)
		if err != nil {
			return err
		}
		cs, ok, err := loadChangeSet(tx, w.ID)
		if err != nil {
			return err
		}
		i := -1
		for j, c := range cs.Changes {
			if ok && c.ID == input.Change {
				i = j
			}
		}
		if i < 0 {
			return refuse("unknown_change", "no change %q in this session", input.Change)
		}
		st, err := states(tx, w, cs)
		if err != nil {
			return err
		}
		switch st[input.Change] {
		case StateWithdrawn:
			return nil
		case StateProposed:
		default:
			return refuse("decided", "the operator has already decided %s (%s); propose a new change instead", input.Change, st[input.Change])
		}
		cs.Changes[i].Withdrawn = true
		if err = saveChangeSet(tx, w.ID, cs); err != nil {
			return err
		}
		return t.accept(tx, a, TypeDecision, SchemaDecision, req, Decision{Changes: []string{input.Change}, Decision: StateWithdrawn, Reason: strings.TrimSpace(input.Reason)})
	})
	if err != nil {
		return domain.Payload{}, err
	}
	return payload(SchemaTool, map[string]any{"change": input.Change, "state": StateWithdrawn}), nil
}

// check validates the session's candidate: the base text plus the approved
// changes, in proposal order.
func check(ctx context.Context, store storage.Store, host inproc.ConfigHost, now func() time.Time, w domain.Work, source string) (Checks, error) {
	base, err := host.Base(ctx)
	if err != nil {
		return Checks{}, refuse("unavailable", "the configuration can't be read now")
	}
	var cand built
	var ids []string
	var diags []inproc.ConfigDiagnostic
	if err = store.Transact(ctx, storage.Guard{Now: now()}, func(tx storage.Tx) error {
		cs, _, err := loadChangeSet(tx, w.ID)
		if err != nil {
			return err
		}
		latest, err := tx.LatestSequence()
		if err != nil {
			return err
		}
		if cs.BaseGeneration == "" {
			cs = newChangeSet(base)
		}
		if cs, err = settle(ctx, tx, w, cs, base, host, latest); err != nil {
			return err
		}
		st, err := states(tx, w, cs)
		if err != nil {
			return err
		}
		cand, ids, diags = candidate(ctx, host, cs, st)
		return nil
	}); err != nil {
		return Checks{}, err
	}
	hash, more, err := host.Validate(ctx, cand.Handle)
	if err != nil {
		return Checks{}, refuse("unavailable", "the configuration can't be validated now")
	}
	out := Checks{Source: source, Diagnostics: append(diags, more...), Approved: len(ids)}
	out.Valid = len(out.Diagnostics) == 0
	if out.Valid {
		out.CandidateHash = hash
	}
	return out, nil
}

// validate validates the candidate and records the result on the session.
// With nothing approved and no problems it records nothing, and says so.
func (t *Tools) validate(ctx context.Context, a extension.Authority, in domain.Payload) (domain.Payload, error) {
	if err := noArguments(OpValidate, in.Data); err != nil {
		return domain.Payload{}, err
	}
	var w domain.Work
	if err := t.o.Store.Transact(ctx, storage.Guard{Now: t.o.Now()}, func(tx storage.Tx) error {
		var err error
		w, err = t.session(tx, a)
		return err
	}); err != nil {
		return domain.Payload{}, err
	}
	c, err := check(ctx, t.o.Store, t.o.Config, t.o.Now, w, RoleAgent)
	if err != nil {
		return domain.Payload{}, err
	}
	if c.ofNothing() {
		return payload(SchemaTool, map[string]any{"approved": 0,
			"next": "nothing is approved yet, so there was nothing to validate and nothing was recorded; each proposal was already validated when you made it. Validate once the operator has approved a change"}), nil
	}
	req := requestID(ctx, a)
	if err = t.o.Store.Transact(ctx, storage.Guard{Now: t.o.Now()}, func(tx storage.Tx) error {
		return t.accept(tx, a, TypeChecks, SchemaChecks, req, c)
	}); err != nil {
		return domain.Payload{}, err
	}
	out := map[string]any{"valid": c.Valid, "approved": c.Approved}
	if len(c.Diagnostics) > 0 {
		out["diagnostics"] = c.Diagnostics
	}
	if c.Valid && c.Approved > 0 {
		out["next"] = "ask the operator to apply the approved changes in the conversation, then call setup.await_apply and end your turn: it resumes you when they apply, or reject a change, validate or write to you instead"
	}
	return payload(SchemaTool, out), nil
}

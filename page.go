package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
	"github.com/open-conduit/open-conduit/extension/inproc"
	"github.com/open-conduit/open-conduit/storage"
)

// The Setup page (open-conduit/open-conduit#242) is core's generic extension page: setup only
// declares it, and draws a session as panels. The conversation panel is
// the session's Events as messages; the session panel is what its assistant
// can do and what the operator chose at the start. Core reviews the change set from ConfigCandidate.

// PageID is the Setup page's ID, and its path under /pages/.
const PageID = "setup"

// Panels on a session's Work.
const (
	PanelConversation = "conversation"
	PanelSession      = "session"
	// PanelSecrets is on the scope while a session can't start for want of
	// a secret.
	PanelSecrets = "secrets"
)

// Pages declares the Setup page.
func (*Extension) Pages() []extension.Page {
	return []extension.Page{{
		ID:       PageID,
		Title:    "Setup",
		Summary:  "An assistant looks at what is set up on this machine, explains what it finds and asks what you want. It then suggests changes to your configuration, and each takes effect only when you approve and apply it.",
		Entry:    Type,
		WorkKind: WorkKind,
		Start:    ActionStart,
		Compose:  []string{ActionAnswer, ActionMessage},
		Route:    Type,
	}}
}

// Panels shows a session: the conversation, and what the operator turned
// on for it.
func (a Actions) Panels(ctx context.Context, t extension.ActionTarget) ([]extension.Panel, error) {
	if t.Work == nil {
		return a.scopePanels(ctx, t.Scope)
	}
	if t.Work.Kind != WorkKind {
		return nil, nil
	}
	w := *t.Work
	var events []domain.AcceptedEvent
	if err := a.transact(ctx, func(tx storage.Tx) error {
		all, err := tx.Events(0, 0)
		for _, e := range all {
			if e.Event.WorkID == w.ID || e.RoutedWorkID == w.ID {
				events = append(events, e)
			}
		}
		return err
	}); err != nil {
		return nil, err
	}
	var s Start
	if w.Context.Schema == SchemaContext {
		_ = json.Unmarshal(w.Context.Data, &s)
	}
	labels := grantLabels(s.Grants, Grants(t.Scope))
	var out []extension.Panel
	// A panel is a conversation by its messages: with none yet it would be
	// drawn as one more panel beside it.
	if msgs := Conversation(events); len(msgs) > 0 {
		out = append(out, extension.Panel{ID: PanelConversation, Title: "Conversation", Sections: []extension.PanelSection{{Messages: msgs}}})
	}
	return append(out, assistantPanel(s.Model, labels)), nil
}

// assistantPanel says what the session's assistant can do. The promise that
// it changes nothing itself holds only for a session with no grant: a grant
// may let it act directly (run commands, use a connector), so then the panel
// names what was given instead.
func assistantPanel(model string, granted []string) extension.Panel {
	var sec extension.PanelSection
	if model != "" {
		sec.Fields = append(sec.Fields, extension.PanelField{Name: "Model", Value: cut(model)})
	}
	if len(granted) > 0 {
		sec.Fields = append(sec.Fields, extension.PanelField{Name: "Extra access", Value: cut(strings.Join(granted, "; "))})
	} else {
		sec.Text = "The assistant suggests changes. Nothing changes until you approve and apply them."
	}
	return extension.Panel{ID: PanelSession, Title: "Assistant", Sections: []extension.PanelSection{sec}}
}

// scopePanels say, on a scope with no open session, which secrets to store
// before one can start, when any are missing.
func (a Actions) scopePanels(ctx context.Context, scope domain.Scope) ([]extension.Panel, error) {
	var open bool
	if err := a.transact(ctx, func(tx storage.Tx) error {
		var e error
		open, e = openSession(tx, scope.ID)
		return e
	}); err != nil || open {
		return nil, err
	}
	m := a.missing(ctx, scope, nil)
	if len(m) == 0 {
		return nil, nil
	}
	return []extension.Panel{{ID: PanelSecrets, Title: "Before a setup session", Sections: []extension.PanelSection{{Text: clipText(storeFirst(m))}}}}, nil
}

// grantLabels are the grants turned on, by label where the binding still
// offers them.
func grantLabels(names []string, offered []domain.BindingGrant) []string {
	var out []string
	for _, name := range names {
		label := name
		if i := slices.IndexFunc(offered, func(g domain.BindingGrant) bool { return g.Name == name }); i >= 0 && offered[i].Label != "" {
			label = offered[i].Label
		}
		out = append(out, label)
	}
	return out
}

// Conversation is a session's Events as messages, in the order they were
// accepted: the request it started with, what each side said, the agent's
// questions with the answers given, and a note for each probe and change
// set Event. What an operator wrote or did is By the Event's actor, so each
// reader sees whose it is. Only the latest extension.MaxPanelMessages are
// kept.
func Conversation(events []domain.AcceptedEvent) []extension.PanelMessage {
	slices.SortStableFunc(events, func(a, b domain.AcceptedEvent) int {
		switch {
		case a.Sequence < b.Sequence:
			return -1
		case a.Sequence > b.Sequence:
			return 1
		}
		return 0
	})
	var out []extension.PanelMessage
	asked := map[string]int{}
	for _, ae := range events {
		e := ae.Event
		m := extension.PanelMessage{At: e.OccurredAt}
		switch e.Type {
		case TypeStart:
			var s Start
			if json.Unmarshal(e.Data.Data, &s) != nil || strings.TrimSpace(s.Opening) == "" {
				continue
			}
			m.From, m.By, m.Text = extension.MessageOperator, e.Actor, s.Opening
		case TypeMessage:
			var x Message
			if json.Unmarshal(e.Data.Data, &x) != nil || strings.TrimSpace(x.Text) == "" {
				continue
			}
			m.From, m.Text = extension.MessageAgent, x.Text
			m.Label = "Assistant"
			if x.Role == RoleOperator {
				m.From, m.By, m.Label = extension.MessageOperator, e.Actor, ""
			}
		case TypeQuestion:
			var q Question
			if json.Unmarshal(e.Data.Data, &q) != nil || strings.TrimSpace(q.Text) == "" {
				continue
			}
			m.From, m.Label, m.Text, m.Choices = extension.MessageAgent, "Assistant asks", q.Text, q.Choices
			if q.Context != "" {
				m.Text += "\n\n" + q.Context
			}
			if q.Secret != "" {
				m.Label = "Assistant asks for the secret " + q.Secret
			}
			asked[q.ID] = len(out)
		case TypeAnswer:
			var x Answer
			if json.Unmarshal(e.Data.Data, &x) != nil || strings.TrimSpace(x.Answer) == "" {
				continue
			}
			if i, ok := asked[x.Question]; ok {
				out[i].Chosen = extension.Clip(x.Answer, extension.MaxPanelTitle)
			}
			m.From, m.By, m.Text = extension.MessageOperator, e.Actor, x.Answer
		default:
			line, by, ok := note(e)
			if !ok {
				continue
			}
			m.From, m.By, m.Label, m.Text = extension.MessageNote, by, "Changes", line
			if e.Type == TypeProbe {
				m.Label = "Check"
			}
		}
		m.Text = clipText(m.Text)
		for i, c := range m.Choices {
			m.Choices[i] = extension.Clip(c, extension.MaxPanelTitle)
		}
		if len(m.Choices) > extension.MaxPanelChoices {
			m.Choices = m.Choices[:extension.MaxPanelChoices]
		}
		out = append(out, m)
	}
	if n := len(out) - extension.MaxPanelMessages; n > 0 {
		out = out[n:]
	}
	return out
}

// clipText keeps a message within what a panel shows: line breaks as LF,
// no other control character but tab, valid UTF-8, and within the text
// limit. A panel with one message over them isn't shown at all, so an
// operator's message typed with CRLF line breaks emptied the conversation.
func clipText(s string) string {
	s = strings.ToValidUTF8(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s), "\uFFFD")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) <= extension.MaxPanelText {
		return s
	}
	keep := extension.MaxPanelText - 40
	for keep > 0 && !utf8Start(s[keep]) {
		keep--
	}
	return s[:keep] + fmt.Sprintf(" … (%d more bytes)", len(s)-keep)
}

// note is a probe or change set Event as a short line: what the agent ran,
// proposed or withdrew, and what an operator decided, validated or applied.
// by is the operator who decided or validated, whom the host names beside
// the line, so the line itself doesn't say who: every reader gets the same
// one.
func note(e domain.Event) (line, by string, ok bool) {
	switch e.Type {
	case TypeProposal:
		var p Proposal
		if json.Unmarshal(e.Data.Data, &p) != nil || p.Change == "" {
			return "", "", false
		}
		what := p.Title
		if what == "" {
			what = p.Op + " " + p.Pointer
		}
		line := "Proposed " + p.Change + ": " + what
		if n := len(p.Diagnostics); n > 0 {
			line += " (" + plural(n, "problem") + ")"
		}
		return line, "", true
	case TypeDecision:
		var d Decision
		if json.Unmarshal(e.Data.Data, &d) != nil || len(d.Changes) == 0 || d.Decision == "" {
			return "", "", false
		}
		did, by := "The assistant withdrew", ""
		if d.Decision != StateWithdrawn {
			did, by = strings.ToUpper(d.Decision[:1])+d.Decision[1:], e.Actor
		}
		line := did + " " + strings.Join(d.Changes, ", ")
		if d.Reason != "" {
			line += ": " + d.Reason
		}
		return line, by, true
	case TypeChecks:
		var c Checks
		if json.Unmarshal(e.Data.Data, &c) != nil || c.ofNothing() {
			return "", "", false
		}
		did, by := "The assistant validated", ""
		if c.Source == RoleOperator {
			did, by = "Validated", e.Actor
		}
		if c.Valid {
			return fmt.Sprintf("%s the approved changes: %s, valid", did, plural(c.Approved, "change")), by, true
		}
		line := fmt.Sprintf("%s the approved changes: %s", did, plural(len(c.Diagnostics), "problem"))
		for _, d := range c.Diagnostics {
			line += "\n- " + diagnostic(d)
		}
		return line, by, true
	case TypeProbe:
		var p ProbeEvent
		if json.Unmarshal(e.Data.Data, &p) != nil || p.Probe == "" {
			return "", "", false
		}
		what := p.Command
		if what == "" {
			what = p.Probe
		}
		line := "The assistant ran " + what
		if p.Why != "" {
			line += ": " + p.Why
		}
		switch {
		case p.Error != "" && p.Code == ProbeNeedsInput:
			line += " (needs input: " + p.Error + ")"
		case p.Error != "":
			line += " (failed: " + p.Error + ")"
		case p.Redacted:
			line += " (output withheld: it looked like it held a secret)"
		}
		return line, "", true
	case TypeApplied:
		var a Applied
		if json.Unmarshal(e.Data.Data, &a) != nil || a.Generation == "" {
			return "", "", false
		}
		return "Applied " + strings.Join(a.Changes, ", ") + " as generation " + a.Generation, "", true
	}
	return "", "", false
}

// diagnostic is one problem the configuration's validation found: where,
// which rule and what it says, so the operator sees which rule broke
// without the agent repeating it.
func diagnostic(d inproc.ConfigDiagnostic) string {
	out := d.Code + ": " + d.Message
	if d.Path != "" {
		out = d.Path + ": " + out
	}
	return out
}

// plural is n and the noun, plural unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

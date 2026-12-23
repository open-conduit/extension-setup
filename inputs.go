package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/open-conduit/open-conduit/extension"
)

// The operations' inputs. Each handler decodes into its own type, and its
// Operation declares the type's schema (extension.InputSchema), so an
// agent that types its calls from the schema (chat-completions) sees every
// field, which are required, and what each one is for.

type sayInput struct {
	Text string `json:"text" doc:"The message to show the operator, in Markdown. Required."`
}

type askInput struct {
	Question string   `json:"question" doc:"The question to ask the operator. Required."`
	Choices  []string `json:"choices,omitempty" doc:"Between 2 and 20 likely answers, each one line; the operator may still answer in their own words. Leave out for a free answer."`
	Context  string   `json:"context,omitempty" doc:"Why you ask, or what the answer changes, shown with the question."`
}

type askSecretInput struct {
	Name string `json:"name" doc:"The secret's name: lower-case letters, digits, - and _, starting with a letter (github-token). Propose stored:NAME once it is stored."`
	Why  string `json:"why" doc:"What the secret is for and where to find it, shown to the operator with the field that takes it."`
}

type probeInput struct {
	Probe string            `json:"probe" doc:"The probe's full name, such as setup.tools or open-conduit.init. setup.read lists every probe under probes, with its arguments."`
	Args  map[string]string `json:"args,omitempty" doc:"The probe's arguments by name, as an object whose values are all strings, never a list: {\"type\": \"github\", \"flags\": \"--repo OWNER/NAME --scope ID\"}. Leave out for a probe that takes none."`
	Why   string            `json:"why" doc:"Why you run it, in one line the operator reads."`
}

type noInput struct{}

type readInput struct {
	Scopes      []string `json:"scopes,omitempty" doc:"IDs of scopes to show in full, from the outline: every scope you are about to propose a change to, or whose settings you need. Leave out for the outline and the scopes your changes touch."`
	Connections []string `json:"connections,omitempty" doc:"IDs of connections to show in full, from the outline."`
}

type proposeInput struct {
	Title string      `json:"title" doc:"What the change does, in one line of the operator's own words: Let the Slack agent hand code work to acme/web. No pointers or config terms."`
	Why   string      `json:"why" doc:"Why, and what it means for them, for the operator who approves or rejects it."`
	Edits []editInput `json:"edits" doc:"Every edit the change needs, made in order and approved or rejected together. A later edit may address what an earlier one added."`
}

type editInput struct {
	Op      string          `json:"op" doc:"add, replace or remove."`
	Pointer string          `json:"pointer" doc:"A JSON pointer into the config document, such as /scopes/- or /scopes/1/bindings/0/config/model."`
	Value   json.RawMessage `json:"value,omitempty" doc:"The JSON value to add or replace with; leave out for remove."`
}

type withdrawInput struct {
	Change string `json:"change" doc:"The ID of a change you proposed that the operator hasn't decided yet."`
	Reason string `json:"reason,omitempty" doc:"Why you take it back."`
}

type traceInput struct {
	Scope  string `json:"scope" doc:"The ID of the scope to trace."`
	Sample string `json:"sample,omitempty" doc:"The ID of one of the scope's samples; leave out to list them."`
	Why    string `json:"why" doc:"Why you trace it, in one line the operator reads."`
}

// opDoc is what an operation declares of itself to the agents granted it.
type opDoc struct {
	summary string
	input   json.RawMessage
}

var opDocs = map[string]opDoc{
	OpSay:       {"Show the operator a message on the Setup page: the only way they see what you write.", extension.InputSchema[sayInput]()},
	OpAsk:       {"Ask the operator a question on the Setup page, then end your turn: their answer resumes you.", extension.InputSchema[askInput]()},
	OpAskSecret: {"Ask the operator to store a named secret in the page, then end your turn; you get back only that it is stored.", extension.InputSchema[askSecretInput]()},
	OpProbe: {"Run a read-only probe on the operator's machine. args is an object of strings; setup.read lists every probe and the args it takes.",
		extension.InputSchema[probeInput]()},
	OpRead: {"Read the config with the approved changes: an outline, and in full each scope or connection you name. Read a scope before proposing a change to it. Also lists your executor, credentials and probes.",
		extension.InputSchema[readInput]()},
	OpPropose:    {"Propose one change for the operator to approve or reject: one thing they would recognise, with a title in their words and every config edit it needs.", extension.InputSchema[proposeInput]()},
	OpWithdraw:   {"Take back a change you proposed that the operator hasn't decided yet.", extension.InputSchema[withdrawInput]()},
	OpValidate:   {"Validate the approved changes together and record the result on the session, once the operator has approved one. Takes no arguments.", extension.InputSchema[noInput]()},
	OpAwaitApply: {"Wait for the operator to approve and apply your changes, then end your turn: their apply, a rejection, a validation or a message resumes you; an approval alone doesn't. Takes no arguments.", extension.InputSchema[noInput]()},
	OpTrace:      {"Trace one of a scope's samples against the config with the approved changes; with no sample, list the scope's samples.", extension.InputSchema[traceInput]()},
}

// decode reads an operation's input into out, refusing with what was
// wrong: input that isn't an object, a field there is none of, or a value
// of the wrong kind. hints says, by top-level field, what a value should be
// when the field's Go type doesn't say it well. shape is the input's
// fields, as the refusal shows them.
func decode(data []byte, out any, shape string, hints ...map[string]string) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	err := d.Decode(out)
	if err == nil {
		return nil
	}
	hint := map[string]string{}
	for _, h := range hints {
		for k, v := range h {
			hint[k] = v
		}
	}
	return refuse("invalid_input", "%s; give %s", inputProblem(err, reflect.TypeOf(out), hint), shape)
}

// inputProblem says what was wrong with an input the decoder refused.
func inputProblem(err error, t reflect.Type, hint map[string]string) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		if te.Field == "" {
			return "the input must be a JSON object, not " + article(te.Value)
		}
		top, _, _ := strings.Cut(te.Field, ".")
		want := hint[top]
		if want == "" {
			want = kind(fieldType(t, top))
		}
		at := ""
		if te.Field != top {
			at = " (at " + te.Field + ")"
		}
		return fmt.Sprintf("%s must be %s, not %s%s", top, want, article(te.Value), at)
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return "there is no field " + name
	}
	return "the input must be a JSON object"
}

// fieldType is the type of t's field whose json name is name (nil if none).
func fieldType(t reflect.Type, name string) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if n, _, _ := strings.Cut(f.Tag.Get("json"), ","); n == name {
			return f.Type
		}
	}
	return nil
}

// kind names a Go type's JSON form for a refusal.
func kind(t reflect.Type) string {
	if t == nil {
		return "a JSON value"
	}
	switch t.Kind() {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int64, reflect.Float64:
		return "a number"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.String {
			return "a list of strings"
		}
		return "a list"
	case reflect.Map:
		if t.Elem().Kind() == reflect.String {
			return "an object whose values are all strings"
		}
		return "an object"
	case reflect.Struct:
		return "an object"
	}
	return "a JSON value"
}

// article is the decoder's name for a JSON value's kind ("array",
// "object", "number") with its article.
func article(v string) string {
	switch v {
	case "array":
		return "a list"
	case "object":
		return "an object"
	case "number", "string", "bool":
		if v == "bool" {
			v = "boolean"
		}
		return "a " + v
	}
	return v
}

// noArguments refuses any input to an operation that takes none but an
// empty object (or nothing, or null).
func noArguments(op string, data []byte) error {
	var input noInput
	if len(bytes.TrimSpace(data)) == 0 || decode(data, &input, "{}") == nil {
		return nil
	}
	return refuse("invalid_input", "%s takes no arguments; call it with {}", op)
}

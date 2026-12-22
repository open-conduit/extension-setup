package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/open-conduit/open-conduit/domain"
	"github.com/open-conduit/open-conduit/extension"
)

// Every operation declares a one-line summary and an input schema.
func TestOperationDocs(t *testing.T) {
	for _, op := range (&Tools{}).Registration().Operations {
		if op.Summary == "" || len(op.Summary) > extension.MaxSummary || strings.ContainsAny(op.Summary, "\r\n") || len(op.Input) == 0 {
			t.Errorf("%s: %q %s", op.Name, op.Summary, op.Input)
		}
	}
}

// A refused input says what was wrong; a probe's refusals say which
// arguments it takes.
func TestInputRefusals(t *testing.T) {
	tools := &Tools{o: Options{OwnProbes: Probes{}}}
	call := func(op func(context.Context, extension.Authority, domain.Payload) (domain.Payload, error), in string) string {
		_, err := op(context.Background(), extension.Authority{}, domain.Payload{Data: []byte(in)})
		var oe *extension.OperationError
		if !errors.As(err, &oe) {
			return fmt.Sprint(err)
		}
		return oe.Code + ": " + oe.Message
	}
	for in, want := range map[string][]string{
		`{"probe":"setup.fs.list","args":{"dir":["~"]},"why":"x"}`:  {"invalid_input", "args must be an object whose values are all strings, not a list", "setup.fs.list takes dir (required): a directory"},
		`{"probe":"setup.fs.list","args":["--dir"],"why":"x"}`:      {"args must be an object whose values are all strings, not a list"},
		`{"probe":"setup.tools","flags":"--x","why":"x"}`:           {`there is no field "flags"`, "setup.tools takes no arguments"},
		`{"probe":"setup.fs.list","args":{"folder":"~"},"why":"x"}`: {`setup.fs.list has no argument "folder"`, "depth: 1 (default) or 2"},
		`{"probe":"setup.fs.list","why":"x"}`:                       {"setup.fs.list needs dir"},
		`{"probe":"setup.nothing","why":"x"}`:                       {"unknown_probe", "setup.fs.list (dir (required)", "setup.tools (no arguments)"},
		`["setup.tools"]`:                                           {"the input must be a JSON object, not a list"},
		`{"probe":1,"why":"x"}`:                                     {"probe must be a string, not a number"},
	} {
		got := call(tools.probe, in)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in %s", in, w, got)
			}
		}
	}
	if got := call(tools.read, `{"args":{"scope":"x"}}`); !strings.Contains(got, `invalid_input: there is no field "args"; give {scopes?, connections?}`) {
		t.Errorf("read: %s", got)
	}
	if got := call(tools.read, `{"scopes":"web"}`); !strings.Contains(got, "scopes must be a list of strings, not a string") {
		t.Errorf("read: %s", got)
	}
	if got := call(tools.validate, `{"apply":true}`); !strings.Contains(got, "setup.validate takes no arguments") {
		t.Errorf("validate: %s", got)
	}
	if got := call(tools.withdraw, `{"change":["c1"]}`); !strings.Contains(got, "change must be a string, not a list") {
		t.Errorf("withdraw: %s", got)
	}
}

// A proposal is refused whole, saying which edit was wrong.
func TestParsePropose(t *testing.T) {
	ok := `{"op":"add","pointer":"/settings/x","value":1}`
	propose := func(title, edits string) string { return `{"title":"` + title + `","why":"y","edits":` + edits + `}` }
	for in, want := range map[string]string{
		propose("Two settings", "["+ok+","+ok+"]"):                        "",
		propose("", "["+ok+"]"):                                           "title is required",
		propose(`a\nb`, "["+ok+"]"):                                       "title must be one line",
		propose("t", "[]"):                                                "a list of 1 to 50 edits",
		propose("t", "["+strings.Repeat(ok+",", maxEdits)+ok+"]"):         "a list of 1 to 50 edits",
		propose("t", ok):                                                  "edits must be a list of {op, pointer, value?} objects, not an object",
		propose("t", "["+ok+`,{"op":"remove","pointer":"/x","value":1}]`): "edit 2: remove takes no value",
		propose("t", "["+ok+`,{"op":"add","pointer":"/scopes/s/secret_refs/k","value":"plain"}]`):   "not_a_reference: edit 2:",
		propose("t", "["+ok+`,{"op":"add","pointer":"/x","value":"ghp_abcdefghijklmnopqrstuvwx"}]`): "looks_like_secret: edit 2:",
		propose("t", `[{"op":"add","pointer":"/x","value":"`+strings.Repeat("v", maxValue/2)+`"},`+
			`{"op":"add","pointer":"/y","value":"`+strings.Repeat("v", maxValue/2)+`"}]`): "at most 65536 bytes together",
		`{"op":"add","pointer":"/settings/x","value":1,"why":"y"}`: `give {title, why, edits: [{op, pointer, value?}, ...]}`,
	} {
		_, err := parsePropose([]byte(in))
		var oe *extension.OperationError
		switch {
		case want == "" && err == nil:
		case want == "" || !errors.As(err, &oe) || !strings.Contains(oe.Code+": "+oe.Message, want):
			t.Errorf("%.200s: %v, want %q", in, err, want)
		}
	}
}

func TestProbeCode(t *testing.T) {
	for err, want := range map[error]string{
		&probeFailure{code: ProbeNeedsInput, reason: "init asked a question"}: ProbeNeedsInput,
		&probeFailure{reason: "an older host gives no code"}:                  ProbeFailed,
		fmt.Errorf("%w: depth is 1 or 2", extension.ErrProbeInput):            ProbeInvalidInput,
		fmt.Errorf("run: %w", context.DeadlineExceeded):                       ProbeTimedOut,
		errors.New("gh is not installed"):                                     ProbeFailed,
	} {
		if got := probeCode(err); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
}

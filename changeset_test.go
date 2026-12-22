package setup

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/open-conduit/open-conduit/extension"
	"github.com/open-conduit/open-conduit/extension/inproc"
)

// A proposal names references, never values, in every secret_refs slot it
// reaches, and nothing the agent reads back or an Event carries holds
// reference text.
func TestReferencesAndRedaction(t *testing.T) {
	for name, c := range map[string]struct {
		pointer, value string
		ok             bool
	}{
		"a reference":           {"/scopes/web/secret_refs/token", `"keyring:github-token"`, true},
		"a stored reference":    {"/scopes/web/secret_refs/token", `"stored:github-token"`, true},
		"a bad stored name":     {"/scopes/web/secret_refs/token", `"stored:Not A Name"`, false},
		"a literal":             {"/scopes/web/secret_refs/token", `"ghp_abc"`, false},
		"not a string":          {"/scopes/web/secret_refs/token", `{"x":1}`, false},
		"a whole secret_refs":   {"/scopes/web/secret_refs", `{"token":"env:GH_TOKEN"}`, true},
		"a literal in the refs": {"/scopes/web/secret_refs", `{"token":"plain"}`, false},
		"a nested scope":        {"/scopes/-", `{"id":"web","secret_refs":{"token":"plain"}}`, false},
		"a nested reference":    {"/scopes/-", `{"id":"web","secret_refs":{"token":"cmd:gh auth token"}}`, true},
		"no secrets at all":     {"/scopes/web/name", `"Web"`, true},
		"a key with no scheme":  {"/scopes/web/secret_refs/key", `"sk-ant-api03-abcdef"`, false},
		"a value with a colon":  {"/scopes/web/secret_refs/key", `"admin:hunter2"`, false},
		"a URL with a token":    {"/scopes/web/secret_refs/key", `"https://user:token@host/x"`, false},
	} {
		err := checkReferences(c.pointer, json.RawMessage(c.value))
		var refusal *extension.OperationError
		if c.ok != (err == nil) || (err != nil && (!errors.As(err, &refusal) || refusal.Code != "not_a_reference")) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct{ pointer, value, want string }{
		"a slot":        {"/scopes/web/secret_refs/token", `"keyring:x"`, `"[redacted]"`},
		"the refs":      {"/scopes/web/secret_refs", `{"token":"keyring:x"}`, `{"token":"[redacted]"}`},
		"nested":        {"/scopes/-", `{"id":"web","secret_refs":{"token":"keyring:x"}}`, `{"id":"web","secret_refs":{"token":"[redacted]"}}`},
		"nothing to do": {"/scopes/web/name", `"Web"`, `"Web"`},
	} {
		if got := string(redact(c.pointer, json.RawMessage(c.value))); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestInFolder(t *testing.T) {
	cs := changeSet{Folders: []string{"web", "a/b"}}
	for pointer, want := range map[string]bool{"/scopes/web/name": true, "/scopes/a~1b/name": true, "/scopes/home/name": false, "/settings/x": false, "/scopes/-": false} {
		if inFolder(cs, pointer) != want {
			t.Errorf("%s: %v", pointer, !want)
		}
	}
}

// Approve all names the open changes it was listed for.
func TestRevision(t *testing.T) {
	a, b := revision([]change{{ID: "c1"}, {ID: "c2"}}), revision([]change{{ID: "c1"}, {ID: "c2"}, {ID: "c3"}})
	if a == b || len(a) != 8 || a != revision([]change{{ID: "c1"}, {ID: "c2"}}) {
		t.Fatalf("revisions: %s %s", a, b)
	}
}

// fakeConfig is a ConfigHost over flat documents: a handle is the document's
// own JSON, and a pointer one of its keys.
type fakeConfig struct{ inproc.ConfigHost }

func (fakeConfig) Edit(_ context.Context, handle, op, pointer string, value json.RawMessage) (inproc.ConfigEdited, error) {
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(handle), &doc); err != nil {
		return inproc.ConfigEdited{}, err
	}
	before, ok := doc[pointer]
	if !ok && op != OpAdd {
		return inproc.ConfigEdited{}, errors.New("nothing is at " + pointer)
	}
	if op == OpRemove {
		delete(doc, pointer)
	} else {
		doc[pointer] = value
	}
	b, _ := json.Marshal(doc)
	return inproc.ConfigEdited{Handle: string(b), Text: b, Before: before}, nil
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// An approved change is made whole or not at all: one whose second edit
// can't be made leaves nothing of its first, and the next still applies.
func TestCandidateMakesAChangeWhole(t *testing.T) {
	cs := changeSet{BaseHandle: `{}`, Changes: []change{
		{ID: "c1", Edits: []edit{{Op: OpAdd, Pointer: "/a", Value: raw(`1`)}, {Op: OpReplace, Pointer: "/a", Value: raw(`2`)}}},
		{ID: "c2", Edits: []edit{{Op: OpAdd, Pointer: "/b", Value: raw(`1`)}, {Op: OpRemove, Pointer: "/gone"}}},
		{ID: "c3", Edits: []edit{{Op: OpAdd, Pointer: "/c", Value: raw(`3`)}}},
	}}
	st := map[string]string{"c1": StateApproved, "c2": StateApproved, "c3": StateApproved}
	got, ids, diags := candidate(context.Background(), fakeConfig{}, cs, st)
	if got.Handle != `{"/a":2,"/c":3}` || !slices.Equal(ids, []string{"c1", "c3"}) {
		t.Errorf("candidate: %s %v", got.Handle, ids)
	}
	if len(diags) != 1 || diags[0].Path != "/gone" || diags[0].Code != "edit_failed" || diags[0].Message != "c2: edit 2 (remove /gone): nothing is at /gone" {
		t.Errorf("diagnostics: %+v", diags)
	}
}

// When the base moves, a change returns to proposed whole if any of its
// edits finds something else or can't be made, and keeps its decision if
// none does.
func TestRefreshReturnsAChangeWhole(t *testing.T) {
	two := func(second edit) []edit { return []edit{{Op: OpAdd, Pointer: "/new", Value: raw(`1`)}, second} }
	set := func() changeSet {
		return changeSet{BaseGeneration: "1", Changes: []change{
			{ID: "same", Since: 3, Edits: two(edit{Op: OpReplace, Pointer: "/kept", Value: raw(`2`), Before: raw(`1`)})},
			{ID: "changed", Since: 3, Edits: two(edit{Op: OpReplace, Pointer: "/moved", Value: raw(`2`), Before: raw(`1`)})},
			{ID: "gone", Since: 3, Edits: two(edit{Op: OpRemove, Pointer: "/gone", Before: raw(`1`)})},
			{ID: "chained", Since: 3, Edits: two(edit{Op: OpReplace, Pointer: "/new", Value: raw(`2`), Before: raw(`1`)})},
			{ID: "applied", Since: 3, Applied: "1", Edits: two(edit{Op: OpRemove, Pointer: "/gone"})},
		}}
	}
	got := refresh(context.Background(), set(), inproc.ConfigBase{Generation: "2", Handle: `{"/kept":1,"/moved":9}`}, fakeConfig{}, 7)
	want := map[string]uint64{"same": 3, "changed": 7, "gone": 7, "chained": 3, "applied": 3}
	for _, c := range got.Changes {
		if c.Since != want[c.ID] {
			t.Errorf("%s: since %d, want %d", c.ID, c.Since, want[c.ID])
		}
	}
	if b := got.Changes[1].Edits[1].Before; string(b) != `9` {
		t.Errorf("the changed edit's before: %s", b)
	}
}

// A change set stored when a change was one edit still loads, and is saved
// as it is now.
func TestStoredSingleEditChange(t *testing.T) {
	var cs changeSet
	if err := json.Unmarshal([]byte(`{"base_generation":"1","changes":[
		{"id":"c1","request":"r","op":"replace","pointer":"/scopes/s/name","value":"T","before":"S","why":"clearer","diagnostics":[{"Path":"/x"}],"withdrawn":true,"since":4},
		{"id":"c2","request":"r2","title":"Two","edits":[{"op":"add","pointer":"/a","value":1},{"op":"remove","pointer":"/b"}],"why":"w","since":5}]}`), &cs); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c1, c2 := cs.Changes[0], cs.Changes[1]
		if c1.ID != "c1" || c1.Request != "r" || c1.Why != "clearer" || !c1.Withdrawn || c1.Since != 4 || len(c1.Diagnostics) != 1 || len(c1.Edits) != 1 ||
			c1.Edits[0].Op != OpReplace || c1.Edits[0].Pointer != "/scopes/s/name" || string(c1.Edits[0].Value) != `"T"` || string(c1.Edits[0].Before) != `"S"` {
			t.Fatalf("the stored change: %+v", c1)
		}
		if c2.Title != "Two" || len(c2.Edits) != 2 || c2.Edits[1].Op != OpRemove {
			t.Fatalf("a change of two edits: %+v", c2)
		}
		b, _ := json.Marshal(cs)
		cs = changeSet{}
		if err := json.Unmarshal(b, &cs); err != nil {
			t.Fatal(err)
		}
	}
}

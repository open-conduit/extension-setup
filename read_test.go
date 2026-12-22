package setup

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/open-conduit/open-conduit/extension"
)

// What a read shows in full is what the call names plus what the change
// set touches; naming neither shows neither, and a connection isn't found
// under a scope's ID.
func TestReadInFull(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(`{"connections":[{"id":"code","secret_refs":{"token":"keyring:x"}}],
		"scopes":[{"id":"web","extensions":[{"name":"github","config":{"repo":"acme/web"}}]},{"id":"api"}]}`), &doc); err != nil {
		t.Fatal(err)
	}
	touchesAPI := changeSet{Changes: []change{{Edits: []edit{{Pointer: "/settings/x"}, {Pointer: "/scopes/api/name"}}}}}
	for _, c := range []struct {
		in   string
		cs   changeSet
		want []string
	}{
		{``, changeSet{}, nil},
		{`{}`, touchesAPI, []string{"scopes/api"}},
		{`{"scopes":["web"]}`, touchesAPI, []string{"scopes/api", "scopes/web"}},
		{`{"scopes":["web","web"],"connections":["code"]}`, changeSet{}, []string{"connections/code", "scopes/web"}},
	} {
		in, err := parseRead([]byte(c.in))
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		full, err := inFull(doc, c.cs, in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if got := slices.Sorted(maps.Keys(full)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.in, got, c.want)
		}
		if s, ok := full["scopes/web"]; ok && !strings.Contains(string(s), `"repo":"acme/web"`) {
			t.Errorf("%s: the scope's config: %s", c.in, s)
		}
		if s, ok := full["connections/code"]; ok && string(s) != `{"id":"code","secret_refs":{"token":"[redacted]"}}` {
			t.Errorf("%s: the connection: %s", c.in, s)
		}
	}
	_, err := inFull(doc, changeSet{}, readInput{Connections: []string{"web"}})
	var oe *extension.OperationError
	if !errors.As(err, &oe) || oe.Code != "unknown_connection" || !strings.Contains(oe.Message, "its connections are: code") {
		t.Errorf("a scope's ID as a connection: %v", err)
	}
}

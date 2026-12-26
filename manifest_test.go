package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/open-conduit/open-conduit/protocol"
)

// The manifest is valid as the host reads it, and its playbook directory
// holds the setup playbook the first-run setup starts on.
func TestManifest(t *testing.T) {
	b, err := json.Marshal(Manifest())
	if err != nil {
		t.Fatal(err)
	}
	m, err := protocol.ParseManifest(b)
	if err != nil {
		t.Fatal(err)
	}
	p := m.Provides
	if !p.EntryGated || !p.ConfigCandidate || !p.CandidateEdits || !p.SecretActions || p.Setup == nil || !p.Setup.FirstRun || len(p.Pages) != 1 || !p.Routes[0].Binding ||
		!m.Allows(protocol.PermissionConfigRead) || !m.Allows(protocol.PermissionProbes) {
		t.Fatalf("manifest: %+v", m)
	}
	// The host prints `init setup --help` from the manifest, so it carries
	// what the setup says of its flags.
	if got, want := p.Setup.Info(), (Setup{}).SetupInfo(); len(got.Flags) == 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("the manifest declares the setup as %+v, want %+v", got, want)
	}
	text, err := os.ReadFile(filepath.Join(PlaybookDir, p.Setup.Type+".md"))
	if err != nil || !strings.Contains(string(text), "{{bin}}") {
		t.Fatalf("playbook: %v", err)
	}
	for _, op := range Operations() {
		if !strings.Contains(string(text), op) && op != OpTrace {
			t.Errorf("the playbook doesn't name %s", op)
		}
	}
}

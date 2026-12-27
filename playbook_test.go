package setup

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/open-conduit/open-conduit/extensions/github"
)

// The setup playbook is a skill with frontmatter, and the probes make
// check allows by name (OWN_PROBES, for `open-conduit extension check`) are
// exactly the package's own: a probe added or renamed here must be named
// there, and a stale name there would hide a playbook typo.
func TestPlaybookAndOwnProbes(t *testing.T) {
	playbook, err := os.ReadFile("playbooks/setup.md")
	if err != nil || !strings.HasPrefix(string(playbook), "---\nname: setup\n") {
		t.Fatalf("the setup playbook has no frontmatter: %v", err)
	}
	makefile, err := os.ReadFile("Makefile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^OWN_PROBES \?= (.+)$`).FindSubmatch(makefile)
	if m == nil {
		t.Fatal("the Makefile sets no OWN_PROBES")
	}
	allowed := strings.Split(string(m[1]), ",")
	var own []string
	for _, p := range (Probes{}).SetupProbes() {
		own = append(own, Type+"."+p.Name)
	}
	slices.Sort(allowed)
	slices.Sort(own)
	if !slices.Equal(allowed, own) {
		t.Fatalf("OWN_PROBES %v, the package's probes %v", allowed, own)
	}
}

// The model grant reaches only the setup session, so the playbook must give
// the work scope the stored key when the daemon has no Claude login, and
// leave a daemon with a login on it.
func TestPlaybookWorkScopeModelCredential(t *testing.T) {
	playbook, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(playbook), "### A model credential for the work scope\n")
	if !ok {
		t.Fatal("the playbook has no section on the work scope's model credential")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	_, noLogin, ok := strings.Cut(section, "- **With no Claude login** (`\"signed_in\": false`)")
	if !ok {
		t.Fatal("the section has no case for a daemon with no Claude login")
	}
	withLogin, _, _ := strings.Cut(section, "- **With no Claude login**")
	_, withLogin, ok = strings.Cut(withLogin, "- **With a Claude login** (`\"login\": \"subscription\"`)")
	if !ok {
		t.Fatal("the section has no case for a daemon with a Claude login")
	}
	if !strings.Contains(withLogin, "Add no credential") || strings.Contains(withLogin, "stored:") || strings.Contains(withLogin, "secret_names") {
		t.Fatalf("a daemon with a Claude login must get no credential change: %q", withLogin)
	}
	for _, want := range []string{
		"`secret_refs: {\"" + ModelSecret + "\": \"stored:" + ModelSecret + "\"}`",
		"`secret_names: [\"" + ModelSecret + "\"]`",
		"`setup.ask_secret`, name `" + ModelSecret + "`",
		"`why`",
	} {
		if !strings.Contains(noLogin, want) {
			t.Errorf("the no-login case doesn't say %s", want)
		}
	}
	if err := checkReferences("/scopes/web/secret_refs/"+ModelSecret, []byte(`"stored:`+ModelSecret+`"`)); err != nil {
		t.Errorf("the reference the playbook proposes is refused: %v", err)
	}
}

// A session may run on an executor with no Claude Code behind it, so the
// playbook says which executors setup runs on, has the agent learn its own
// from read_context before any Claude Code probe, and reuses the
// credential setup.read lists rather than asking for it again.
func TestPlaybookExecutors(t *testing.T) {
	playbook, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	_, session, ok := strings.Cut(string(playbook), "## In a browser session\n")
	if !ok {
		t.Fatal("the playbook has no browser session section")
	}
	session, _, _ = strings.Cut(session, "\n## ")
	for _, want := range []string{"`read_context`", "`executor`", "`claude-code`", "`chat-completions`", "runs no process", "On `claude-code`, start with `setup.probe` `claude-code.status`", "`session.credentials`", "never ask for it again"} {
		if !strings.Contains(session, want) {
			t.Errorf("the session section doesn't say %s", want)
		}
	}
}

// Older releases have no sns package, so the playbook offers CloudWatch
// alarms only where it is listed. The init probe stores no secret, so in a
// session the playbook asks for one, under a name and with a reference the
// session's operations accept.
func TestPlaybookAlarms(t *testing.T) {
	playbook, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(playbook), "\n- **`sns`:**")
	if !ok {
		t.Fatal("the playbook doesn't offer sns")
	}
	section, _, _ = strings.Cut(section, "\nAn agent in a workspace-free scope")
	const secret = "alarms-sns"
	for _, want := range []string{
		"Offer it only when `{{bin}} adapters` lists `sns`",
		"`setup.ask_secret`, name `" + secret + "`",
		"--webhook-secret stored:" + secret + "`",
		"`secret_refs: {\"sns\": \"stored:" + secret + "\"}`",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the sns entry doesn't say %s", want)
		}
	}
	if !secretName.MatchString(secret) {
		t.Errorf("setup.ask_secret refuses the name %s", secret)
	}
	if err := checkReferences("/scopes/alarms/secret_refs/sns", []byte(`"stored:`+secret+`"`)); err != nil {
		t.Errorf("the reference the playbook proposes is refused: %v", err)
	}
}

// between is the part of text after the first start and before the next end.
func between(t *testing.T, text, start, end string) string {
	t.Helper()
	_, rest, ok := strings.Cut(text, start)
	if !ok {
		t.Fatalf("the playbook has no %q", start)
	}
	part, _, ok := strings.Cut(rest, end)
	if !ok {
		t.Fatalf("the playbook has no %q after %q", end, start)
	}
	return part
}

// inOrder checks that text says each of wants, each after the one before it.
func inOrder(t *testing.T, where, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		_, rest, ok := strings.Cut(text, want)
		if !ok {
			t.Errorf("%s doesn't say %q, or says it too early", where, want)
			continue
		}
		text = rest
	}
}

// A new scope picks up every open issue unless it requires a label, so the
// playbook has the owner choose before it writes the config, and says what
// each choice writes. The probe that counts issues is newer than some
// daemons, so a session uses it only where setup.read lists it.
func TestPlaybookWhichIssues(t *testing.T) {
	b, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(b)
	inOrder(t, "the playbook", playbook, "\n## Questions to settle\n", ". **Repositories.**", ". **Which issues.** Before you write a GitHub scope", ". **Scopes.**", "\n## Write the config\n")
	question := between(t, playbook, ". **Which issues.**", ". **Scopes.**")
	for _, want := range []string{
		"**every open issue**", "**only issues carrying a label**", "suggest `agent`", "On a repository with a backlog, recommend the label",
		"gh api --paginate 'repos/OWNER/NAME/issues?state=open&per_page=100'", ".author_association, .user.login",
		"**Give two numbers when you can look:** how many issues are open, and how many of those would start an agent", "The number of lines is how many are open", "Say `open` and `picked_up` both",
		"at least 19", "whatever their association says: anyone who can push", "the connection's own bot App", "`gh api repos/OWNER/NAME/collaborators/LOGIN/permission --jq .permission`",
		"the GitHub `issues` probe if `setup.read` lists it under `probes`", "`picked_up`", "without a number",
		"For a label, pass `--require LABEL` to `init github` (in `flags` for the `open-conduit.init` probe)",
		"`\"labels\": {\"require\": [\"LABEL\"]}` in the entry's `config`",
		"For every open issue, leave both out",
	} {
		if !strings.Contains(question, want) {
			t.Errorf("the question about which issues doesn't say %q", want)
		}
	}
	if command := between(t, playbook, "- `{{bin}} init github ", "`"); !strings.Contains(command, "[--require LABEL]") {
		t.Errorf("the init github command leaves out --require: %s", command)
	}
}

// An issue that starts no agent says nothing about why, so the playbook tells
// the owner whose issues do and which labels keep one back, by the names the
// GitHub extension uses.
func TestPlaybookWhatGetsClaimed(t *testing.T) {
	b, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(b)
	question := between(t, playbook, ". **Which issues.**", ". **Scopes.**")
	behaviour := between(t, playbook, "\n## Behaviour worth telling the owner\n", "\n## ")
	for where, section := range map[string]string{"the question about which issues": question, "the owner's summary of behaviour": behaviour} {
		for _, want := range []string{"repository's owner", "its organisation's members", "its collaborators (anyone who can push)", "the owner's own agents", "without a word on the issue", "`admit.authors`"} {
			if !strings.Contains(section, want) {
				t.Errorf("%s doesn't say %q", where, want)
			}
		}
	}
	var skip []string
	for _, l := range github.DefaultLabels().Skip {
		skip = append(skip, "`"+l+"`")
	}
	claimed := between(t, behaviour, "- **What gets claimed.**", "\n- ")
	for _, want := range []string{"every skip label (" + strings.Join(skip, ", ") + ")", "labelled `scheduled` isn't started either"} {
		if !strings.Contains(claimed, want) {
			t.Errorf("what gets claimed doesn't say %q", want)
		}
	}
	for _, wrong := range []string{"`later`", "Open Supervisor"} {
		if strings.Contains(playbook, wrong) {
			t.Errorf("the playbook says %s", wrong)
		}
	}
}

// The init probe splits its flags at every space, so it refuses a pinned gh
// login, and without --token it answers with the unpinned one, redacted. The
// playbook has a session write the pinned reference in the connection it
// proposes, in a form setup.propose accepts.
func TestPlaybookPinnedLogin(t *testing.T) {
	b, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(b)
	row := between(t, playbook, "| `gh` for GitHub |", "|\n")
	inOrder(t, "the session table", row, "not in `flags`", "`open-conduit.init` without `--token`", "`secret_refs`", "`setup.tools`", "`github.accounts`", "always write the pinned one yourself")
	const pinned = "cmd:PATH auth token --user LOGIN"
	if !strings.Contains(row, "`"+pinned+"`") {
		t.Errorf("the session table doesn't give %s", pinned)
	}
	ref := strings.NewReplacer("PATH", "/opt/homebrew/bin/gh", "LOGIN", "octocat").Replace(pinned)
	if err := checkReferences("/connections/github/secret_refs/token", []byte(`"`+ref+`"`)); err != nil {
		t.Errorf("the reference the playbook proposes is refused: %v", err)
	}
	if probes := between(t, playbook, "- Probes take names and arguments", "\n- "); !strings.Contains(probes, "leave out a flag whose value has a space in it") {
		t.Error("the playbook doesn't say which flags the init probe can't take")
	}
	if rule := between(t, playbook, "- **GitHub** needs no separate token", "\n\n"); !strings.Contains(rule, "never in `open-conduit.init`'s `flags`") {
		t.Error("the ground rule on GitHub doesn't say where a session pins the login")
	}
}

// Setup ends with an agent on an issue the owner picked, once the daemon they
// started passes doctor. The assistant never starts the daemon itself.
func TestPlaybookFinish(t *testing.T) {
	b, err := os.ReadFile("playbooks/setup.md")
	if err != nil {
		t.Fatal(err)
	}
	_, finish, ok := strings.Cut(string(b), "\n## Finish\n")
	if !ok {
		t.Fatal("the playbook has no Finish section")
	}
	inOrder(t, "Finish", finish,
		"Don't start the daemon or install the service yourself: offer the commands and let them run them.",
		"agents start on all of them, as many at once as `settings.concurrency` allows",
		"`{{bin}} serve`", "`{{bin}} service install`",
		"`{{bin}} doctor --check-secrets`",
		"**Offer to start on one issue.** Once doctor passes",
		"read an issue from outside the project before they claim it",
		"`{{bin}} claim SCOPE#12`", "JSON, which ends with `\"message\": \"claimed OWNER/NAME#12\"`",
		"on the **Configuration** page, the scope's section has \"Claim an issue in OWNER/NAME by hand\"",
		"**Start Work**", "It doesn't start on a GitHub issue",
		"`agent-in-progress`", "`{{bin}} tui`", "`agent/issue-12`", "Ask them to tell you when it's running",
		"drop `labels.require`")

	table := between(t, string(b), "| In a terminal | In a session |", "\nHow to propose:")
	inOrder(t, "the session table", table, "`setup.trace`", "doesn't stand in for a real issue", "`setup.applied`", "offer to start on one issue", "**Configuration** page", "`setup.ask`", "rather not start one now", "`finished`")
}

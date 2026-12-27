package setup

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/open-conduit/open-conduit/extension"
)

// DefaultScopeID is the scope `init setup` writes, and the one the daemon
// runs on when it starts with no config file.
const DefaultScopeID = "setup"

// DefaultModels are the models a session may choose in the scope Scope writes.
var DefaultModels = []string{"opus", "sonnet"}

// ModelSecret is the secret the first-run scope's model grant selects. Its
// default variable is ANTHROPIC_API_KEY.
const ModelSecret = "anthropic-api-key"

// DefaultGrants are what the operator may turn on for one session in the
// scope Scope writes: a shell with file access, their own MCP servers and
// claude.ai connectors, and a stored model credential. The credential is a
// grant so that a session without it keeps using a Claude login, and a
// value not stored yet fails only a session that took it.
func DefaultGrants() []any {
	return []any{
		map[string]any{"name": "shell", "label": "Run commands, and read and edit files, on this machine",
			"operations": []string{}, "config": map[string]any{"builtin_tools": []string{"Bash", "Read", "Edit", "Write", "Glob", "Grep"}}},
		map[string]any{"name": "connectors", "label": "Your MCP servers and claude.ai connectors",
			"operations": []string{}, "config": map[string]any{"strict_mcp": false}},
		map[string]any{"name": "model", "label": "A stored Anthropic API key: first add " + ModelSecret + " on the Secrets page",
			"operations": []string{}, "secret_names": []string{ModelSecret}},
	}
}

var (
	scopeID   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)
)

// ChatSecret is the secret a scope on a Chat Completions endpoint sends as
// its bearer token, unless `init setup` is given another.
const ChatSecret = "model-api-key"

// Endpoint is an OpenAI-compatible Chat Completions endpoint for a setup
// scope (OpenRouter, LiteLLM, a local server): its API root, the models a
// session may choose (the first is the default) and the secret holding its
// key ("" sends none).
type Endpoint struct {
	BaseURL string
	Models  []string
	Secret  string
}

// Scope is a setup scope with the given ID: the `setup` entry and route,
// bound to a Claude Code agent with its built-in tools off, the toolbelt as
// its only MCP server and only the operations a session may have (the
// operator may turn on DefaultGrants for one session), starting on the setup playbook in session
// mode. It passes ValidateBinding.
func Scope(id string) json.RawMessage {
	return scope(id, map[string]any{"name": "agent", "executor": Executor, "requires": map[string]any{"toolbelt": "mcp"},
		"secret_names": []string{}, "grants": DefaultGrants(),
		"config": map[string]any{"playbook": "setup", "args": "session", "builtin_tools": []string{}, "strict_mcp": true, "models": DefaultModels}},
		map[string]any{ModelSecret: "stored:" + ModelSecret})
}

// ChatScope is a setup scope with the given ID whose sessions run on a Chat
// Completions endpoint (the chat-completions executor, which runs no
// process: its agent reaches the world only through the toolbelt). The
// model each session uses is the operator's choice when starting it, from
// the endpoint's Models. Its key, when it takes one, is a stored secret
// the operator adds on the Secrets page before the first session. It
// passes ValidateBinding.
func ChatScope(id string, e Endpoint) json.RawMessage {
	config := map[string]any{"base_url": e.BaseURL, "model": e.Models[0], "models": e.Models, "playbook": "setup", "args": "session"}
	names, refs := []string{}, map[string]any{}
	if e.Secret != "" {
		config["api_key_secret"] = e.Secret
		names, refs = []string{e.Secret}, map[string]any{e.Secret: "stored:" + e.Secret}
	}
	return scope(id, map[string]any{"name": "agent", "executor": ChatCompletions, "requires": map[string]any{"toolbelt": "sdk"},
		"secret_names": names, "config": config}, refs)
}

// scope is a setup scope around its agent binding, which it gives the
// operations a session may have.
func scope(id string, binding map[string]any, refs map[string]any) json.RawMessage {
	ops := append(append([]string{}, builtins...), Operations()...)
	binding["operations"] = ops
	scope := map[string]any{
		"id": id, "name": "Setup",
		"authorization": map[string]any{"connections": []string{}, "read_scopes": []string{}, "operations": ops},
		"extensions":    []any{map[string]any{"name": Type, "type": Type, "secret_names": []string{}, "config": map[string]any{}}},
		"routes": []any{map[string]any{"name": Type, "handler": Type, "binding": "agent", "active_policy": "inject",
			"unsupported_fallback": "queue", "error_fallback": "queue", "config": map[string]any{}}},
		"bindings":    []any{binding},
		"secret_refs": refs,
	}
	b, _ := json.Marshal(scope)
	return b
}

// Setup is `open-conduit init setup`: it adds a setup scope to the config
// file, for an operator who wants it written before the daemon starts.
type Setup struct{}

var _ extension.Setup = Setup{}

// setupUsage is what `init setup` advertises: the Claude Code scope, or
// with --base-url the ChatScope on an OpenAI-compatible endpoint.
const setupUsage = "[--scope ID] [--base-url URL --models M1,M2 [--api-key-secret NAME | --no-api-key]]"

func (Setup) SetupInfo() extension.SetupInfo {
	return extension.SetupInfo{Type: Type, Summary: "a scope for setting Open Conduit up from the web view", Usage: setupUsage,
		Flags: extension.SetupFlags(new(setupFlags).set(), setupUsage), FirstRun: true}
}

// setupFlags are init setup's flags as given.
type setupFlags struct {
	scope, baseURL, models, secret string
	noKey                          bool
}

// set is the FlagSet that reads f, with each flag's help.
func (f *setupFlags) set() *flag.FlagSet {
	fs := flag.NewFlagSet("init setup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.scope, "scope", DefaultScopeID, "the `ID` to give the scope this adds")
	fs.StringVar(&f.baseURL, "base-url", "", "run sessions on the OpenAI-compatible endpoint (OpenRouter, LiteLLM, a local server) at `URL`, such as https://openrouter.ai/api/v1; left out, they run on Claude Code")
	fs.StringVar(&f.models, "models", "", "with --base-url, the endpoint's models a session may choose from: `M1,M2`, the first being the default")
	fs.StringVar(&f.secret, "api-key-secret", "", "with --base-url, the `NAME` of the stored secret that holds the endpoint's API key, never the key itself; left out, it is "+ChatSecret)
	fs.BoolVar(&f.noKey, "no-api-key", false, "with --base-url, send no API key, for an endpoint that takes none")
	return fs
}

func (Setup) Setup(_ context.Context, _ extension.SetupHost, args []string) (extension.SetupResult, error) {
	usage := func(format string, a ...any) (extension.SetupResult, error) {
		return extension.SetupResult{}, fmt.Errorf("%w: "+format+" (usage: init setup "+setupUsage+")", append([]any{extension.ErrSetupUsage}, a...)...)
	}
	var f setupFlags
	fs := f.set()
	if err := fs.Parse(args); err != nil {
		return usage("%w", err)
	}
	if fs.NArg() != 0 {
		return usage("unknown argument %q", fs.Arg(0))
	}
	id, e := f.scope, Endpoint{BaseURL: f.baseURL}
	if !scopeID.MatchString(id) {
		return usage("--scope must be a scope ID such as setup")
	}
	if e.BaseURL == "" {
		if f.models != "" || f.secret != "" || f.noKey {
			return usage("--models, --api-key-secret and --no-api-key go with --base-url")
		}
		return extension.SetupResult{Scope: Scope(id),
			Summary: []string{"Added scope " + id + ": start a setup session from it in the web view. Its sessions run on Claude Code."},
			Next:    []string{"open-conduit serve", "open-conduit web"}}, nil
	}
	if u, err := url.Parse(e.BaseURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return usage("--base-url must be an http or https URL with a host and no credentials, query or fragment, such as https://openrouter.ai/api/v1")
	}
	for _, m := range strings.Split(f.models, ",") {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(e.Models, m) {
			if !modelName.MatchString(m) {
				return usage("--models: %q is not a model name", m)
			}
			e.Models = append(e.Models, m)
		}
	}
	if len(e.Models) == 0 {
		return usage("--base-url needs --models, the models a session may choose (the first is the default)")
	}
	switch {
	case f.noKey && f.secret != "":
		return usage("give --api-key-secret or --no-api-key, not both")
	case f.noKey:
	case f.secret == "":
		e.Secret = ChatSecret
	case !secretName.MatchString(f.secret):
		return usage("--api-key-secret must be a secret name such as %s", ChatSecret)
	default:
		e.Secret = f.secret
	}
	summary := []string{"Added scope " + id + ": start a setup session from it in the web view. Its sessions run on " + e.BaseURL + " (" + strings.Join(e.Models, ", ") + ")."}
	if e.Secret != "" {
		summary = append(summary, "Before the first session, add the endpoint's API key as "+e.Secret+" on the Secrets page, or with: open-conduit secret set "+e.Secret)
	}
	return extension.SetupResult{Scope: ChatScope(id, e), Summary: summary, Next: []string{"open-conduit serve", "open-conduit web"}}, nil
}

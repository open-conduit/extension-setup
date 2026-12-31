# extension-setup

Open Conduit's web setup assistant, as an installed extension package.

From the web view's Setup page, the operator starts a session: an agent running the setup playbook looks at the machine, says what it finds, asks what the operator wants and proposes config changes. A change is one thing the operator would recognise, with a title in their words and every edit it needs: they approve or reject it whole, validate what they approved, and apply it. The agent never changes the config itself.

The operator can start a session with a request ("let the Slack agent open PRs in acme/web"). It is the first message of the conversation, and the agent works from it instead of asking what they want. Its first line titles the session's Work; a session started without one is "Setup session" until the operator's first message or answer.

A session can ask for a credential in the page: `setup.ask_secret` draws a password field and a file picker (for a multi-line value such as a GitHub App's private key) through the public `extension.Action.Secret` contract, the web view stores the value as the signed-in operator, and the agent learns only that the name is stored.

A first-run session needs a model credential before it can do anything. With no Claude login on the machine, the operator adds `anthropic-api-key` on the Secrets page and turns on the `model` grant when starting the session. The key reaches only a session that took the grant, so a session without it keeps using a Claude login. Until the key a session would need is stored, the scope refuses to start it and names the secret to store on the Secrets page; that covers `anthropic-api-key` with the grant, and an endpoint's `api_key_secret`. The operator stores it once: `setup.read` tells the session which secret its own credential is, and the playbook proposes that secret for the work scope rather than asking for it again.

## Which executors setup runs on

A session's agent must have no shell, so the setup route refuses every binding but these:

- **An executor that runs no process** the agent controls: one that declares `no_process` in its capabilities, whatever its name. `chat-completions` is one. Its agent reaches the world only through the toolbelt.
- **`claude-code` with its shell off** (`"builtin_tools": []`). The operator may still turn a shell on for one session with the `shell` grant.

Everything else is refused, including codex: its sandbox limits what a command may do, but its agent can still run commands and read files. On every executor the binding may have only `read_context`, `wait`, `declare_outcome` and `setup.*`.

`open-conduit init setup` writes the `claude-code` scope. The session's Work context and `setup.read` both name the executor, so the playbook runs `claude-code.status` only on Claude Code.

When the model is behind an OpenAI-compatible endpoint (OpenRouter, LiteLLM) rather than Claude Code, start there instead:

```sh
open-conduit init setup --base-url https://openrouter.ai/api/v1 --models anthropic/claude-opus-5.5,anthropic/claude-sonnet-5.5
open-conduit secret set model-api-key
```

That writes a `chat-completions` binding with `base_url`, `models` (the first is the default; the model is chosen per session on the Setup page, as on Claude Code), `api_key_secret`, `playbook: setup` and `args: session`. The endpoint's key is the stored secret `model-api-key`, added on the Secrets page or with `open-conduit secret set` before the first session; `--api-key-secret NAME` names another, and `--no-api-key` is for an endpoint that takes none (a local LiteLLM, say). A session there asks questions and asks for secrets as on Claude Code: the executor ends its turn when `setup.ask`, `setup.ask_secret` or `setup.await_apply` parks the session, and resumes the conversation with the answer, or with whatever the operator did instead (a message, a rejection, the apply). An approval alone starts no turn: Approve, Reject and Apply are in the conversation, and the agent hears the apply.

The package speaks only Open Conduit's extension protocol, through `protocol/sdk`. It is built from this repository and doesn't run inside Open Conduit.

## How it ships

- **Bundled.** Each Open Conduit release archive carries this package under `extensions/setup/`, beside the `open-conduit` binary. Open Conduit finds it there, so a fresh install with no config starts on a setup scope: the package's setup is the first-run setup (`setup.first_run`).
- **Installed.** An operator can install another build with `open-conduit extension install`. A copy in `<config dir>/extensions/setup/` replaces the bundled one, even when the installed copy is refused. Remove it with `open-conduit extension remove setup` to go back to the bundled copy.

Open Conduit pins the version it bundles with a `tool` directive in its `go.mod`, and builds the package from that version.

## Compatibility

- **Protocol:** version 1.
- **Open Conduit:** the commit this module's `go.mod` requires, or later. A build that lacks a surface the manifest declares (`entry_gated`, route `binding`, `setup.first_run`, pages, `config_candidate`, `candidate_edits` and `secret_actions`) refuses the package at install and at start, so a host that can't take a secret privately never draws the request as a text box, and one that can't draw every edit of a change never offers to approve it.
- **KV:** the change sets live in `setup.changesets` and the sessions' questions in `setup.sessions`, as they did when setup was compiled into Open Conduit, so sessions in flight carry over.

## Layout

- The root package is the extension: the session route and Work kind, the agent's `setup.*` operations, the operator's actions, the page's panels, the change set and the applied hook.
- `cmd/setup-extension` serves it, and prints the package files (`package-manifest`, `package-certification`).
- `playbooks/setup.md` is the setup playbook. Open Conduit adds it to the agent's plugin and fills in `{{bin}}`.

## Developing

```sh
make check                          # gofmt, vet, tests with -race, build, package, extension check
make certify                        # certify with Open Conduit main
make certify OPEN_CONDUIT_REF=v1.10.0
```

`make package` writes the package directory to `dist/setup`, and `make extension-check` lints it with `open-conduit extension check`: a playbook that names an operation neither the package nor Open Conduit registers fails. The package's own probes are allowed by name (`OWN_PROBES`), and a test keeps that list in step with the probes it serves.

The tests run on core's test tooling, so none needs a real service or a real Claude Code:

- `store_test.go` runs the KV store over `protocol/sdk/sdktest`, an in-memory host.
- `daemon_session_test.go` and `daemon_changeset_test.go` run the package in the real daemon with `extensiontest`, with a scripted stand-in for the Claude Code CLI or a fake OpenAI-compatible endpoint (`httptest`) for `chat-completions`, and check the Setup page through the management client's pages, panels and actions. `extensiontest` builds `open-conduit` and `os` at the version `go.mod` pins, from its `tool` directives. CI runs `make check`, and `make certify` against Open Conduit's `main` and its latest release. A release older than the commit `go.mod` requires is skipped.

Made by [Intellicution](https://intellicution.com/).

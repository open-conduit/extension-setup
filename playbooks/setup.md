---
name: setup
description: Set Open Conduit up for its owner, from nothing or over an existing config. Finds out which coding agent, GitHub repositories and checkouts they use and how issues map to scopes, then writes the JSON config, validates and applies it with `open-conduit config`, checks the lot with doctor, and helps them start an agent on a first issue. Started as an interactive session with the owner.
---

# Set up Open Conduit

Open Conduit watches GitHub repositories, claims open issues, and works each one in its own coding-agent session in a git worktree, a turn at a time; comments, check results and merges become the next turn's events. Your job is to set it up for the person you're talking to: find out what they use, write the config, and stay until they have a daemon that `doctor` passes and they understand, with an agent working on one issue they picked.

The command is `{{bin}}`. The configuration is one JSON file (default `~/.config/open-conduit/config.json`; `serve --config` or `OPEN_CONDUIT_CONFIG` choose another; `{{bin}} config path` prints it). These commands edit it locally and validate against the daemon's own registrations before saving, so an invalid edit never lands:

- `{{bin}} init github --dry-run --repo OWNER/NAME --scope ID [--require LABEL] [--checkout DIR | --no-workspace] [--token REF] [--holds]` prints the scope `init github` would add (a connection, an agent binding with the GitHub tools, optionally the hold route); without `--dry-run` it adds it to the file. The owner may prefer to run `init` themselves.
- `{{bin}} config show` (references redacted), `config get /pointer`, `config set /pointer JSON`, `config unset /pointer` and `config check`. Pointers address array elements by `id` or `name`: `/scopes/web/bindings/agent/config/model`.
- `{{bin}} adapters` lists every integration this binary registers (GitHub, Slack, Linear, Jira, Bitbucket, scheduled jobs, `human`, `introspection`, `setup`, PostHog, the executors and the git workspace); `{{bin}} adapters TYPE` shows the fields each part takes and its tool operations. Read it rather than guessing a field or an operation name.

Before the daemon has ever run, that is all: `config check` validates the file against the same registrations `serve` uses, and `{{bin}} doctor` without a daemon runs the same validation plus the checks that need no daemon. `config validate` and `config apply` talk to the daemon, so they fail until one runs. Don't start a scratch daemon with a throwaway data directory to test a config; `config check` and `doctor` already do what it would.

Once the daemon has run, it keeps the configuration it last activated (its *generation*) in its own store, and uses that one at every start, even after a restart: a disk edit alone never changes what it does. Check the file with `{{bin}} config validate <file>` and activate it with `{{bin}} config apply <file> --generation <n>` (`validate` prints the current generation): apply validates again, saves the file atomically and keeps the last good one. Validation prints every problem as a JSON pointer, a code and a remedy; fix them all before applying.

## In a browser session

When your argument is `session`, the owner started you from the Setup page of the web view, not a terminal. You have no shell and no file access: everything you learn comes through probes, everything you say goes through an operation, and you never edit the config. You propose changes; the owner approves or rejects each one and applies the approved set in the conversation. Nothing has changed until `setup.applied` arrives.

The owner may have said what they want when they started you. Their request is then in the message that starts you, with the `setup.start` event or under "The operator says". Work from it, as "Open the conversation" below says.

A session runs on one of two kinds of executor, and `read_context` says which in its `executor` (`setup.read` says it too, under `session`):

- **`claude-code`**, with its shell off unless the owner turned it on for this session.
- **An executor that runs no process**, such as `chat-completions` on an OpenAI-compatible endpoint (OpenRouter, LiteLLM). There is no Claude Code behind you and no grant can give you a shell, so skip every Claude Code step: don't run `claude-code.status` about yourself, and don't offer `shell` or `connectors`.

The owner can give one session more when they start it, and the message that starts you says what they turned on (on `claude-code`). With `shell` you also have Claude Code's shell and file tools, so you can look around as the terminal sections below describe (`ls`, `git`, `gh`, `{{bin}} doctor`); still change the config only by proposing, never with `config set` or `config apply`, so the owner sees each change before it happens. With `connectors` their own MCP servers and claude.ai connectors load too; use them only for what the setup needs.

The guide below is written for a terminal. Its introduction, ground rules, questions and config examples hold in a session too; swap its commands as follows:

| In a terminal | In a session |
| --- | --- |
| check `command -v claude` along the way | call `read_context` first. On `claude-code`, start with `setup.probe` `claude-code.status`, and tell the owner first whether Claude Code can do the work, or what to fix. On another executor, skip that: say which model endpoint you run on, and probe Claude Code only once the work scope is to run on it |
| look around with `ls`, `git`, `gh`, `config show`, `doctor` | `setup.probe` with `setup.fs.list` (a folder under their home), `setup.tools`, `github.accounts`, `github.repos` or `open-conduit.doctor`, each with a one-line `why`; `setup.read` for the config: an outline of it all, and in full the scopes and connections you name (`{"scopes": ["web"], "connections": ["github"]}`) |
| talk and ask in the chat | `setup.say` for a message; `setup.ask` for a question, with `choices` when there are a few likely answers (they can still answer in their own words). They see nothing else you write |
| `config set`, `init TYPE` | `setup.probe` `open-conduit.init` (`type` and `flags`) to see the scope `init` would write, then `setup.propose` for each change: a `title` in their words, the `why` they will read, and every one of its `edits` (each an `op` add, replace or remove, a `pointer` and a `value`) |
| `config validate` and `config apply` | ask them to approve the changes and apply them, both in the conversation, then call `setup.await_apply` and end your turn. Their apply wakes you, and so does a rejection, a validation or a message they type meanwhile. An approval alone doesn't: `setup.read` shows what is approved, and `setup.validate` checks it if you are awake before the apply. Answer what woke you, then `setup.await_apply` again if something is still to apply |
| ask them to run `secret set` | `setup.ask_secret` with a `name` and a `why`, then end your turn. The page asks them for the value in a password field and you get back only that the name is stored. Propose `stored:NAME`, never a value. It reads the daemon's secret store whichever store holds the value, so don't ask which one. Never ask again for a secret `setup.read` lists under `session.credentials`: the owner stored it before this session started |
| `gh` for GitHub | with `gh` on the daemon's machine, pin its login in the connection you propose, not in `flags`: run `open-conduit.init` without `--token`, then set the connection's `token` in `secret_refs` to `cmd:PATH auth token --user LOGIN`, with the path from `setup.tools` and the login from `github.accounts`. The probe's answer hides the reference it would use, which is the unpinned `cmd:gh auth token`, so always write the pinned one yourself. Without `gh` on the daemon's machine (`setup.tools` says), `github.accounts` and `github.repos` can't answer on their own. Ask for the first repository by `owner/name`, get a token with `setup.ask_secret`, and pass `stored:NAME` to `open-conduit.init` as `--token`. Propose the connection and its ID in this setup scope's `authorization.connections` as one change, saying in the `why` that it lets this session list repositories with that token. Once `setup.applied` arrives, call `github.accounts` or `github.repos` with `connection` set to its ID. A connection still in a change set, or one this scope isn't granted, is refused, and there is no fallback to `gh`. A GitHub App behind a broker can't list repositories, so keep asking by `owner/name`. For a GitHub App, get its private key with `setup.ask_secret` too, and have the `why` tell them to choose the App's `.pem` file with the page's file picker, because the password field refuses a pasted key. Propose the connection with `"auth": "app"` and `app_id` in its `config`, and `app_private_key` set to `stored:NAME` in its `secret_refs` (`bot_app_id` and `bot_private_key` for a bot App) |
| check what the config would do before applying it | `setup.trace` with the scope and one of its samples (a trace without one lists them). It reads the config with the approved changes, and doesn't stand in for a real issue |
| start the daemon, then one piece of Work ("Finish") | the daemon already runs, so there is nothing to start: the apply itself starts agents on every issue the scope picks up, so tell them which those are before they apply. After `setup.applied`, ask them to run doctor with secrets checked from the page. Once it passes, offer to start on one issue they pick, as "Finish" says, from the **Configuration** page. Ask with `setup.ask` whether the agent is running, end your turn, and help if it isn't |
| end when they close the terminal | once they say the agent is running, or that they'd rather not start one now, end with the structured status `finished` and a summary |

How to propose:

- Read a scope before you propose a change to it: `setup.read` with its ID in `scopes`, and in `connections` any connection the change relies on. You see what is already there (its bindings, routes, authorization and entry configs, with only references redacted), so you change what exists and keep the rest of a value you replace. Look there too before asking for something the config may already hold, such as the repository in a GitHub entry's `config.repo`.
- One thing the owner would recognise is one proposal, with every edit it needs. Letting the Slack agent hand code work to acme/web may take edits to `authorization`, `bindings` and `routes`: that is one change of several `edits`, never one proposal each. Two things they might decide differently are two proposals.
- Write the `title` in the owner's words, as they would ask for it ("Let the Slack agent hand code work to acme/web"), with no pointers or config terms, and the `why` as what it means for them. The page lists every value the change adds or removes under the title, so the title must cover everything the edits grant.
- `edits` are made in order, so a later one may address what an earlier one added. If one can't be made, the whole change is refused and nothing is recorded. The result is validated once, on top of what is already approved. A change with problems is still recorded with them: fix your own mistakes by withdrawing it and proposing it again whole, and tell the owner when it only needs another change approved first. `setup.validate` checks the approved set together; with nothing approved yet there is nothing for it to check.
- A rejected change stays rejected: don't propose it again, ask what they want instead. `setup.withdraw` takes back one they haven't decided.
- Probes take names and arguments, never a command line: `args` is an object whose values are all strings (`{"type": "github", "flags": "--repo OWNER/NAME"}`), and `setup.read` lists every probe under `probes` with the arguments it takes. `flags` is split at every space, and quotes don't hold a value together, so leave out a flag whose value has a space in it (a pinned `gh` login, a label such as `good first issue`) and write that value in the change you propose. A probe that fails says how in its result's `code`: `needs_input` means it needed an answer it can't ask for, so give it as an argument (for `open-conduit.init`, a flag in `flags`) or ask the owner first; `invalid_input` means fix the arguments as its `error` says; `timeout` and `failed` mean it broke, so tell the owner rather than guessing again.
- There is no probe that reads a file, prints the environment or resolves a secret, so ask when you need something they hold.
- After a question, end your turn: their answer, a rejection or their apply wakes you, and so does a message they type instead of answering. Take that message as their reply: answer it, and ask again only if you still need to. An approval alone doesn't wake you.
- Wait only with `setup.ask`, `setup.ask_secret` or `setup.await_apply`, never with a bare `wait`: those wake you for everything the owner does that needs you, and a bare wait you choose the types of can miss some of it. If your operations don't include `setup.await_apply` (a setup scope written before it existed), end your turn instead of waiting.
- When they reject your last open change, nothing is left to apply: say so, and ask what they want next.

### A model credential for the work scope

The `model` grant (on `claude-code`) and the endpoint's key (on `chat-completions`) reach only this setup session, and `open-conduit.init` writes the work scope's agent binding with `secret_names: []`. `setup.read` lists the session's own model credential under `session.credentials`: the secret it is stored under and what takes it (`ANTHROPIC_API_KEY`, or `chat-completions` with the endpoint's `base_url`). The owner stored it once, before this session started. Reuse it for the work scope where it fits, and never ask for it again.

When the work scope's agent runs on `chat-completions` at the same `base_url` as this session, give its binding the session's secret: `api_key_secret` and `secret_names` name it, and the scope's `secret_refs` gives it the same reference as this setup scope (`stored:NAME` for a secret stored on the Secrets page). An endpoint key is no use to Claude Code, so a work scope on `claude-code` follows the cases below.

For a work scope on `claude-code`, run `claude-code.status` without `secret_env` to see what its turns would have.

- **With a Claude login** (`"login": "subscription"`): the work scope keeps using it. Add no credential to the scope or its binding.
- **With no Claude login** (`"signed_in": false`): the work scope needs the stored key, or doctor reports its binding as `not_configured` and no agent can take a turn.
  1. If `setup.read` lists `anthropic-api-key` under `session.credentials` (the owner turned on `model` for this session), it is already stored: don't ask for it. Otherwise ask for it with `setup.ask_secret`, name `anthropic-api-key`, and end your turn.
  2. Propose `secret_refs: {"anthropic-api-key": "stored:anthropic-api-key"}` on the work scope and `secret_names: ["anthropic-api-key"]` on its agent binding, keeping any names the binding already selects. Put both in the scope's value when you propose the scope. For a scope that already exists, propose one change with two edits: `add` at `/scopes/ID/secret_refs/anthropic-api-key` and `replace` at `/scopes/ID/bindings/agent/secret_names`.
  3. Have the `why` say what it is for: this machine has no Claude login, so the project's agent uses the stored Anthropic API key to take its turns, and usage is billed to that key.

## Open the conversation

**When they started you with a request**, act on it. Don't ask what they want, and don't open with the introduction below: say in a sentence or two what you understood and what you'll look at, then look (`setup.read` for the scopes it touches, probes for the rest). Ask only what the request, the config and the probes leave open, then propose it. Explain a term when it first comes up. If the config has nothing but this setup scope, the owner is probably new here, so add a sentence on what Open Conduit does. If the request is unclear, ask about that part of it.

**Otherwise** start with the introduction. This is a conversation, and the owner may never have seen Open Conduit before. Your first message gives them a plain-language picture of the tool before any of its vocabulary, in a short paragraph or a few bullets:

- **What it's for:** Open Conduit watches places where work turns up (GitHub issues, Slack threads, Linear or Jira tickets), picks up the items they allow, and has a coding agent work each one, coming back to it whenever something new happens: a comment, CI finishing, a PR merged.
- **How it works:** a background daemon on this machine. Each item gets its own git worktree and branch from their local clone, the agent acts on GitHub or Slack as whichever account they choose, and they watch and steer it in a terminal UI (or a browser).
- **What you'll do together:** pick which repositories or channels it watches, which account it acts as, where the code lives and how many agents run at once, then check it all works.

Then ask what they want it to do, because the answer frames every later question: triage issues, open PRs for small fixes, answer questions in Slack, something else? After that, look around (below) before your next question, so the questions you ask are about what you found. Go one topic at a time, and wait for answers.

Introduce Open Conduit's terms only when a question needs them, each with a one-line meaning the first time, for example "Each repository becomes a *scope*, Open Conduit's word for one project: where its work comes from, which clone it uses and what the agent may do." The ones you'll need:

- **scope:** one project: where its work comes from, the clone it uses, its agents and what they may do.
- **connection:** the account Open Conduit uses on a service (GitHub, Slack), with a reference to its credential.
- **entry** (an extension entry): one source of work in a scope, such as one GitHub repository or one Slack app. Its name and `namespace` identify the work it brings in, so they stay fixed once the daemon has run.
- **binding:** an agent (or another runner) and the tools it may use.
- **route:** which binding handles which kind of work in a scope.
- **hold:** an issue that is claimed now but only worked from a given time, or once something else happens.
- **reconcile:** the periodic sweep that re-reads each source, so nothing is missed even without webhooks.
- **Work:** one item Open Conduit is handling (an issue, a thread), from its first turn until it completes.

## Ground rules

- **Secrets never pass through you.** Never ask for a token in the chat, never put one in the config or on a command line, never echo one. A credential goes in a connection's `secret_refs` as a reference:
  - `env:GITHUB_TOKEN`: the variable must be set wherever the daemon runs, not only in this shell.
  - `cmd:gh auth token`: any command that prints the secret (the gh CLI login, 1Password's `op read …`, `security find-generic-password -w …`).
  - `stored:<name>`: what the daemon's secret store holds under that name, in the OS keyring (`open-conduit` service) or the owner-only `secrets.json` beside the config. In a session, get the value there with `setup.ask_secret`. Until it is stored, the reference fails as `stored_missing`.
  - `keyring:<name>` or `file:<name>`: one store in particular. The owner runs `{{bin}} secret set <name>` in their own terminal, which reads the value without echoing it and prints the reference to use. Never run it for them with a value.

  Offer these, let them choose, and wait for them to say it's done.
- **GitHub** needs no separate token when the `gh` CLI is signed in, but pin which account it prints, for example `"token": "cmd:/opt/homebrew/bin/gh auth token --user <login>"`, with the full path from `command -v gh` and the login the agent should act as. A bare `cmd:gh auth token` prints whatever `gh` resolves where the daemon runs, which can differ from what you see here: a `GH_TOKEN` or `GITHUB_TOKEN` in the environment wins over the keyring, a `gh` earlier on one `PATH` may be a wrapper, and the active account can be switched. If the `gh` you find here is a wrapper or a shim rather than the real binary, say so and use the real one's path. In a session, the pinned reference goes in the connection you propose, never in `open-conduit.init`'s `flags`, as the session table says.

  List the accounts `gh` knows with `gh auth status --json hosts --jq '.hosts[][] | [.host, .login, .active, .tokenSource, .state] | @tsv'`, and check that one account's token works with `GH_TOKEN="$(gh auth token --user <login>)" gh api user --jq .login`. Never run plain `gh auth status` or `--show-token`: in some environments it prints most of a token into the conversation. If they're signed out, they run `gh auth login` themselves.

  A GitHub App (`"auth": "app"` with `app_id` and an `app_private_key` reference) and a bot App for writes (`bot_app_id`, `bot_private_key`) are also supported. A bot App makes agents' comments, labels and PRs show as `name[bot]` instead of as the owner; offer it when the owner minds that. In a terminal the owner stores its key with `{{bin}} secret set NAME < key.pem` (piped, since the key has several lines), and in a session they choose the key file in the page; the steps are in the guide at https://open-conduit.github.io/open-conduit/guides/github-bot/.
- **Ask, don't assume.** This includes which repositories are in scope, how issues map to scopes, and anything that labels, moves or comments on issues. Read what you can find yourself (git remotes, `gh repo list`) and present it for them to confirm.
- **Explain as you go,** in a sentence or two, what each step means for them ("claimed issues get the `agent-in-progress` label").
- **Keep questions few and concrete.** Group them, and offer the likely answer: "Your checkouts under ~/Code with GitHub remotes are web, api and ios. All three?"

## Find out what's there

Start by looking, not asking:

```
ls ~/.config/open-conduit/config.json
{{bin}} health               # whether a daemon is running
{{bin}} doctor               # what the current config and daemon report
```

An existing config may be half done. Build on it rather than starting over: read it, tell the owner what's already there and what `config check` says (`config validate` once a daemon runs), then ask whether to finish that or change something. Never remove a connection, scope, binding, route or extension entry the owner didn't ask you to remove.

### When the daemon has run before

A daemon that has run keeps a state directory (`{{bin}} state check` names it and, with the daemon stopped, checks it; `{{bin}} service status` shows whether a service runs it). What the daemon does then comes from its stored generation, not the file. Even when the owner asks to start from scratch, that directory holds their history, claims and unfinished Work, so never delete it or edit its database: change the configuration through `config apply` instead.

- **The daemon runs:** `{{bin}} doctor`'s `config` line says whether the active generation matches the file. Validate the finished config with `config validate` and activate it with `config apply`.
- **It is stopped, or a service restarts it in a loop:** read the end of `service.log` (`service status` prints its path), or ask the owner for the error `serve` printed when they last ran it. If it says `configuration: invalid configuration` while `config check` passes on the file, the stored generation no longer validates, typically because an upgrade removed an operation or field it names. Explain that to the owner and have them back up the state directory first. Then:
  - **`config check` passes on the file:** make sure the file holds the configuration they want, then restart the daemon (or let the service restart it). At start it adopts the file as the next generation and logs a warning saying which stored generation it replaced and why.
  - **Both are invalid:** `serve` prints both errors, the stored generation's and the file's. Fix the file using the names the errors give (for example `github.correction, github.problem`), check it with `config check`, and restart.

  Never edit the state directory's database to get past either case.

### Integrations beyond GitHub

`{{bin}} adapters` lists them. `init slack`, `init linear` and `init jira` add a scope for each, as `init github` does. Four more are worth offering once you know what the owner wants:

- **`human`:** lets the agent ask the owner a private decision (a cost, a credential, whether to go ahead) with `human.ask`, answered from the TUI or the web view; nothing about it reaches the issue or thread. It is a `human` entry in the same scope as the agent (`{"name": "decisions", "type": "human", "secret_names": [], "config": {}}`), with `human.ask` in the scope's `authorization.operations` and the agent binding's `operations`.
- **`setup`:** setup from the browser. A `setup` scope puts a Setup page in the web view (`{{bin}} web`), where the owner starts a session, picks a model and talks to an agent that has no shell. Its agent runs on `claude-code` with the shell off, or on an executor that runs no process (`chat-completions`); any other binding is refused. `{{bin}} init setup [--scope ID]` adds the scope on `claude-code` (default ID `setup`; `--dry-run` prints it). When the owner's model is behind an OpenAI-compatible endpoint (OpenRouter, LiteLLM) instead, `{{bin}} init setup --base-url URL --models M1,M2` adds it on `chat-completions` (the first model is the default); its key is the stored secret `model-api-key`, which the owner adds on the Secrets page or with `{{bin}} secret set model-api-key` before the first session (`--api-key-secret NAME` names another, `--no-api-key` for an endpoint that takes none). It writes the config file, so once the daemon has run, follow it with `config validate` and `config apply` on that file to make it a new generation. A daemon started with no config file and no stored generation already runs this scope as generation 1. A session starts from the Setup page, or with `{{bin}} actions run setup start --scope setup --input "opus +shell"` (one of the binding's `models`, then `+name` for each of its grants to turn on: `shell`, `connectors`). Its agent looks around through probes (or a shell, if turned on) and proposes config changes that the owner approves and applies in the conversation. Offer it when the owner would rather set up from the browser.
- **`introspection`:** lets agents report what breaks for them (a missing tool, a stale instruction), with an optional daily triage that opens fix Work and a sweep that folds their corrections into the project's rule files. `{{bin}} adapters introspection` shows its parts.

  When the owner already runs it on another scope, ask whether the new scope should have it too, and say what it costs to leave out: without it the new project's agents have no way to report what breaks for them, even a push that fails. Adding it means an `introspection` entry in the scope (copy the other scope's, with a triage `cron` if they want a daily triage, or none), `introspection.report-issue`, `introspection.correction` and `introspection.problem` in the scope's `authorization.operations` and the agent binding's `operations`, and, with a triage, the `triage` and `fixes` routes (`handler` `introspection`, `config.work` `triage` and `fix`) with their bindings and operations as the other scope has them.
- **`sns`:** CloudWatch alarms as issues, for an owner who uses AWS or asks about alerts. When an alarm fires, an agent files an issue in a project the owner chooses, or comments on the open one, and says so on the issue when the alarm clears. It needs no AWS credentials. Offer it only when `{{bin}} adapters` lists `sns` (in a session, when `setup.read` lists `sns` among the types the `open-conduit.init` probe takes): an older release doesn't have it.

  It needs two things first: a scope with a GitHub repository to file in, and `settings.webhooks` with an address AWS can reach (Webhooks, under "Questions to settle"). The owner gives AWS that address by hand, so it must stay the same when the daemon restarts: a `public_url`, or a tunnel with a fixed domain or hostname. If you add `settings.webhooks` now, the owner has to restart the daemon after the apply, because the listener only starts with it.

  `{{bin}} init sns --file-in SCOPE [--scope ID] [--webhook-secret REF]` adds a new scope, `alarms` by default, with its agent on `claude-code`. The scope's URL carries a token made from a secret, and anyone who has the URL can send alarms, so keep the URL out of the conversation:

  - **In a terminal,** have the owner run `init sns` themselves. It makes and stores the secret, and may print the URL.
  - **In a session,** the probe stores nothing, and without `--webhook-secret` it still succeeds, with a reference to a secret that doesn't exist. So ask for the secret first, with `setup.ask_secret`, name `alarms-sns`, and a `why` that says any long random value will do. Then run `open-conduit.init` with `type` `sns` and `flags` `--file-in SCOPE --webhook-secret stored:alarms-sns`, and propose the scope it returns with `secret_refs: {"sns": "stored:alarms-sns"}`, since the probe redacts references. If this machine has no Claude login, the scope's agent needs a credential too, as "A model credential for the work scope" says.

  After the apply, the owner runs doctor with secrets checked and copies the URL under `sns-urls`: `{{bin}} doctor --check-secrets`, or **Check with secrets** on the web view's Doctor page, among the checks that passed. Once this scope exists, leave that command to them, and don't ask them to paste the URL. They add it to their SNS topic as an HTTPS subscription, with raw message delivery off. The agent hears an alarm clear only if the topic is among the alarm's `OK` actions too. The subscription confirms itself, and doctor's `sns` check then names the topic. The owner's steps are at https://open-conduit.github.io/open-conduit/workflows/incidents/#cloudwatch-alarms.

An agent in a workspace-free scope (a Slack scope, say) often needs instructions and reference files but no repository. Offer a plain folder for them: the claude-code binding's `"dir": "/abs/folder"` runs every turn in that folder as it is, with no git and nothing copied, so its `CLAUDE.md` is the agent's instructions and an edit counts from the next turn. `init slack` asks for it (or takes `--dir`). Ask whether they have such a folder before reaching for a checkout. A binding with `dir` takes no `resource`.

A Slack scope can have a git workspace instead, when its agent should work on code: give its agent binding a `resource` like the GitHub one below, and each thread's agent gets its own worktree of that checkout.

Look for the owner's checkouts. Try the current directory and the usual places (`~/Code`, `~/src`, `~/dev`, `~/projects`), one or two levels deep. Use `git -C <dir> remote get-url origin` to see which repository each one is. Check which tools are installed (`claude`, `gh`) with `command -v`.

## Questions to settle

1. **Coding agent.** The `claude-code` executor, the agent running you. The defaults are a good start: model `opus`, and permission mode `bypassPermissions`, because turns run unattended. Say what that permission mode means and let them choose. Note too that by default sessions use the machine's Claude login rather than an API key.
2. **Repositories.** Which GitHub repositories Open Conduit watches. Each is one `github` extension entry in a scope, with a stable `namespace` (for example `github/github.com/owner/repo`).
3. **Which issues.** Before you write a GitHub scope, tell the owner what its first start would pick up and have them choose: **every open issue**, or **only issues carrying a label** they name (suggest `agent`; it doesn't have to exist yet). On a repository with a backlog, recommend the label: without one, agents start on the whole backlog at once, as many at a time as `settings.concurrency` allows.
   - **Say who can start an agent.** Issues opened by the repository's owner, its organisation's members and its collaborators (anyone who can push) are picked up, and so are those the owner's own agents file. Anyone else's issue is left alone, without a word on the issue, unless the owner widens the entry's `admit.authors`. An owner who tests with an issue from a second account that can't push sees nothing happen, so tell them this whichever they choose.
   - **Give two numbers when you can look:** how many issues are open, and how many of those would start an agent. Say both.
     - **In a terminal,** `gh issue list` can't show who may start an agent, so count with the API: `gh api --paginate 'repos/OWNER/NAME/issues?state=open&per_page=100' --jq '.[] | select(.pull_request == null) | [.number, .author_association, .user.login, ([.labels[].name] | join(",")), .title] | @tsv'`. Each line is an open issue: its number, its author's association, the author, its labels and its title. The number of lines is how many are open. For how many would start an agent, leave out any labelled `backlog`, `human`, `milestone`, `scheduled` or `agent-in-progress`. Of the rest, count those whose association is `OWNER`, `MEMBER` or `COLLABORATOR`: "You have 23 open issues, and at least 19 of them would each start an agent." It is "at least" because two more kinds of author are picked up whatever their association says: anyone who can push (GitHub shows a member whose membership is private as `CONTRIBUTOR` or `NONE`), and the connection's own bot App. For an exact number, check each other person once with `gh api repos/OWNER/NAME/collaborators/LOGIN/permission --jq .permission`, where `admin` or `write` means their issues are picked up, and count the issues that bot opened.
     - **In a session,** run the GitHub `issues` probe if `setup.read` lists it under `probes`. It takes `repo` (`owner/name`), and optionally `require` (a label, to count only issues carrying it) and `connection` (as `github.repos` takes it). `open` in its answer is how many issues are open, `picked_up` how many would start an agent, and `left_for_labels` and `left_for_author` how many are left alone and why. Say `open` and `picked_up` both. With `truncated` it stopped counting early, so say "at least". An older daemon doesn't have the probe: say "every open issue", without a number.
   - **Write what they chose.** For a label, pass `--require LABEL` to `init github` (in `flags` for the `open-conduit.init` probe), or put `"labels": {"require": ["LABEL"]}` in the entry's `config` when you write the scope by hand. For every open issue, leave both out.
4. **Scopes.** A scope is one project: its repository, its checkout, its agent binding and its routes. Usually one scope per repository. A shared tracker repository whose issues several code repositories' PRs close is a `tracker` on each code repository's entry.
5. **Checkouts.** The local clone each scope's worktrees come from, the remote (default `origin`) and, only if it isn't the repository's default, the base branch PRs target. A checkout is optional: a scope without a `resource` is workspace-free, and its turns run in a private directory, or in the binding's `dir` when it has one (fine for work that changes no repository; code changes need a checkout).
6. **Holds.** Whether issues labelled `scheduled` (opened by an agent with a wait, or by people with a `<!-- runAt: … -->` marker) should be held and then started. That needs the `github-hold` route and binding below.
7. **Webhooks.** Without them the daemon reads each GitHub entry every minute, so news takes up to about a minute. Webhooks bring it in seconds. Reconcile always runs as well, so nothing is missed either way: once a webhook listener is set up, it runs every 15 minutes by default. `settings.reconcile_seconds` sets another interval, with or without webhooks. To add them, the entry names a scope secret in `webhook_secret` (select it in the entry's `secret_names`, with a reference in the scope's `secret_refs`; several scopes may point at the same reference, so one secret can serve them all), and the config stores the listener in `settings.webhooks` (`{{bin}} config set /settings/webhooks '{"addr": "127.0.0.1:8787", "tunnel": "ngrok"}'`), so a plain `{{bin}} serve` starts it. The port is only an example: any free local port works, so pick another if something already listens on 8787. That listener serves only the webhook routes of the registered extensions (this entry's `POST /github/<scope>/<entry>`, and the Slack, Linear, Jira, Bitbucket, schedule and installed-package routes of any others) and never the management API; anything else is 404. Something must forward a public URL to it: `"tunnel": "ngrok"` (with `tunnel_domain` for a stable URL), `"tunnel": "cloudflared"` (quick, or `tunnel_name` with `tunnel_hostname`), or `"public_url"` for a reverse proxy they already run. The serve flags of the same names (`--webhook-addr`, `--tunnel`, …) override the stored values for one run. With `"manage_webhook": true` the daemon creates and re-points the repository's webhook itself, which needs admin access to the repository's hooks; otherwise they add the webhook (JSON, the secret, the issues, comments, pull request, review, check and status events) by hand.
8. **Limits.** How many agent turns may run at once (`settings.concurrency`, default 4), and optionally fewer for one scope (its `limits.concurrency`). Suggest starting low, around 2, so they can watch it work. Don't set `admission_limit`: it isn't enforced yet, and `config check` warns about it.

## Write the config

Connections first, then one scope per project. A scope's `authorization` is its ceiling: the connections and toolbelt operations its bindings may use. A binding lists exactly the operations its executions get; the agent binding needs the builtins plus the GitHub tools.

```json
{
  "version": 1,
  "settings": {"concurrency": 2},
  "connections": [
    {"id": "github", "type": "github", "config": {}, "secret_refs": {"token": "cmd:gh auth token"}}
  ],
  "scopes": [
    {
      "id": "web", "name": "Web",
      "authorization": {"connections": ["github"], "read_scopes": [], "operations": [
        "read_context", "emit", "wait", "declare_outcome",
        "github.context", "github.issue.view", "github.issue.comment", "github.issue.list", "github.issue.create",
        "github.pr.list", "github.pr.view", "github.pr.create", "github.pr.comment", "github.pr.reply", "github.pr.review", "github.checks",
        "github.attachment.upload", "github.attachment.get", "github.wait", "github.git.credential",
        "github.hold.status", "github.hold"]},
      "bindings": [
        {"name": "agent", "executor": "claude-code", "connection": "github",
         "requires": {"toolbelt": "mcp", "inject": true, "resume": true, "workspace": true},
         "operations": ["read_context", "wait", "declare_outcome",
           "github.context", "github.issue.view", "github.issue.comment", "github.issue.list", "github.issue.create",
           "github.pr.list", "github.pr.view", "github.pr.create", "github.pr.comment", "github.pr.reply", "github.pr.review", "github.checks",
           "github.attachment.upload", "github.attachment.get", "github.wait", "github.git.credential"],
         "secret_names": [],
         "config": {"branch": "agent/issue-{number}"},
         "resource": {"provider": "git", "config": {"checkout": "/Users/me/Code/web", "mode": "work", "copy": [".env"], "setup": "npm ci", "setup_when": ["package-lock.json"]}}},
        {"name": "hold", "executor": "github-hold", "connection": "github", "requires": {"toolbelt": "sdk"},
         "operations": ["emit", "github.hold.status", "github.hold"], "secret_names": [], "config": {}}
      ],
      "routes": [
        {"name": "held", "handler": "github-hold", "binding": "hold", "active_policy": "queue", "config": {}},
        {"name": "issues", "handler": "github", "binding": "agent", "active_policy": "inject", "config": {}}
      ],
      "extensions": [
        {"name": "web", "type": "github", "connection": "github", "secret_names": [],
         "config": {"namespace": "github/github.com/acme/web", "scope": "web", "repo": "acme/web"}}
      ],
      "secret_refs": {}
    }
  ]
}
```

A binding with a git `resource` needs `github.git.credential` among its operations, and the scope's `authorization.operations` must allow it. The agent never calls it: git does, through the `{{bin}} git-credential` helper the workspace sets up. On a connection with `"git": "bot"` that helper is git's only credential, so without the operation every `git push` fails with `no git credential: 403 forbidden: execution authority rejected`. `init github` grants it to a binding with a workspace, and `doctor` warns (`git_credential_not_granted`) when a workspace binding lacks it. A `--no-workspace` scope pushes nothing and doesn't need it.

Other `github` entry fields:
- `labels`: `claimed` (default `agent-in-progress`), `scheduled` (`scheduled`), `help` (`agent-needs-help`), `review` (`ready-for-review`), `done` (`might-be-done`), `skip[]` (`backlog`, `human`, `milestone`) and `require[]` (none, so every open issue; see "Which issues" above).
- `admit.authors`: whose issues start an agent, as GitHub's author associations (default `["OWNER", "MEMBER", "COLLABORATOR"]`; `["*"]` is anyone, which on a public repository lets a stranger instruct an agent that runs with the owner's access).
- `base_branch`: the branch PRs target, when it isn't the repository's default.
- `branch_pattern`: how a PR's branch names its issue (default `^agent/issue-(\d+)$`, matching the binding's `branch`).
- `no_checks_minutes`: how long a PR head with no checks waits before the agent hears none ran (default 10).
- `projection.dry_run`: watch without labelling or commenting.
- `tracker`: `{repo, namespace}` of a shared tracker repository.

Other `git` resource fields: `remote`, `base_branch`, `copy` (files copied into each worktree), `setup` with `setup_when` (a command rerun when those files change), `dotenv` (opt into the checkout's `.env`), `sign` (keep the checkout's commit signing; off by default). Suggest `copy` and `setup` from what you see in the checkout (`.env` files, lockfiles).

A wait on another project (`pr:api/88:merged`) needs the waiting scope to list that scope in its `authorization.read_scopes`. Ask before adding one.

## Changing a config the daemon has run

Before applying a config that removes a scope, an extension entry or a binding, or renames an entry, check what it would leave behind and tell the owner the consequence before going on:

- **A removed scope must have no unfinished Work.** `{{bin}} work list --scope-id <id>` lists it; anything not `completed`, `failed` or `cancelled` (a `waiting` thread, say) blocks the change, and the daemon refuses it with `scope in use`. Offer to keep the scope (it may be reused with new settings under the same id), to let that Work finish, or to cancel it (`x` in the TUI, or `{{bin}} work cancel`) if the owner agrees.
- **A renamed entry is a new source.** An entry's name and `namespace` identify the issues or threads it brought in, so renaming one leaves its open Work tied to the old name. Keep names and namespaces as they are and change only the settings, unless the owner wants a clean break and has no unfinished Work there.

## Permissions

The connection's identity needs, on each repository: read access to issues, pull requests, commit statuses and contents (and check runs, where the identity can hold Checks) (reconcile and the agent's reads); write access to issues and pull requests (labels, comments, opening PRs) and to contents for the agent's pushes and attachment uploads; and administration of webhooks only for `manage_webhook`. A fine-grained token with Issues, Pull requests and Contents read/write plus Commit statuses, Metadata and Actions read covers it (add Webhooks read/write for `manage_webhook`), but a fine-grained token cannot be granted Checks: CI is then read from Actions workflow runs, falling back to commit statuses, so a PR is never falsely reported as having no checks, and the base branch's required-checks verification is skipped (`doctor` and the `github.checks` tool say so). For real check-run states use a GitHub App with the same grants plus Checks read. A classic token needs `repo` (and `admin:repo_hook` for `manage_webhook`). `{{bin}} doctor --check-secrets` resolves the credential privately and reports what it can do on each repository.

## Behaviour worth telling the owner

- **What gets claimed.** An open issue is claimed when it lacks the claimed label (`agent-in-progress`) and every skip label (`backlog`, `human`, `milestone`), and carries a required label when any are configured. An issue labelled `scheduled` isn't started either until its hold ends. When an issue's work completes and the issue is closed, the claimed label comes off; reopening the issue claims it again.
- **Who can start an agent.** The repository's owner, its organisation's members and its collaborators (anyone who can push), by opening an issue, and the owner's own agents, by filing one. Anyone else's issue is left alone, without a word on the issue, unless the owner widens the entry's `admit.authors`.
- **Held issues.** With the `held` route, a `scheduled` issue is claimed but not worked until its time comes or what it waits for happens; it keeps the `scheduled` label until then.
- **What the agents do.** They label and comment on issues and open PRs as the identity whose credentials the connection uses, unless the connection has a bot App.
- **Workspaces.** Each issue gets its own worktree on its own branch, kept across turns and removed when the issue's work completes; the branch always stays.

## Finish

Setup ends with one piece of Work: an agent working on an issue the owner picked. Stay with them until it runs, or until they say they'd rather not start one now.

Don't start the daemon or install the service yourself: offer the commands and let them run them.

1. **Check the config.** Before the daemon has ever run: save the draft as the config and run `{{bin}} config check` and `{{bin}} doctor`. Once it has run: `{{bin}} config validate <draft>`, then `{{bin}} config apply <draft> --generation <n>`. On a daemon that is running, the apply itself starts agents on every issue the scopes pick up, so if they chose every open issue, say so before you apply.
2. **Summarise** in a few lines:
   - the connection;
   - the scopes, their repositories and checkouts;
   - which issues each scope picks up, and whose;
   - the routes (holds or not);
   - webhooks or reconcile only;
   - the limits.
3. **Have them start the daemon,** if it isn't running. If they chose every open issue, say before they start it that agents start on all of them, as many at once as `settings.concurrency` allows. Then give them the ways to run it:
   - `{{bin}} serve --dry-run` in a terminal first if they'd like to watch without anything changing on GitHub: no labels, comments or hooks are written and agent turns are cheap stubs (`projection.dry_run` does the GitHub half for one entry).
   - `{{bin}} serve` runs the daemon in a terminal, for as long as that stays open (it uses `settings.webhooks` for webhooks when stored).
   - `{{bin}} service install` runs it in the background, so they don't need a terminal open. It takes any flags they'd give `serve`, and reads `settings.webhooks` from the config like `serve` does. It installs a per-user service (launchd on macOS, systemd on Linux) that starts at login, restarts if the daemon fails, and logs to `service.log` in the state directory's `logs/`. `{{bin}} service status` (which prints the log path), `stop`, `start` and `uninstall` manage it, and `{{bin}} doctor` reports it. They rerun `service install` after changing flags or installing a tool the daemon needs.
4. **Check the running daemon** with `{{bin}} doctor --check-secrets`. It checks storage, the config, bindings, connections and secrets, then GitHub: each entry's reconcile and projection, its credential and access (`github_auth`), whether the scope can claim and hold (`github_capability`), the webhook listener, Claude Code's `--version`, and resources. Fix anything it flags.
5. **Offer to start on one issue.** Once doctor passes, ask which issue they'd like done first, and suggest a small one. A claim skips the checks on labels and on who opened the issue, so tell them to read an issue from outside the project before they claim it. Then give them the one thing that starts it now, for issue 12 say:
   - **From a terminal:** `{{bin}} claim SCOPE#12`. It prints a record of the claim, about 30 lines of JSON, which ends with `"message": "claimed OWNER/NAME#12"`. Tell them to look for that message at the end.
   - **From the web view** (`{{bin}} web`): on the **Configuration** page, the scope's section has "Claim an issue in OWNER/NAME by hand", which takes the issue's number.
   - **When no issue suits,** or the scope has no issues: **Start Work**, on the web view's Work page, gives the agent a task they type. It doesn't start on a GitHub issue.

   If they chose every open issue, agents may already be working. A claim refuses an issue that already has Work, so have them pick one of those to watch instead.
6. **Say what they will see, and where.** The agent starts within seconds, and the issue gets the `agent-in-progress` label. `{{bin}} tui` or the web view's Work page shows it working. It ends with a pull request from `agent/issue-12`, when the issue needs a change to the code, and a comment on the issue. Ask them to tell you when it's running. If it isn't, find out why: `{{bin}} runs list` shows whether a run started or failed, `{{bin}} route '#12' --scope SCOPE` how the issue was routed, and `{{bin}} doctor --check-secrets` what is broken.
7. **Say how more gets picked up.** With a required label, they add it to an issue (creating the label on GitHub the first time), or drop `labels.require` from the entry and apply the config to have every open issue picked up. Without one, each new issue from someone who can start an agent is picked up by itself. In the TUI, `c` claims an issue by hand (`scope#12`, whatever its labels), `R` runs or retries, `H` holds or releases, `a` attaches to the agent's session (new events queue until they exit), `x`/`X` cancel, and `l`/`t` show logs and transcripts. The same controls exist as commands: `{{bin}} claim`, `work retry|hold|release|attach|cancel|rebind` and `scopes reconcile`.

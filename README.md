# Helios

**English** · [Русский](README.ru.md) &nbsp; | &nbsp; [MCP clients](docs/mcp.md) · [Language servers](docs/lsp.en.md) · [Voyage AI](docs/voyage.md)

Helios helps you find code in a Git repository and trace how it runs. Ask
from the terminal or give a coding agent the same two tools over MCP.
Both work against a specific commit, branch or working tree.

**[Install on macOS or Linux](#install)** — choose language servers and MCP clients.
Or [let your agent install it](#install-with-your-agent).

| Start with a question | CLI | MCP | What you need |
| --- | --- | --- | --- |
| Where do we retry failed deliveries? | `helios vector` | `vector_search` | A prepared index |
| Which callers would a change to `Retry` affect? | `helios lsp` | `lsp_search` | Drey and a local language server |

## Why we built Helios

We wanted coding agents to spend less of their context reading unrelated
matches. `grep` is excellent when you know the words. Sometimes you have
only a symptom, or the same name belongs to several different functions.
Helios gives the agent a way to find a starting point by behavior and
follow a specific symbol without pasting whole files into the conversation.

Take a question about Helios itself:

> I set `candidate_limit` to 30. Why do I still get at most six results?
> Would increasing it change the number of results in the CLI or MCP?

`git grep` finds the [configuration field](internal/semantic/profile.go#L43).
The answer lives elsewhere: [candidate selection](internal/research/semantic.go#L57-L60)
can pass 30 items to the reranker, but [the request](internal/semantic/voyage.go#L113-L116)
asks for at most six. The [shared result builder](internal/research/semantic.go#L113-L125)
also caps output at six. Raising the setting can change **which** results
you see, not the six-hit ceiling.

If you don't know the setting's name, try `vector_search` with the symptom.
To find out who uses the result, try `lsp_search` on the same revision.
Neither tool calls the other. If one grep answers the question, stop there.

**[Try the agent prompts and tool calls](docs/agent-examples.md)** ·
[When plain grep wins](docs/agent-examples.md#exact-error)

## Install

With Git and Python 3.11+, install for your user without sudo or a checkout:

```sh
curl -fL https://github.com/YegorMy/helios/releases/latest/download/release.py -o release.py
python3 release.py
```

The installer downloads the macOS or Linux archive (arm64 or amd64), checks
SHA-256 against the release and installs prebuilt Helios and, for LSP, Drey.
Use `python3 release.py --version v0.2.6 --cli-only` for a specific version.
In a checkout, `./install.sh` also downloads the latest release. Both commands
take the same component options:

```sh
./install.sh                         # interactive
./install.sh --all --service         # four language servers + code-chunk, Drey at login
./install.sh --languages go,rust --mcp claude,codex --repo /absolute/path/to/trusted/project
./install.sh --vector                # CLI, MCP server and code-chunk only
./install.sh --watch                 # the same plus Helios Watch at login
./install.sh --cli-only              # CLI and MCP server only
```

Add `~/.local/bin` to PATH. Helios includes the go-lsp fork in go.mod.
Choose from `go,rust,python,typescript` (TypeScript includes JS).
Missing gopls, rust-analyzer, Pyright and TypeScript servers are installed
via Go, rustup (active toolchain) or npm. Node and npm are needed for
Python, TypeScript, `--vector` and `--watch`. Downloads may occur. Without
`--watch` there is no indexing and there are no Voyage calls; with it the
service starts indexing already connected folders at once. For
[vector setup](docs/voyage.md), pass `prepare` and `watch --serve`
`--code-chunk "$HOME/.local/libexec/helios-managed/code-chunk/index.mjs"`.
The installed service already has this path.

Only `--mcp` or an interactive choice registers clients. [Client scopes](docs/mcp.md):
`claude` uses the Claude Code CLI locally; `desktop` edits Claude Desktop
settings on macOS; `codex,cursor,vscode,opencode` write project files
with absolute paths. Keep them out of commits. Use manual setup for JSON
with comments. Default target: the Git root where you invoke the installer.

```sh
helios --version    # same version as the MCP server
helios doctor       # check binaries, config and services, list recorded registrations
helios update       # latest release, even after a version-specific install
helios uninstall    # remove managed files and registrations
```

### Install with your agent

Paste this into Claude Code, Cursor, Codex or another coding agent, in the
repository you want to search:

> Install Helios for this repository and learn to use it. Follow
> https://raw.githubusercontent.com/YegorMy/helios/main/docs/agent-install.md

[The checklist](docs/agent-install.md) has the agent pass options, because
the interactive installer cannot ask its questions without a terminal:

```sh
dir=$(mktemp -d)
curl -fL https://github.com/YegorMy/helios/releases/latest/download/release.py -o "$dir/release.py"
python3 "$dir/release.py" --languages typescript --vector --mcp cursor --repo "$(git rev-parse --show-toplevel)"
```

It also covers verification, connecting more repositories, files to keep
out of commits, and what the agent leaves to you: enabling Voyage AI,
storing a key and building an index.

### Install from source

Developers: run `./install.sh --source` in the checkout with Go 1.26.10+
and, for LSP, Rust/Cargo to build [Drey](docs/lsp.en.md). In this mode
`helios update` rebuilds that checkout without running git pull.

Keep the checkout for updates; switch to the desired revision first.

### Service and removal

For agents running concurrent commands, add `--service` to `--languages` or
`--all`. This starts [Drey as a login service](docs/lsp.en.md#managed-service)
via a macOS LaunchAgent or Linux `systemd --user`. Otherwise Drey starts
on demand.

`--watch` separately installs the [Helios Watch](docs/voyage.md#optional-keep-saved-edits-searchable)
service and code-chunk; `--all` does not include it. It updates the indexes of
folders connected with `helios watch --folder` and of other worktrees of the
same projects once work starts in them. It uses the `PATH` from install time.
With VoyageAI, read what it sends first.

Finish active requests before updating or removing. Updates keep
your drey.toml and service choice, restarting only managed services.
Uninstall unregisters the services. If Claude Code or the project is gone,
uninstall warns and continues; you may need to remove its MCP entry manually.
Uninstall keeps shared toolchains, project search settings, `watch.json`,
indexes and the key in the system keyring.
Existing unmanaged binaries or LSP settings are not replaced. If client
registration fails, uninstall before retrying.

### Manual binary only

From this checkout, with Git and Go 1.26.10 or newer (macOS/Linux shell):

```sh
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/helios" ./cmd/helios
export PATH="$HOME/.local/bin:$PATH"
helios --help
```

Build inside the module so Go uses the [pinned go-lsp fork](go.mod).
One binary includes the CLI and the stdio MCP server. Choose either setup
below, or both. Building the binary does not configure an editor or index code.

### Trace a call locally

If you didn't select Go in the installer, [set up Drey and gopls](docs/lsp.en.md).
Then run this from the **Helios
checkout**. No embedding model, hosted API or index is needed.

```sh
repo=$(git rev-parse --show-toplevel)
printf '%s\n' '{"requests":[{"op":"incoming","path":"internal/research/lsp.go","symbol":"LSP"}]}' |
  helios lsp --repo "$repo"
```

Look for the call from [cmd/helios/main.go](cmd/helios/main.go) in
`results[0].hits`. Check the server state and skipped files before drawing
conclusions. A server can miss calls. Only run analyzers on trusted projects:
they may run build tools and access dependencies outside the repository.

### Search by behavior

[Configure Voyage AI and prepare an index](docs/voyage.md) before asking a
question. **This sends selected source text and queries to Voyage AI and
can incur charges.** The [sample profile](examples/voyage.json) starts with
network permission off. An [offline word-based profile](docs/voyage.md#without-voyage-ai-offline-word-search)
is also available; it matches terms rather than understanding a paraphrase.

## Connect an agent

In the **repository you want to search**, set the paths and pick one client:

```sh
h="$HOME/.local/bin/helios"
repo=$(git rev-parse --show-toplevel)
```

**Claude Code** · private to this project

```sh
claude mcp add --scope local --transport stdio helios -- "$h" mcp --repo "$repo"
```

**Codex** · user-level registration with a fixed repository path.
Prefer the [project configuration](docs/mcp.md#codex) if you switch projects.

```sh
codex mcp add helios -- "$h" mcp --repo "$repo"
```

[Claude Desktop](docs/mcp.md#claude-desktop) · [Cursor](docs/mcp.md#cursor) · [VS Code](docs/mcp.md#vs-code) · [OpenCode](docs/mcp.md#opencode) · [Verify the connection](docs/mcp.md#verify)

The client starts `helios mcp --repo DIR` over stdio. No port to open.
By default both tools read `HEAD`. To include saved edits, pass
`"worktree":true` at the top level; for a commit use `"revision":"HEAD~1"`,
or for a branch `"ref":"refs/heads/main"`. Choose at most one.
Search does not build or refresh the index.

## Further reading

- [LSP queries and troubleshooting](docs/lsp.en.md#queries) · [Why LSP instead of a call graph?](docs/navigation.md)
- [File selection, updates and usage](docs/voyage.md) · [Detailed walkthrough in Russian](docs/quickstart.md)
- [Development rules in Russian](AGENTS.md) · Helios is in beta.

## License

Helios is released under the [MIT License](LICENSE).

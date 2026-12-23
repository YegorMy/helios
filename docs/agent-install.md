# Install Helios with your agent

[Home](../README.md) · [Русский](agent-install.ru.md) · [MCP setup](mcp.md)

This page is written for a coding agent. To hand the installation over,
paste this into Claude Code, Cursor, Codex or another agent, in the
repository you want to search:

> Install Helios for this repository and learn to use it. Follow
> https://raw.githubusercontent.com/YegorMy/helios/main/docs/agent-install.md

The rest is addressed to the agent. Helios installs for the current user
under `~/.local` on macOS or Linux, without sudo. Language servers may run
the project's build tools, so set Helios up only for a repository the user
trusts. Relative links on this page resolve against
`https://raw.githubusercontent.com/YegorMy/helios/main/docs/`.

## 1. Check for an existing installation

```sh
"$HOME/.local/bin/helios" --version
```

If this prints a version, do not run the installer: it refuses an existing
installation. Connect this repository [by hand](#4-connect-a-repository-by-hand)
and continue from step 5.

## 2. Choose the options

**Always pass options.** Without them the installer asks questions on stdin
and fails when there is no terminal.

- `--languages`: any of `go,rust,python,typescript`. TypeScript includes
  JavaScript. Helios is installed once per user, not per repository, so list
  every language the user wants to navigate. Ask if you are unsure.
- `--mcp`: the client you run in: `claude` (Claude Code), `cursor`, `codex`,
  `vscode`, `opencode` or `desktop` (Claude Desktop, macOS only). Several
  are fine: `cursor,claude`.
- `--repo`: the absolute Git root of the repository to search.
- `--vector`: add it when `node` and `npm` are available. It installs only
  the code splitter, so the user can turn vector search on later without
  reinstalling. It indexes nothing and sends nothing.
- Leave out `--all`, `--service` and `--watch` unless the user asks for
  them: they add servers for every language or login services.

Prerequisites: `git` and Python 3.11 or newer. If `python3 --version` is
older, use a newer interpreter that is already installed, for example
`python3.12`. `node` and `npm` are needed for `python`, `typescript` and
`--vector`; `go` for `go` when `gopls` is not on PATH; `rustup` for `rust`
when `rust-analyzer` is missing; the `claude` CLI on PATH for `--mcp claude`.
If something is missing, tell the user instead of installing toolchains on
your own.

## 3. Install

Replace the languages and the client with your choices:

```sh
dir=$(mktemp -d)
curl -fL https://github.com/YegorMy/helios/releases/latest/download/release.py -o "$dir/release.py"
python3 "$dir/release.py" --languages typescript --vector --mcp cursor --repo "$(git rev-parse --show-toplevel)"
```

The installer checks SHA-256 against the release. A successful run ends with
`Add ~/.local/bin to PATH. No indexing or Voyage requests were made.` Call
Helios as `"$HOME/.local/bin/helios"` and leave the shell profile to the user.

If the installer stops while registering a client, for example with
`helios already configured in FILE`, Helios itself is installed. Do not run
the installer again: fix that client's entry by hand (step 4) and run
`helios doctor`.

## 4. Connect a repository by hand

The installer registers one repository, once. For another repository, or
when Helios was already installed, add the entry yourself. Each server
process serves one Git root. For Claude Code, in that repository:

```sh
claude mcp add --scope local --transport stdio helios -- "$HOME/.local/bin/helios" mcp --repo "$(git rev-parse --show-toplevel)"
```

For Cursor, VS Code, Codex and OpenCode, merge the Helios entry into the
project file with absolute paths, as shown in [MCP setup](mcp.md).

## 5. Keep machine paths out of commits

`cursor`, `vscode`, `codex` and `opencode` write `.cursor/mcp.json`,
`.vscode/mcp.json`, `.codex/config.toml` or `opencode.json` into the
repository, with absolute paths from this machine. Do not commit them. To
hide an untracked file locally, add its path to `.git/info/exclude`. If the
file is already tracked, tell the user about the change.

## 6. Verify

Use a committed source file of this repository, relative to the Git root:

```sh
"$HOME/.local/bin/helios" doctor
printf '%s\n' '{"requests":[{"op":"symbols","path":"src/cart.ts"}]}' |
  "$HOME/.local/bin/helios" lsp --repo "$(git rev-parse --show-toplevel)"
```

Expect `"status":"ok"` and that file's declarations in `results[0].hits`.
Then take a function whose call you have already seen in the code and ask
for `incoming` with its `symbol`. If the answer is `ok` with 0 hits, see
[When an agent configures a project](mcp.md#when-an-agent-configures-a-project).

The MCP tools `lsp_search` and `vector_search` appear only after the client
reloads its servers. Ask the user to reconnect or restart the client; in
Cursor they also review and enable the server in the MCP settings. Until
then the CLI above takes the same JSON.

## 7. Leave vector search to the user

After this install `lsp_search` works: it is local and needs no key or
index. `vector_search` needs an index first. With Voyage AI, building and
querying that index sends selected source code and questions to Voyage AI
and can cost money. Do not set `allow_voyage`, store a key, run
`helios prepare` or connect a folder with `helios watch --folder` on your
own, and never ask for the key in the chat. Tell the user that vector search
is available and, if they want it, go through [Voyage AI setup](voyage.md)
or the [offline word profile](voyage.md#without-voyage-ai-offline-word-search)
together.

## 8. Learn to use it

- Read [A short instruction for your agent](mcp.md#a-short-instruction-for-your-agent)
  and keep it where your future sessions will see it: your memory or a
  personal instruction file. Ask before editing an instruction file that is
  committed for the whole team, such as `AGENTS.md`, `CLAUDE.md` or Cursor
  rules.
- [Worked examples](agent-examples.md) show when grep is enough, when to
  navigate and when to search by behavior. `helios --help` lists the request
  fields.
- Both tools read `HEAD` by default, not the files on disk. Pass
  `"worktree":true` at the top level for saved, uncommitted edits.

## 9. Report back

Tell the user which version, languages and clients you installed, which
files you created in the repository, that the client needs a reload and
`~/.local/bin` may be added to PATH, and that vector search stays off until
they decide.

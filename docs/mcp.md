# Connect Helios over MCP

[Home](../README.md) · [Русский](mcp.ru.md)

The same Helios binary serves both tools over **stdio**. The client starts
a process for one Git root. It does not follow your editor to a different
checkout. Use a different server name and path for each additional root.
There is no HTTP endpoint or background MCP service to install.

1. [Build the binary](../README.md#install-from-source).
2. Set up [local navigation](lsp.en.md), [vector search](voyage.md), or both.
   Registration alone does not install a language server or build an index.
3. In the target project, run the following in one shell:

```sh
h="$HOME/.local/bin/helios"
repo=$(git rev-parse --show-toplevel)
```

Check `"$h" --help` and `printf '%s\n' "$h" "$repo"`. In the templates below,
replace the two absolute paths with those lines. **Merge the Helios entry
into your existing settings**, not a second copy of the parent section.
Keep machine-specific paths and credentials out of version control.

## Claude Code

```sh
claude mcp add --scope local --transport stdio helios -- "$h" mcp --repo "$repo"
```

[Local scope](https://code.claude.com/docs/en/mcp) keeps this registration private to
you in this project. Check `/mcp` in Claude Code. To remove the registration
from this project, run `claude mcp remove --scope local helios`.

## Codex

For one [trusted project](https://developers.openai.com/codex/config-basic/), add this
[table](../examples/mcp/codex.toml) to `.codex/config.toml`:

```toml
[mcp_servers.helios]
command = "/absolute/path/to/helios"
args = ["mcp", "--repo", "/absolute/path/to/repo"]
# Voyage AI with the key in the environment:
# env_vars = ["VOYAGEAI_API_KEY"]
```

Alternatively, for a **user-wide** server, use the [Codex CLI](https://developers.openai.com/codex/mcp/):

```sh
codex mcp add helios -- "$h" mcp --repo "$repo"
```

Choose one scope. The CLI entry always points at that repo, even from
another project. Check `codex mcp list` or `/mcp`. Undo a CLI registration
with `codex mcp remove helios`. For a file entry, remove its table.

## Claude Desktop

Open the [local server settings](https://modelcontextprotocol.io/docs/develop/connect-local-servers) in Claude Desktop
(Settings → Developer → Edit Config). Merge
[the `mcpServers` entry](../examples/mcp/desktop-cursor.json) into
`claude_desktop_config.json`. Fully quit and reopen the app.
Use local configuration, not a remote connector URL.

## Cursor

Merge [this `mcpServers` entry](../examples/mcp/desktop-cursor.json) into
[`.cursor/mcp.json`](https://cursor.com/guides/coding-agent-mcp) in the project. Review the command
before enabling the server.

## VS Code

Merge [this `servers` entry](../examples/mcp/vscode.json) into
[`.vscode/mcp.json`](https://code.visualstudio.com/docs/agents/reference/mcp-configuration). The key here is `servers`,
not `mcpServers`. Start the server from the MCP server list.

## OpenCode

Merge [this local server](../examples/mcp/opencode.json) into the project's
[`opencode.json`](https://opencode.ai/docs/mcp-servers/). In this format `command` is an
array that includes the executable and its arguments.

## Verify

Reconnect the client. Its tool list should include **`lsp_search`** and
**`vector_search`**, possibly with a client prefix. These are the only two
tools: indexing and cache maintenance are CLI operations.

For example, with gopls configured and Helios itself as the target, ask the
client to call `lsp_search` with:

```json
{"requests":[{"op":"symbols","path":"internal/research/lsp.go"}]}
```

Look for `LSP` in `structuredContent.results[0].hits`. For another repository
use a source file relative to that Git root. No `repo` argument goes into
the tool call. Pass the same object on stdin to `helios lsp --repo "$repo"`
to isolate client setup from language server issues.

- **Not listed?** Check the absolute executable and repo paths, client logs
  and project trust. Running `helios mcp` by hand waits for MCP messages,
  not a CLI query. GUI apps may have a different `PATH` than your shell.
- **Wrong version?** Check `revision`. Add `"worktree":true` alongside
  `requests` or `question` for saved changes. Check [index coverage](voyage.md)
  separately. Restart the client process after editing Helios settings.
- **Using Voyage AI?** The server reads the key stored with
  [`helios key`](voyage.md#3-authorize-and-prepare) in the system keyring, so
  passing a variable is optional. `VOYAGEAI_API_KEY` in the server environment
  takes precedence; forward it by name where supported (see Codex above).
  Never paste the key into a prompt, a checked-in config or a CLI argument.
  Avoid repeating a paid query just to test both interfaces.

## A short instruction for your agent

[Worked examples: from a question to a source-backed answer](agent-examples.md)

> Use text search for exact strings. If you only know behavior and this project
> allows remote search, ask `vector_search` and read the matching code. If the
> answer has `semantic.not_searched`, read those files too: they were not
> searched. For relationships, use `lsp_search` at the same revision. Distinguish direct
> calls from callbacks and interface dispatch. To explain an actual setting,
> find where it is assigned, not just where it is validated. Cite the relevant
> source lines. Stop once you can answer.

## When an agent configures a project

> `helios config-path --repo <Git root>` prints the settings path. All
> worktrees of a repository share this file. Change only the fields you need
> and keep the rest. Without the file, Helios uses the whole repository.
>
> `source_root` narrows only vector search; LSP sees the whole repository.
> Don't change `source_root` to expose `tsconfig.json`, `go.mod` or tests.
> `exclude` applies to both searches: keep project configs and any tests whose
> calls you need. If a vector index already exists, ask the owner before
> changing `source_root` or `exclude`: that index will stop updating, and
> a new one may cost money.
>
> TypeScript picks the `tsconfig.json` or `jsconfig.json` nearest to the file.
> If Rust can't find a nested `Cargo.toml`, add it to `linkedProjects`.
> If Python can't resolve imports from a nested directory, add that directory
> to `extraPaths`. Paths are relative to the Git root.
>
> Then restart the Helios MCP server and ask for `references` to a function
> whose call you have already seen in the code. If the answer is `ok` with 0,
> check the project settings and the language server's limitations.

Rust and Python example; see [LSP setup](lsp.en.md#optional-project-settings) for other fields:

```json
{
  "lsp": {
    "servers": {
      "rust-analyzer": {
        "initialization_options": {"linkedProjects": ["tools/app/Cargo.toml"]}
      },
      "pyright": {
        "configuration": {
          "python.analysis": {"extraPaths": ["services/shared"]}
        }
      }
    }
  }
}
```

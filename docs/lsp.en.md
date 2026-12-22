# Local code navigation

For a fresh install, run `./install.sh --languages go` from the Helios
checkout ([prerequisites and options](../README.md#install-from-source)).
Skip the manual build and configuration below in that case. The installer
puts Drey and drey.toml in `~/.local/libexec/helios-managed`.

## Managed service

For concurrent agents, use `./install.sh --languages go --service` (choose
your languages). This starts Drey immediately and at user login.
Only the proxy stays resident; language servers start on demand and are
evicted when idle. Separate CLI and MCP processes share `~/.hl-svc`.
Run `helios doctor` to check the service and its socket. To reload a changed
drey.toml after active requests finish, use the command for your OS:

```sh
# macOS (GUI login)
launchctl kickstart -k "gui/$(id -u)/com.github.YegorMy.helios.drey"
# Linux
systemctl --user restart helios-drey.service
```

Without `--service`, Drey starts on demand in `~/.hl-run`. If your agent runner
terminates child processes on command exit, this mode can interrupt another
command sharing the same daemon. CLI-only and vector-only installs register
no service.

## Project context

Helios preserves Git-relative paths. When `source_root` is a subdirectory,
the local LSP snapshot also includes these files from its parent directories
up to the Git root, depending on the server:

- TypeScript: `tsconfig.json`, `jsconfig.json`, `package.json`;
- Go: `go.mod`, `go.sum`, `go.work`, `go.work.sum`;
- Rust: `Cargo.toml`, `Cargo.lock`;
- Python: `pyrightconfig.json`, `pyproject.toml`.

The same exclusions, size and content limits apply. Vector indexing stays
within the selected subtree. Helios does not pull in sibling packages or
arbitrary `extends` targets. Select a common parent if you need them.

## Manual setup

[Home](../README.md) · [Русский](lsp.md) · [Connect an MCP client](mcp.md)

Helios passes a snapshot of selected Git files to a local language server
through go-lsp and Drey. You need no vector index or API key. Use trusted
projects only: the analyzer may start build tools and read dependencies
outside that snapshot.

For the [first query](../README.md#trace-a-call-locally), you only need
the Go server. If [gopls](https://go.dev/gopls/) isn't installed, run this
after building Helios. Go may download dependencies.

```sh
GOBIN="$HOME/.local/bin" go install golang.org/x/tools/gopls@latest
```

## Build Drey

The [go-lsp fork](../go.mod) handles numeric `textDocumentSync`
([go-lsp #32](https://github.com/owenrumney/go-lsp/pull/32)).
The Drey revision below lets the client exit when the connection closes
while stdin remains open ([Drey #6](https://github.com/mario/drey/pull/6)).
Use this revision rather than an unpatched 0.1.10.

Choose a new output directory outside your repository. You need Git,
Rust and Cargo. This fetches the source and may download dependencies.

```sh
out=/absolute/path/to/helios-tools
rev=cc8cc998a27f00b5af1fadd09ffde8077a6f95c6
git init -q "$out/drey-src"
git -C "$out/drey-src" fetch --depth=1 https://github.com/YegorMy/drey.git "$rev"
git -C "$out/drey-src" checkout -q --detach "$rev"
cargo build --manifest-path "$out/drey-src/Cargo.toml" --release --locked --target-dir "$out/build"
```

Use `$out/build/release/drey` directly. Do **not** run `drey install`:
there is no need to replace commands used by your editor.

## Configure this machine

From the target checkout:

```sh
repo=$(git rev-parse --show-toplevel)
helios config-path --repo "$repo"
```

If it prints `…/helios/projects/<id>.json`, create **`…/helios/lsp.json`**
one directory above `projects/`, creating missing parent directories.
This is machine configuration, not the project file. Substitute absolute
paths in both files below; `~` and shell variables are not expanded.

```json
{
  "drey": "/opt/helios-tools/build/release/drey",
  "config": "/home/me/.config/helios/drey.toml",
  "runtime_dir": "/home/me/.hl-run"
}
```

Use a short, dedicated `runtime_dir` so the Unix socket path fits. Do not
share a daemon with your editor. Create the TOML file at the `config` path.
Keep `[daemon]` and only the server sections you need. Point `command` at
each real executable (not a Drey wrapper). Include the Go or Node.js
binary directory in the relevant `PATH`.
Use the `typescript` package 6.x or earlier: 7.x has no `tsserver.js`, so
`typescript-language-server` cannot start with it. Empty `root_markers` keep
the server at the root of the prepared copy.

```toml
[daemon]
idle_timeout_secs = 150
max_backends = 4

[server.gopls]
command = "/opt/bin/gopls"
root_markers = []
[server.gopls.env]
PATH = "/opt/go/bin:/usr/bin:/bin"
GOPROXY = "off"
GONOPROXY = "none"
GOTOOLCHAIN = "local"

[server.rust-analyzer]
command = "/opt/bin/rust-analyzer"
root_markers = []
[server.rust-analyzer.env]
PATH = "/opt/rust/bin:/usr/bin:/bin"
CARGO_NET_OFFLINE = "true"

[server.pyright]
command = "/opt/bin/pyright-langserver"
args = ["--stdio"]
root_markers = []
[server.pyright.env]
PATH = "/opt/bin:/usr/bin:/bin"

[server.typescript]
command = "/opt/bin/typescript-language-server"
args = ["--stdio"]
root_markers = []
[server.typescript.env]
PATH = "/opt/bin:/usr/bin:/bin"
npm_config_offline = "true"
```

The first LSP request starts a dedicated Drey process. It reads the
environment and TOML on startup. After changes, wait for pending queries,
then stop only this process. The next query restarts it. With the sample
paths above:

```sh
DREY_RUNTIME_DIR=/home/me/.hl-run /opt/helios-tools/build/release/drey status --json
DREY_RUNTIME_DIR=/home/me/.hl-run /opt/helios-tools/build/release/drey stop
```

## Queries

Run the [README example](../README.md#trace-a-call-locally) from the
Helios checkout. The CLI accepts one JSON object on stdin followed by EOF.
MCP `lsp_search` takes the same object. Example for saved edits:

```json
{
  "worktree": true,
  "requests": [
    {"op": "symbols", "path": "internal/research/lsp.go"},
    {"op": "incoming", "path": "internal/research/lsp.go", "symbol": "LSP"}
  ]
}
```

| Operation | Where to point it |
| --- | --- |
| `symbols` | The file containing declarations |
| `definition` | A use site: `path`, `line` and `column` |
| `references` | Declaration; returns uses without the declaration itself |
| `incoming` / `outgoing` | Declaration; returns callers / callees |

Use one server and version per batch. Paths are relative to the Git root.
For declarations use an exact name from `symbols`, or a position when
names collide. Lines and columns start at 1; columns count UTF-16 code
units. For more results, use `next` as the request's `offset` with the
same `limit` and snapshot.

Check `revision`, `snapshot`, `state` and each result's `status`.
For `worktree:true` the SHA identifies the base commit, not all edits.
An empty list doesn't prove a function is unused. If call hierarchy is
unsupported, try `references` and inspect the code. Missing manifests,
excluded files or unavailable dependencies may prevent resolution.

## Optional project settings

For TypeScript and JavaScript, Helios defaults to
`tsserver.useSyntaxServer: "never"` in `initialization_options`. While the
project loads, a separate syntax server can miss callers in unopened files
or return an import instead of the definition. The first request to the
semantic server may take longer. To restore automatic routing, set
`"tsserver": {"useSyntaxServer": "auto"}` inside
`lsp.servers.typescript.initialization_options`.

Helios accepts `.js`, `.jsx`, `.cjs`, `.mjs`, `.ts`, `.tsx`, `.cts` and `.mts`. For functions declared in JavaScript, `incoming` and `references` work even without `tsconfig.json` or `jsconfig.json`: Helios searches the snapshot text for the name and checks every occurrence with `definition`. This also finds calls made through `module.exports` and `require`, which TypeScript does not link on its own.

Helios will not show these calls in CommonJS: the function is passed as a parameter or in a dependencies object (`deps.load()`), is renamed on import (`const { load: read } = require('./lib.cjs')` — `references` will show the import line, but not the `read()` calls), the module exports the function itself and it gets a different name on import, or the `require` path is computed or stored in a variable (`require(LIB)`, `require(path.join(__dirname, 'lib.cjs'))` — `references` will not show these places either). So zero calls do not prove that a function is unused: check the name with a text search. Without a config, calls in ES modules will also not be found from files where the original name does not appear at all, for example if an intermediate re-export renamed the function.

For basic Go navigation you can omit the project file. To customize
servers, merge an `lsp` section into the JSON at `config-path`. This example
disables Rust build scripts and procedural macros, turns off automatic
type acquisition in TypeScript and selects a Python interpreter.

```json
{
  "lsp": {
    "timeout_ms": 60000,
    "servers": {
      "rust-analyzer": {
        "initialization_options": {
          "cargo": {"buildScripts": {"enable": false}},
          "procMacro": {"enable": false},
          "checkOnSave": false
        }
      },
      "pyright": {
        "configuration": {
          "python": {"pythonPath": "/opt/bin/python3"},
          "python.analysis": {"extraPaths": ["special"]}
        }
      },
      "typescript": {
        "initialization_options": {"disableAutomaticTypingAcquisition": true}
      }
    }
  }
}
```

`initialization_options` goes to the server at startup. `configuration`
answers `workspace/configuration` by full section name (e.g.
`python.analysis`); missing entries yield `null`. Prepare dependencies
locally if needed. The default timeout is 60 seconds per batch. A cold
server may need longer, particularly while Rust loads the workspace.
Adjust `lsp.timeout_ms` and the MCP client's tool timeout if necessary.

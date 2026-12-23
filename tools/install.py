"""User-local Helios installation. All paths are independent of the caller's cwd."""
import argparse
import tarfile
import json
import os
from pathlib import Path
import shutil
import subprocess as sp
import sys
import tempfile

if sys.version_info < (3, 11):
    sys.exit("Helios installer requires Python 3.11+")
import tomllib
import drey_service
import release

HOME = Path.home()
ROOT = HOME / ".local/libexec/helios-managed"
BIN = HOME / ".local/bin/helios"
STATE = ROOT / "install.json"
CONFIG = (HOME / "Library/Application Support" if sys.platform == "darwin"
          else Path(os.getenv("XDG_CONFIG_HOME") or HOME / ".config")) / "helios/lsp.json"
DREY = "cc8cc998a27f00b5af1fadd09ffde8077a6f95c6"
SERVERS = {"go": "gopls", "rust": "rust-analyzer", "python": "pyright-langserver",
           "typescript": "typescript-language-server"}
CLIENTS = ("claude", "codex", "desktop", "cursor", "vscode", "opencode")


def run(*args, **kw):
    sp.run(args, check=True, **kw)


def read(path):
    return json.loads(path.read_text()) if path.exists() else {}


def write(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n")


def options():
    p = argparse.ArgumentParser(prog="install.sh", description="Install Helios in ~/.local (macOS/Linux)")
    mode = p.add_mutually_exclusive_group()
    mode.add_argument("--source", action="store_true", help="build this checkout instead of downloading")
    mode.add_argument("--version", help="GitHub release tag (default: latest)")
    p.add_argument("--all", action="store_true", help="all languages and code-chunk; MCP is opt-in")
    p.add_argument("--languages", default="", help="comma separated: " + ",".join(SERVERS))
    p.add_argument("--vector", action="store_true", help="install code-chunk (no indexing)")
    p.add_argument("--service", action="store_true",
                   help="start Drey at login via launchd or systemd --user")
    p.add_argument("--watch", action="store_true",
                   help="start Helios Watch at login and install code-chunk")
    p.add_argument("--mcp", default="", help="comma separated: " + ",".join(CLIENTS))
    p.add_argument("--repo", help="trusted Git project for MCP (default: invocation directory)")
    p.add_argument("--cli-only", action="store_true", help="no interactive questions")
    a = p.parse_args()
    if not (a.all or a.languages or a.vector or a.mcp or a.cli_only or a.service or a.repo or a.watch):
        if not sys.stdin.isatty():
            p.error("no terminal to ask questions on. Run the same command again with options, "
                    "for example: --languages typescript --mcp claude --repo /path/to/project "
                    "(or --cli-only for the CLI and MCP server alone). "
                    f"Languages: {','.join(SERVERS)}. Clients: {','.join(CLIENTS)}. "
                    "Guide for agents: https://github.com/YegorMy/helios/blob/main/docs/agent-install.md")
        print("Helios CLI + stdio MCP. Leave selections blank to skip.")
        a.languages = input("Languages (go,rust,python,typescript): ").strip()
        if a.languages:
            a.service = input("Run Drey as a login service for this user? [y/N] ").lower() == "y"
        a.vector = input("Install code-chunk for vector search? [y/N] ").lower() == "y"
        a.watch = input("Run Helios Watch as a login service (installs code-chunk)? [y/N] ").lower() == "y"
        a.mcp = input("Clients (claude,codex,desktop,cursor,vscode,opencode): ").strip()
        if a.mcp:
            a.repo = input("Trusted repo path [current directory]: ").strip() or None

    def select(raw, allowed):
        names = list(dict.fromkeys(s.strip() for s in raw.split(",") if s.strip()))
        for name in names:
            if name not in allowed:
                p.error("unknown selection: " + name)
        return names

    clients = select(a.mcp, CLIENTS)
    langs = select(a.languages, SERVERS)
    if a.cli_only and (clients or langs or a.vector or a.all or a.watch):
        p.error("--cli-only cannot be combined with components")
    if a.all:
        langs = list(SERVERS)
    if a.service and not langs:
        p.error("--service requires --languages or --all")
    repo = None
    if clients:
        repo = sp.check_output(["git", "rev-parse", "--show-toplevel"], text=True,
                               cwd=Path(a.repo).expanduser() if a.repo else None).strip()
        if "desktop" in clients and sys.platform != "darwin":
            p.error("Claude Desktop automatic configuration is macOS only")
    return dict(source=str(Path(__file__).resolve().parents[1]) if a.source else None, languages=langs,
                vector=a.vector or a.all or a.watch, clients=clients, repo=repo,
                service=a.service, watch=a.watch)


def build_drey(stage):
    src = stage / "src"
    run("git", "init", "-q", src)
    run("git", "-C", src, "fetch", "--depth=1", "https://github.com/YegorMy/drey.git", DREY)
    run("git", "-C", src, "checkout", "-q", "--detach", DREY)
    run("cargo", "build", "--release", "--locked", "--target-dir", stage / "build", cwd=src)
    shutil.move(stage / "build/release/drey", stage / "drey")


def servers(languages):
    npm = ROOT / "node"
    commands = {}
    packages = []
    for lang in languages:
        name = SERVERS[lang]
        path = shutil.which(name)
        if lang == "go" and not path:
            run("go", "install", "golang.org/x/tools/gopls@latest", env=dict(os.environ, GOBIN=str(ROOT)))
            path = ROOT / name
        if lang == "rust":
            if not path or sp.run([path, "--version"], capture_output=True).returncode:
                run("rustup", "component", "add", "rust-analyzer")
                path = sp.check_output(["rustup", "which", name], text=True).strip()
        if lang in ("python", "typescript") and not path:
            # TypeScript 7 has no tsserver.js, which typescript-language-server needs.
            packages.extend(["pyright"] if lang == "python" else [name, "typescript@6"])
            path = npm / "node_modules/.bin" / name
        commands[lang] = str(Path(path).absolute())
    if packages:
        run("npm", "install", "--prefix", npm, "--no-audit", "--no-fund", *packages)
    return commands


def configure(commands, service=False):
    lines = ["[daemon]", "idle_timeout_secs = 150", "max_backends = 4"]
    for lang, path in commands.items():
        name = "pyright" if lang == "python" else "typescript" if lang == "typescript" else SERVERS[lang]
        lines += ["", f"[server.{name}]", "command = " + json.dumps(path), "root_markers = []"]
        if lang in ("python", "typescript"):
            lines.append('args = ["--stdio"]')
        lines += [f"[server.{name}.env]", "PATH = " + json.dumps(os.environ["PATH"])]
        lines += {"go": ['GOPROXY = "off"', 'GONOPROXY = "none"', 'GOTOOLCHAIN = "local"'],
                  "rust": ['CARGO_NET_OFFLINE = "true"'],
                  "typescript": ['npm_config_offline = "true"']}.get(lang, [])
    toml = ROOT / "drey.toml"
    toml.write_text("\n".join(lines) + "\n")
    runtime = HOME / (".hl-svc" if service else ".hl-run")
    cfg = dict(drey=str(ROOT / "drey"), config=str(toml), runtime_dir=str(runtime))
    write(CONFIG, cfg)
    return cfg


def client(name, repo, remove=False, created=False):
    args = ["mcp", "--repo", str(repo)]
    if name == "claude":
        if remove:
            try:
                run("claude", "mcp", "remove", "--scope", "local", "helios", cwd=repo)
            except (FileNotFoundError, sp.CalledProcessError) as exc:
                print(f"Could not remove Claude registration in {repo}: {exc}", file=sys.stderr)
        else:
            run("claude", "mcp", "add", "--scope", "local", "--transport", "stdio",
                "helios", "--", BIN, *args, cwd=repo)
        return
    if name == "codex":
        path = repo / ".codex/config.toml"
        text = path.read_text() if path.exists() else ""
        section = '\n[mcp_servers.helios]\ncommand = ' + json.dumps(str(BIN)) + '\nargs = ' + json.dumps(args) + '\n'
        if remove:
            current = tomllib.loads(text).get("mcp_servers", {}).get("helios")
            if section in text and current == dict(command=str(BIN), args=args):
                new = text.replace(section, "", 1)
                tomllib.loads(new)
                if created and not new.strip():
                    path.unlink()
                else:
                    path.write_text(new)
            else:
                print("Left changed Codex settings:", path)
        else:
            if "helios" in tomllib.loads(text).get("mcp_servers", {}):
                raise ValueError(f"helios already configured in {path}")
            tomllib.loads(text + section)
            created = not path.exists()
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text + section)
        return created
    path, key = {
        "cursor": (repo / ".cursor/mcp.json", "mcpServers"),
        "desktop": (HOME / "Library/Application Support/Claude/claude_desktop_config.json", "mcpServers"),
        "opencode": (repo / "opencode.json", "mcp"),
        "vscode": (repo / ".vscode/mcp.json", "servers"),
    }[name]
    entry = dict(command=str(BIN), args=args)
    if name == "vscode":
        entry["type"] = "stdio"
    if name == "opencode":
        entry = dict(command=[str(BIN), *args], type="local", enabled=True)
    data = read(path)
    group = data.setdefault(key, {})
    if remove:
        if group.get("helios") != entry:
            print("Left changed settings:", path)
            return
        del group["helios"]
        if created and data == {key: {}}:
            path.unlink()
            return
    else:
        if "helios" in group:
            raise ValueError(f"helios already configured in {path}")
        group["helios"] = entry
    created = not path.exists()
    write(path, data)
    return created


def doctor(state, starting=False, previous=None):
    run(BIN, "--help", stdout=sp.DEVNULL)
    print("OK CLI:", BIN)
    if state["languages"]:
        if read(CONFIG) != state["config"]:
            raise ValueError(f"machine settings differ: {CONFIG}")
        run(ROOT / "drey", "--version")
        if state.get("service"):
            drey_service.status(state["config"], starting)
        cfg = tomllib.loads((ROOT / "drey.toml").read_text())
        for name, server in cfg["server"].items():
            if not os.access(server["command"], os.X_OK):
                raise ValueError("missing server: " + server["command"])
            print("OK", name, server["command"])
    if state["vector"]:
        module = ROOT / "code-chunk/index.mjs"
        run("node", module, stdin=sp.DEVNULL)
        print("OK --code-chunk", module)
    if state.get("watch"):
        drey_service.watch_status(BIN, state["watch_env"], starting, previous)
    for name in state["clients"]:
        print("Registered at install:", name, state["repo"])


def install(state, update=False):
    src = Path(state["source"]) if state["source"] else Path(__file__).resolve().parents[1]
    langs = state["languages"]
    service = state.get("service", False)
    watch = state.get("watch", False)
    if not update and (ROOT.exists() or BIN.exists() or BIN.is_symlink()):
        raise ValueError(f"existing installation: {ROOT} or {BIN}; use helios update or move it first")
    if langs and CONFIG.exists() and read(CONFIG) != state.get("config"):
        raise ValueError(f"existing LSP configuration: {CONFIG}; move it first")
    needs = ["git"]
    if state["source"] or ("go" in langs and not shutil.which("gopls") and not update):
        needs.append("go")
    if state["source"] and langs:
        needs += ["cargo", "rustc"]
    if service or watch:
        drey_service.check_manager()
    if state["vector"] or {"python", "typescript"}.intersection(langs):
        needs += ["node", "npm"]
    if "claude" in state["clients"] and not update:
        needs += ["claude"]
    for tool in needs:
        if not shutil.which(tool):
            raise ValueError("missing prerequisite: " + tool)
    ROOT.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=ROOT.parent) as tmp:
        stage = Path(tmp)
        if state["source"]:
            run("go", "build", "-o", stage / "helios", "./cmd/helios", cwd=src, env=dict(os.environ, GOWORK="off"))
            if langs:
                build_drey(stage)
        else:
            shutil.copy(src / "bin/helios", stage)
            if langs:
                shutil.copy(src / "bin/drey", stage)
        if state["vector"]:
            chunk = stage / "code-chunk"
            shutil.copytree(src / "tools/code-chunk", chunk, ignore=shutil.ignore_patterns("node_modules"))
            run("npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund", cwd=chunk)
            run("node", chunk / "index.mjs", stdin=sp.DEVNULL)
        ROOT.mkdir(exist_ok=True)
        if watch and update:
            drey_service.remove_watch()
        if langs:
            if service and update:
                drey_service.remove(state["config"])
            (stage / "drey").replace(ROOT / "drey")
            if not update:
                try:
                    state["config"] = configure(servers(langs), service)
                except Exception:
                    shutil.rmtree(ROOT)
                    raise
        if state["vector"]:
            if (ROOT / "code-chunk").exists():
                (ROOT / "code-chunk").rename(stage / "old")
            chunk.rename(ROOT / "code-chunk")
        (stage / "helios").replace(ROOT / "helios")
        shutil.copyfile(src / "tools/install.py", ROOT / "helios-install.py")
        shutil.copyfile(src / "tools/drey_service.py", ROOT / "drey_service.py")
        shutil.copyfile(src / "tools/release.py", ROOT / "release.py")
        if not state["source"]:
            shutil.copytree(src / "licenses", ROOT / "licenses", dirs_exist_ok=True)
    BIN.parent.mkdir(parents=True, exist_ok=True)
    if not update:
        BIN.symlink_to(ROOT / "helios")
        requested, state["clients"] = state["clients"], []
        state["created"] = []
        if watch:
            state["watch_env"] = drey_service.watch_env()
    write(STATE, state)
    if service:
        drey_service.start(state["config"])
    previous = None
    if watch:
        previous = drey_service.last_pass(BIN, state["watch_env"])
        drey_service.start_watch(ROOT, state["watch_env"])
    if not update:
        for name in requested:
            print("Registering", name, "(on failure, helios uninstall removes completed steps)")
            if client(name, Path(state["repo"])):
                state["created"].append(name)
            state["clients"].append(name)
            write(STATE, state)
    doctor(state, starting=True, previous=previous)
    print("Add ~/.local/bin to PATH.", "The watch service indexes connected folders; connect new ones "
          "with helios watch --folder DIR." if watch else "No indexing or Voyage requests were made.")


def main():
    if Path(__file__).name == "install.py":
        bundled = (Path(__file__).resolve().parents[1] / "bin/helios").is_file()
        if not bundled and not {"--source", "-h", "--help"}.intersection(sys.argv):
            run(sys.executable, Path(__file__).with_name("release.py"), *sys.argv[1:])
            return
        install(options())
        return
    state = read(STATE)
    action = sys.argv[1]
    if action == "doctor":
        doctor(state)
    elif action == "update":
        if not state["source"]:
            release.fetch(["--rebuild-managed"])
            return
        source = Path(state["source"])
        print("Rebuilding local checkout:", source, flush=True)
        run(sys.executable, source / "tools/install.py", "--rebuild-managed", cwd=source)
    elif action == "uninstall":
        if state.get("service"):
            drey_service.remove(state["config"])
        if state.get("watch"):
            drey_service.remove_watch()
        for name in list(state["clients"]):
            client(name, Path(state["repo"]), remove=True, created=name in state["created"])
            state["clients"].remove(name)
            write(STATE, state)
        if state["languages"] and read(CONFIG) == state["config"]:
            CONFIG.unlink()
        if BIN.is_symlink() and BIN.readlink() == ROOT / "helios":
            BIN.unlink()
        shutil.rmtree(ROOT)
        print("Removed Helios. Project settings, caches and shared toolchains retained.")


if __name__ == "__main__":
    try:
        if sys.argv[1:] == ["--rebuild-managed"]:
            install(read(STATE), update=True)
        else:
            main()
    except (OSError, ValueError, tarfile.TarError, sp.CalledProcessError) as exc:
        sys.exit(f"Helios: {exc}")

"""Per-user Drey and Helios Watch services for the Helios installer."""
import json
import os
from pathlib import Path
import plistlib
import subprocess as sp
import sys
import time

LABEL = "com.github.YegorMy.helios.drey"
UNIT = "helios-drey.service"
WATCH_LABEL = "com.github.YegorMy.helios.watch"
WATCH_UNIT = "helios-watch.service"


def run(*args, **kw):
    sp.run(args, check=True, **kw)


def check_manager():
    if sys.platform == "darwin":
        run("launchctl", "print", f"gui/{os.getuid()}", stdout=sp.DEVNULL)
    else:
        run("systemctl", "--user", "show", "--property=Version", stdout=sp.DEVNULL)


def _file(label, unit):
    if sys.platform == "darwin":
        return Path.home() / "Library/LaunchAgents" / (label + ".plist")
    return Path(os.getenv("XDG_CONFIG_HOME") or Path.home() / ".config") / "systemd/user" / unit


def _definition(label, description, args, env, logs):
    """A launchd job or systemd unit that keeps args running; logs are plist keys."""
    if sys.platform == "darwin":
        return plistlib.dumps(dict(Label=label, ProgramArguments=args,
                                   EnvironmentVariables=env, KeepAlive=True, **logs))

    def quote(value):
        return json.dumps(value, ensure_ascii=False).replace("%", "%%")

    command = [quote(args[0]), *(quote(a) if os.sep in a else a for a in args[1:])]
    lines = ["[Unit]", "Description=" + description, "",
             "[Service]", "Type=exec", "ExecStart=:" + " ".join(command),
             "Restart=always"]
    lines.extend("Environment=" + quote(k + "=" + v) for k, v in env.items())
    lines.extend(["", "[Install]", "WantedBy=default.target", ""])
    return "\n".join(lines).encode()


def _start(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    if sys.platform == "darwin":
        run("launchctl", "bootstrap", f"gui/{os.getuid()}", path)
    else:
        run("systemctl", "--user", "daemon-reload")
        run("systemctl", "--user", "enable", "--now", path.name)


def _remove(label, path):
    if not path.exists():
        return False
    if sys.platform == "darwin":
        target = f"gui/{os.getuid()}/{label}"
        if sp.run(["launchctl", "print", target], capture_output=True).returncode == 0:
            run("launchctl", "bootout", target)
            # bootout returns before launchd drops the job; a bootstrap sooner fails with EIO.
            while sp.run(["launchctl", "print", target], capture_output=True).returncode == 0:
                time.sleep(0.05)
    else:
        run("systemctl", "--user", "disable", "--now", path.name)
    path.unlink()
    if sys.platform != "darwin":
        run("systemctl", "--user", "daemon-reload")
    return True


def _registered(label, path):
    if sys.platform == "darwin":
        run("launchctl", "print", f"gui/{os.getuid()}/{label}", stdout=sp.DEVNULL)
    else:
        run("systemctl", "--user", "is-active", "--quiet", path.name)


def service_file():
    return _file(LABEL, UNIT)


def start(cfg):
    env = {"DREY_CONFIG": cfg["config"], "DREY_RUNTIME_DIR": cfg["runtime_dir"]}
    logs = {"StandardErrorPath": str(Path(cfg["drey"]).with_name("drey.log"))}
    path = service_file()
    _start(path, _definition(LABEL, "Helios Drey language server proxy",
                             [cfg["drey"], "daemon"], env, logs))
    print("Drey user service:", path)


def remove(cfg):
    if _remove(LABEL, service_file()):
        (Path(cfg["runtime_dir"]) / "daemon.sock").unlink(missing_ok=True)


def status(cfg, starting):
    _registered(LABEL, service_file())
    # Registration is asynchronous. Probe the control socket, never start a shim.
    deadline = time.monotonic() + (5 if starting else 0)
    while True:
        reply = sp.run([cfg["drey"], "status", "--json"], capture_output=True, text=True,
                        env=dict(os.environ, DREY_RUNTIME_DIR=cfg["runtime_dir"]))
        if reply.returncode == 0:
            print("OK Drey user service:", cfg["runtime_dir"])
            return
        if time.monotonic() >= deadline:
            raise ValueError("Drey user service: " + reply.stderr.strip())
        time.sleep(0.1)


def watch_file():
    return _file(WATCH_LABEL, WATCH_UNIT)


def watch_env():
    """What the service needs from the installing shell; never the Voyage key."""
    env = {"PATH": os.environ["PATH"]}
    env.update({k: os.environ[k] for k in ("XDG_CONFIG_HOME", "XDG_CACHE_HOME") if os.getenv(k)})
    return env


def start_watch(root, env):
    args = [str(root / "helios"), "watch", "--serve", "--code-chunk", str(root / "code-chunk/index.mjs")]
    log = str(root / "watch.log")
    path = watch_file()
    _start(path, _definition(WATCH_LABEL, "Helios Watch index service", args, env,
                             {"StandardOutPath": log, "StandardErrorPath": log}))
    print("Helios Watch user service:", path)


def remove_watch():
    _remove(WATCH_LABEL, watch_file())


def last_pass(binary, env):
    out = sp.check_output([binary, "watch", "--list"], text=True, env=dict(os.environ, **env))
    return json.loads(out).get("last_pass")


def watch_status(binary, env, starting, previous):
    _registered(WATCH_LABEL, watch_file())
    # A registered service may still fail to run: after a start, wait for its first pass.
    deadline = time.monotonic() + 10
    while True:
        passed = last_pass(binary, env)
        if not starting or passed != previous:
            break
        if time.monotonic() >= deadline:
            raise ValueError("Helios Watch user service completed no pass in 10 seconds")
        time.sleep(0.1)
    print("OK Helios Watch user service, last_pass:", passed or "never")

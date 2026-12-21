"""Per-user Drey lifecycle for the Helios installer."""
import json
import os
from pathlib import Path
import plistlib
import subprocess as sp
import sys
import time

LABEL = "com.github.YegorMy.helios.drey"


def run(*args, **kw):
    sp.run(args, check=True, **kw)


def check_manager():
    if sys.platform == "darwin":
        run("launchctl", "print", f"gui/{os.getuid()}", stdout=sp.DEVNULL)
    else:
        run("systemctl", "--user", "show", "--property=Version", stdout=sp.DEVNULL)


def service_file():
    if sys.platform == "darwin":
        return Path.home() / "Library/LaunchAgents" / (LABEL + ".plist")
    return Path(os.getenv("XDG_CONFIG_HOME") or Path.home() / ".config") / "systemd/user/helios-drey.service"


def service_definition(cfg):
    env = {"DREY_CONFIG": cfg["config"], "DREY_RUNTIME_DIR": cfg["runtime_dir"]}
    if sys.platform == "darwin":
        return plistlib.dumps(dict(Label=LABEL, ProgramArguments=[cfg["drey"], "daemon"],
                                   EnvironmentVariables=env, KeepAlive=True,
                                   StandardErrorPath=str(Path(cfg["drey"]).with_name("drey.log"))))

    def quote(value):
        return json.dumps(value, ensure_ascii=False).replace("%", "%%")

    lines = ["[Unit]", "Description=Helios Drey language server proxy", "",
             "[Service]", "Type=exec", "ExecStart=:" + quote(cfg["drey"]) + " daemon",
             "Restart=always"]
    lines.extend("Environment=" + quote(k + "=" + v) for k, v in env.items())
    lines.extend(["", "[Install]", "WantedBy=default.target", ""])
    return "\n".join(lines).encode()


def start(cfg):
    path = service_file()
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(service_definition(cfg))
    if sys.platform == "darwin":
        run("launchctl", "bootstrap", f"gui/{os.getuid()}", path)
    else:
        run("systemctl", "--user", "daemon-reload")
        run("systemctl", "--user", "enable", "--now", path.name)
    print("Drey user service:", path)


def remove(cfg):
    path = service_file()
    if not path.exists():
        return
    if sys.platform == "darwin":
        target = f"gui/{os.getuid()}/{LABEL}"
        if sp.run(["launchctl", "print", target], capture_output=True).returncode == 0:
            run("launchctl", "bootout", target)
    else:
        run("systemctl", "--user", "disable", "--now", path.name)
    path.unlink()
    if sys.platform != "darwin":
        run("systemctl", "--user", "daemon-reload")
    (Path(cfg["runtime_dir"]) / "daemon.sock").unlink(missing_ok=True)


def status(cfg, starting):
    if sys.platform == "darwin":
        run("launchctl", "print", f"gui/{os.getuid()}/{LABEL}", stdout=sp.DEVNULL)
    else:
        run("systemctl", "--user", "is-active", "--quiet", service_file().name)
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

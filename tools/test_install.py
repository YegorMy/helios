"""Offline installer tests. Run with python3 -B -m unittest discover -s tools."""
import io
import json
import hashlib
import tarfile
import plistlib
import tempfile
import tomllib
import unittest
from pathlib import Path
from unittest.mock import call, patch

import install
import release
import drey_service


def launchd_jobs():
    """launchctl print finds the job, still finds it after bootout, then it is gone."""
    return [install.sp.CompletedProcess([], code) for code in (0, 0, 113)]


class InstallerTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.repo = Path(tmp.name) / "project with spaces"
        self.repo.mkdir()
        paths = patch.multiple(install, HOME=self.repo, ROOT=self.repo,
                               CONFIG=self.repo / "lsp.json", BIN=self.repo / "bin/helios")
        paths.start()
        self.addCleanup(paths.stop)

    def test_release_install_and_update(self):
        folder = self.repo / "download/v0.1.2"
        folder.mkdir(parents=True)
        archive = folder / release.asset()
        binary = self.repo / "helios"
        binary.write_text("#!/bin/sh\nexit 0\n")
        binary.chmod(0o755)
        with tarfile.open(archive, "w:gz") as bundle:
            bundle.add(binary, "bin/helios")
            bundle.add(binary, "licenses/test")
            for name in ("install.py", "release.py", "drey_service.py"):
                bundle.add(Path(__file__).with_name(name), "tools/" + name)
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        (folder / "SHA256SUMS").write_text(f"{digest}  {archive.name}\n")
        root = self.repo / ".local/libexec/helios-managed"
        with patch.object(release, "RELEASES", self.repo.as_uri()), \
                patch.dict(install.os.environ, HOME=str(self.repo)):
            release.fetch(["--cli-only"], "v0.1.2")
            self.assertIsNone(install.read(root / "install.json")["source"])
            (root / "helios").unlink()
            (self.repo / "latest").mkdir()
            (self.repo / "latest/download").symlink_to(folder)
            release.fetch(["--rebuild-managed"])
            self.assertTrue((root / "helios").is_file())
            archive.write_bytes(b"corrupt")
            with self.assertRaisesRegex(ValueError, "SHA-256"):
                release.fetch(["--rebuild-managed"])

    def test_clients_round_trip(self):
        for name in ["cursor", "codex", "opencode", "vscode", "desktop"]:
            created = install.client(name, self.repo)
            self.assertTrue(created)
            install.client(name, self.repo, remove=True, created=created)
        self.assertFalse([p for p in self.repo.rglob("*") if p.is_file()])

    def test_existing_settings(self):
        path = self.repo / "opencode.json"
        data = {"mcp": {"other": {"enabled": False}}}
        install.write(path, data)
        self.assertFalse(install.client("opencode", self.repo))
        with self.assertRaises(ValueError):
            install.client("opencode", self.repo)
        install.client("opencode", self.repo, remove=True)
        self.assertEqual(install.read(path), data)

    def test_codex_user_edits(self):
        path = self.repo / ".codex/config.toml"
        path.parent.mkdir()
        path.write_text('# existing\n[other]\nkey = 1\n')
        install.client("codex", self.repo)
        text = path.read_text() + 'env_vars = ["VOYAGEAI_API_KEY"]\n'
        path.write_text(text)
        install.client("codex", self.repo, remove=True)
        self.assertEqual(path.read_text(), text)

    def test_drey_commands(self):
        config = install.configure({k: str(self.repo / v) for k, v in install.SERVERS.items()})
        self.assertEqual(json.loads(install.CONFIG.read_text()), config)
        servers = tomllib.loads(Path(config["config"]).read_text())["server"]
        self.assertEqual(set(servers), {"typescript", "pyright", "gopls", "rust-analyzer"})
        self.assertEqual(servers["pyright"]["args"], ["--stdio"])
        self.assertEqual(servers["gopls"]["env"]["GOPROXY"], "off")

    def test_typescript_server_pins_typescript_6(self):
        with patch.object(install.shutil, "which", return_value=None), patch.object(install, "run") as run:
            install.servers(["typescript"])
            self.assertEqual(run.call_args.args[-2:], ("typescript-language-server", "typescript@6"))
            run.assert_called_once()

    def test_claude_local(self):
        with patch.object(install, "run") as run:
            install.client("claude", self.repo)
            run.assert_called_once_with("claude", "mcp", "add", "--scope", "local",
                                        "--transport", "stdio", "helios", "--", install.BIN,
                                        "mcp", "--repo", str(self.repo), cwd=self.repo)

    def test_launch_agent(self):
        with patch.object(install.sys, "platform", "darwin"), patch.object(drey_service, "run") as run, \
                patch.dict(install.os.environ, HOME=str(self.repo)):
            cfg = install.configure({"go": "/bin/gopls"}, service=True)
            drey_service.start(cfg)
            path = drey_service.service_file()
            job = plistlib.loads(path.read_bytes())
            self.assertEqual(job["ProgramArguments"], [cfg["drey"], "daemon"])
            self.assertTrue(job["KeepAlive"])
            self.assertEqual(job["EnvironmentVariables"]["DREY_RUNTIME_DIR"], cfg["runtime_dir"])
            self.assertEqual(job["EnvironmentVariables"]["DREY_CONFIG"], cfg["config"])
            domain = f"gui/{install.os.getuid()}"
            run.assert_called_once_with("launchctl", "bootstrap", domain, path)
            with patch.object(install.sp, "run", side_effect=launchd_jobs()) as query:
                drey_service.remove(cfg)
            self.assertEqual(query.call_count, 3)
            self.assertEqual(run.call_args, call("launchctl", "bootout", domain + "/" + job["Label"]))
            self.assertFalse(path.exists())

    def test_systemd_user_unit(self):
        config = self.repo / ".config/helios/lsp.json"
        with patch.object(install.sys, "platform", "linux"), patch.object(install, "CONFIG", config), \
                patch.object(drey_service, "run") as run, \
                patch.dict(install.os.environ, XDG_CONFIG_HOME=str(config.parents[1])):
            cfg = install.configure({"typescript": "/bin/typescript-language-server"}, service=True)
            drey_service.start(cfg)
            path = self.repo / ".config/systemd/user/helios-drey.service"
            unit = path.read_text()
            self.assertIn(f'ExecStart=:"{cfg["drey"]}" daemon', unit)
            self.assertIn(f'Environment="DREY_CONFIG={cfg["config"]}"', unit)
            self.assertIn(f'Environment="DREY_RUNTIME_DIR={cfg["runtime_dir"]}"', unit)
            self.assertIn("WantedBy=default.target", unit)
            socket = Path(cfg["runtime_dir"]) / "daemon.sock"
            socket.parent.mkdir()
            socket.touch()
            drey_service.remove(cfg)
            self.assertFalse(socket.exists())
            self.assertFalse(path.exists())
            self.assertEqual(run.call_args_list, [
                call("systemctl", "--user", "daemon-reload"),
                call("systemctl", "--user", "enable", "--now", path.name),
                call("systemctl", "--user", "disable", "--now", path.name),
                call("systemctl", "--user", "daemon-reload"),
            ])

    def test_watch_launch_agent(self):
        env = dict(HOME=str(self.repo), PATH="/opt/node/bin:/usr/bin", VOYAGEAI_API_KEY="fixture-key",
                   XDG_CACHE_HOME=str(self.repo / "cache"), XDG_CONFIG_HOME="")
        with patch.object(install.sys, "platform", "darwin"), patch.object(drey_service, "run") as run, \
                patch.dict(install.os.environ, env):
            drey_service.start_watch(self.repo, drey_service.watch_env())
            path = drey_service.watch_file()
            job = plistlib.loads(path.read_bytes())
            self.assertEqual(job["Label"], "com.github.YegorMy.helios.watch")
            self.assertEqual(job["ProgramArguments"], [str(self.repo / "helios"), "watch", "--serve",
                                                       "--code-chunk", str(self.repo / "code-chunk/index.mjs")])
            self.assertEqual(job["EnvironmentVariables"],
                             {"PATH": env["PATH"], "XDG_CACHE_HOME": env["XDG_CACHE_HOME"]})
            self.assertTrue(job["KeepAlive"])
            self.assertEqual(job["StandardOutPath"], str(self.repo / "watch.log"))
            self.assertEqual(job["StandardErrorPath"], str(self.repo / "watch.log"))
            self.assertNotIn(b"fixture-key", path.read_bytes())
            domain = f"gui/{install.os.getuid()}"
            run.assert_called_once_with("launchctl", "bootstrap", domain, path)
            with patch.object(install.sp, "run", side_effect=launchd_jobs()):
                drey_service.remove_watch()
            self.assertEqual(run.call_args, call("launchctl", "bootout", domain + "/" + job["Label"]))
            self.assertFalse(path.exists())

    def test_watch_systemd_unit(self):
        env = dict(HOME=str(self.repo), PATH="/opt/node/bin:/usr/bin", VOYAGEAI_API_KEY="fixture-key",
                   XDG_CONFIG_HOME=str(self.repo / "config"), XDG_CACHE_HOME="")
        with patch.object(install.sys, "platform", "linux"), patch.object(drey_service, "run"), \
                patch.dict(install.os.environ, env):
            drey_service.start_watch(self.repo, drey_service.watch_env())
            unit = (self.repo / "config/systemd/user/helios-watch.service").read_text()
            self.assertIn(f'ExecStart=:"{self.repo / "helios"}" watch --serve --code-chunk '
                          f'"{self.repo / "code-chunk/index.mjs"}"\n', unit)
            self.assertIn(f'Environment="PATH={env["PATH"]}"', unit)
            self.assertIn(f'Environment="XDG_CONFIG_HOME={env["XDG_CONFIG_HOME"]}"', unit)
            self.assertIn("Restart=always", unit)
            self.assertNotIn("fixture-key", unit)

    def test_watch_waits_for_a_new_pass(self):
        with patch.object(drey_service, "_registered"), patch.object(drey_service.time, "sleep"), \
                patch.object(drey_service, "last_pass", side_effect=["old", "new"]) as passes:
            drey_service.watch_status("helios", {}, True, "old")
            self.assertEqual(passes.call_count, 2)
        with patch.object(drey_service, "_registered"), \
                patch.object(drey_service.time, "monotonic", side_effect=[0, 11]), \
                patch.object(drey_service, "last_pass", return_value="old"):
            with self.assertRaisesRegex(ValueError, "no pass"):
                drey_service.watch_status("helios", {}, True, "old")

    def test_update_restarts_watch(self):
        state = dict(source=str(Path(__file__).resolve().parents[1]), languages=[], vector=False,
                     clients=[], watch=True, watch_env={"PATH": "/usr/bin"})
        events = []

        def build(*args, **kw):
            Path(args[3]).write_text("new")

        def replaced():
            path = install.ROOT / "helios"
            return path.exists() and path.read_text() == "new"

        with patch.object(install, "STATE", self.repo / "install.json"), \
                patch.object(install.shutil, "which", return_value="/bin/tool"), \
                patch.object(install, "run", side_effect=build), patch.object(install, "doctor"), \
                patch.object(install, "drey_service") as service:
            service.remove_watch.side_effect = lambda: events.append(("stop", replaced()))
            service.start_watch.side_effect = lambda *args: events.append(("start", replaced()))
            install.install(state, update=True)
        self.assertEqual(events, [("stop", False), ("start", True)])

    def test_watch_selection(self):
        for args, watch, vector in [(["--watch"], True, True), (["--all"], False, True),
                                    (["--vector"], False, True), (["--cli-only"], False, False)]:
            with patch.object(install.sys, "argv", ["install.sh", *args]):
                chosen = install.options()
                self.assertEqual((chosen["watch"], chosen["vector"]), (watch, vector), args)
        with patch.object(install.sys, "argv", ["install.sh", "--cli-only", "--watch"]), \
                patch.object(install.sys, "stderr"), self.assertRaises(SystemExit):
            install.options()

    def test_no_terminal_names_options(self):
        err = io.StringIO()
        with patch.object(install.sys, "argv", ["install.sh"]), \
                patch.object(install.sys, "stdin", io.StringIO()), \
                patch.object(install.sys, "stderr", err), \
                patch("builtins.input", side_effect=AssertionError("asked")), \
                self.assertRaises(SystemExit) as stop:
            install.options()
        self.assertEqual(stop.exception.code, 2)
        self.assertIn("--languages typescript --mcp claude --repo", err.getvalue())
        self.assertIn("--cli-only", err.getvalue())
        self.assertIn(",".join(install.CLIENTS), err.getvalue())

    def test_service_selection(self):
        for args, expected in [(["--all", "--service"], True), (["--languages", "python"], False),
                               (["--all"], False), (["--vector"], False),
                               (["--cli-only"], False)]:
            with patch.object(install.sys, "argv", ["install.sh", *args]):
                self.assertEqual(install.options()["service"], expected)

    def test_update_keeps_custom_toml_and_no_service(self):
        cfg = install.configure({"go": "/bin/gopls"})
        toml = Path(cfg["config"])
        custom = toml.read_text().replace("150", "600")
        toml.write_text(custom)
        state = dict(config=cfg, source=str(Path(__file__).resolve().parents[1]),
                     languages=["go"], vector=False, clients=[])

        def build(*args, **kw):
            Path(args[3]).touch()

        with patch.object(install, "STATE", self.repo / "install.json"), \
                patch.object(install.shutil, "which", return_value="/bin/tool"), \
                patch.object(install, "run", side_effect=build), patch.object(install, "doctor"), \
                patch.object(install, "build_drey", side_effect=lambda stage: (stage / "drey").touch()), \
                patch.object(install, "drey_service") as service:
            install.install(state, update=True)
            self.assertEqual(service.mock_calls, [])
            self.assertEqual(toml.read_text(), custom)
            self.assertTrue((install.ROOT / "drey_service.py").exists())

    def test_uninstall_after_claude_or_repo_disappears(self):
        with patch.object(install, "run", side_effect=FileNotFoundError("claude")), \
                patch.object(install.sys, "stderr") as stderr:
            install.client("claude", self.repo, remove=True)
            self.assertTrue(stderr.write.called)

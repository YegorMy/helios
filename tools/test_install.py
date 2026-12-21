"""Offline installer tests. Run with python3 -B -m unittest discover -s tools."""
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
            with patch.object(install.sp, "run", return_value=install.sp.CompletedProcess([], 0)):
                drey_service.remove(cfg)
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

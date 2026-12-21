"""Offline installer tests. Run with python3 -B -m unittest discover -s tools."""
import json
import tempfile
import tomllib
import unittest
from pathlib import Path
from unittest.mock import patch

import install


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

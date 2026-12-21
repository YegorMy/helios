"""Cold-start integration test. Pass absolute HELIOS and DREY paths; put
typescript-language-server, TypeScript and Node on PATH. No npm install.
"""
import json
import os
from pathlib import Path
import shutil
import subprocess as sp
import tempfile
import unittest


class TypeScriptNavigation(unittest.TestCase):
    @unittest.skipUnless(os.getenv("HELIOS") and os.getenv("DREY"), "set HELIOS and DREY")
    def test_unopened_tsx_consumer(self):
        helios, drey = os.environ["HELIOS"], os.environ["DREY"]
        server = shutil.which("typescript-language-server")
        self.assertIsNotNone(server)
        with tempfile.TemporaryDirectory(dir="/tmp") as tmp:
            home = Path(tmp).resolve()
            repo = home / "project"
            runtime = home / "run"
            env = dict(os.environ, HOME=str(home), XDG_CONFIG_HOME=str(home / "config"),
                       XDG_CACHE_HOME=str(home / "cache"), GIT_CONFIG_GLOBAL=os.devnull,
                       GIT_CONFIG_NOSYSTEM="1", npm_config_offline="true",
                       DREY_RUNTIME_DIR=str(runtime))
            src = repo / "src"
            src.mkdir(parents=True)
            (repo / "tsconfig.json").write_text(json.dumps({
                "compilerOptions": {"jsx": "preserve", "baseUrl": ".", "paths": {"@/*": ["src/*"]}},
                "include": ["src"],
            }))
            (src / "price.ts").write_text("export function price() { return 5 }\nprice()\n")
            (src / "cart.tsx").write_text("import {price} from '@/price'\nexport const total = price()\n")
            for args in [["init", "-q"], ["add", "."], ["-c", "user.name=Test",
                         "-c", "user.email=test@example.org", "commit", "-qm", "fixture"]]:
                sp.run(["git", *args], cwd=repo, env=env, check=True)
            config = Path(sp.check_output([helios, "config-path", "--repo", repo], env=env, text=True).strip())
            config.parent.mkdir(parents=True, exist_ok=True)
            config.write_text(json.dumps({"source_root": "src", "lsp": {"servers": {"typescript": {
                "initialization_options": {"disableAutomaticTypingAcquisition": True}
            }}}}))
            toml = home / "drey.toml"
            toml.write_text(f'[server.typescript]\ncommand = {json.dumps(server)}\n'
                            'args = ["--stdio"]\nroot_markers = []\n')
            (config.parent.parent / "lsp.json").write_text(json.dumps({
                "drey": drey, "runtime_dir": str(runtime), "config": str(toml),
            }))
            # Do not open cart.tsx: only a project-wide search can find its call.
            query = {"requests": [{"op": "references", "path": "src/price.ts", "symbol": "price"}]}
            try:
                output = sp.check_output([helios, "lsp", "--repo", repo], input=json.dumps(query),
                                         text=True, env=env)
                result = json.loads(output)["results"][0]
                hits = {(hit["path"], hit["line"]) for hit in result["hits"]}
                self.assertIn(("src/price.ts", 2), hits)
                self.assertIn(("src/cart.tsx", 2), hits)
            finally:
                sp.run([drey, "stop"], env=env, capture_output=True)


if __name__ == "__main__":
    unittest.main()

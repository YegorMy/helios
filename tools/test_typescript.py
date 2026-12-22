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


@unittest.skipUnless(os.getenv("HELIOS") and os.getenv("DREY"), "set HELIOS and DREY")
class TypeScriptNavigation(unittest.TestCase):
    def navigate(self, files, requests, source_root="src"):
        """Commit files and query a cold server; source_root limits only vector search."""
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
            for name, text in files.items():
                path = repo / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(text, encoding="utf-8")
            for args in [["init", "-q"], ["add", "."], ["-c", "user.name=Test",
                         "-c", "user.email=test@example.org", "commit", "-qm", "fixture"]]:
                sp.run(["git", *args], cwd=repo, env=env, check=True)
            config = Path(sp.check_output([helios, "config-path", "--repo", repo], env=env, text=True).strip())
            config.parent.mkdir(parents=True, exist_ok=True)
            config.write_text(json.dumps({"source_root": source_root, "lsp": {"servers": {"typescript": {
                "initialization_options": {"disableAutomaticTypingAcquisition": True}
            }}}}))
            toml = home / "drey.toml"
            toml.write_text(f'[server.typescript]\ncommand = {json.dumps(server)}\n'
                            'args = ["--stdio"]\nroot_markers = []\n')
            (config.parent.parent / "lsp.json").write_text(json.dumps({
                "drey": drey, "runtime_dir": str(runtime), "config": str(toml),
            }))
            try:
                output = sp.check_output([helios, "lsp", "--repo", repo],
                                         input=json.dumps({"requests": requests}), text=True, env=env)
                return json.loads(output)["results"]
            finally:
                sp.run([drey, "stop"], env=env, capture_output=True)

    def test_unopened_tsx_consumer(self):
        # Do not open cart.tsx: only a project-wide search can find its call.
        result, = self.navigate({
            "tsconfig.json": json.dumps({
                "compilerOptions": {"jsx": "preserve", "baseUrl": ".", "paths": {"@/*": ["src/*"]}},
                "include": ["src"],
            }),
            "src/price.ts": "export function price() { return 5 }\nprice()\n",
            "src/cart.tsx": "import {price} from '@/price'\nexport const total = price()\n",
        }, [{"op": "references", "path": "src/price.ts", "symbol": "price"}])
        hits = {(hit["path"], hit["line"]) for hit in result["hits"]}
        self.assertIn(("src/price.ts", 2), hits)
        self.assertIn(("src/cart.tsx", 2), hits)

    def test_project_config_outside_source_root(self):
        result, = self.navigate({
            "web/tsconfig.json": json.dumps({"files": [], "references": [{"path": "./tsconfig.app.json"}]}),
            "web/tsconfig.app.json": json.dumps({
                "compilerOptions": {"jsx": "preserve", "baseUrl": ".", "paths": {"@/*": ["src/*"]}},
                "include": ["src", "tests"],
            }),
            "web/src/price.ts": "export function price() { return 5 }\n",
            "web/src/cart.tsx": "import {price} from '@/price'\nexport const total = price()\n",
            "web/tests/price.test.ts": "import {price} from '@/price'\nprice()\n",
        }, [{"op": "references", "path": "web/src/price.ts", "symbol": "price"}], source_root="web/src")
        hits = {(hit["path"], hit["line"]) for hit in result["hits"]}
        self.assertIn(("web/src/cart.tsx", 2), hits)
        self.assertIn(("web/tests/price.test.ts", 2), hits)

    def test_javascript_modules_without_config(self):
        incoming, references, esm, price_refs, twice = self.navigate({
            "src/lib.cjs": "function load() { return 1 }\nmodule.exports = { load }\n",
            "src/other.cjs": "function load() { return 2 }\nload()\n",
            "src/use.cjs": "\n".join([
                "const { load } = require('./lib.cjs')",
                "const ns = require('./lib.cjs')",
                "function destructured() { return load() }",
                "function namespaced() { return ['😀', ns.load()] }",
                "function inline() { return require('./lib.cjs').load() }",
                "function local() { const value = load(); return value }",
                "load()",
                "const { load: read } = require('./lib.cjs')",
                "/** See {@link load()} */",
                "function documented() {}",
                "",
            ]),
            "src/twice.cjs": "function load() { return 1 }\nconst api = { load() { return 2 } }\nmodule.exports = api\n",
            "src/price.mjs": "export function price() { return 5 }\nexport function other() {}\n",
            "src/pay.mjs": "import { other } from './price.mjs'\nother()\n",
            "src/cart.mjs": "import { price as p } from './price.mjs'\nexport function total() { return p() }\n",
        }, [{"op": "incoming", "path": "src/lib.cjs", "symbol": "load"},
            {"op": "references", "path": "src/lib.cjs", "symbol": "load"},
            {"op": "incoming", "path": "src/price.mjs", "symbol": "price"},
            {"op": "references", "path": "src/price.mjs", "symbol": "price"},
            {"op": "incoming", "path": "src/twice.cjs", "symbol": "load"}])
        for result in (incoming, references, esm, price_refs):
            self.assertEqual(result["status"], "ok", result)
        self.assertEqual(twice["status"], "ambiguous", twice)
        self.assertEqual({h["line"] for h in twice["hits"]}, {1, 2})

        def column(line, before):
            return len(line[:line.index(before)].encode("utf-16-le")) // 2 + 1

        calls = {(h["path"], h["line"], h["column"], h["from"]["symbol"]) for h in incoming["hits"]}
        self.assertEqual(calls, {
            ("src/use.cjs", 3, column("function destructured() { return load() }", "load()"), "destructured"),
            ("src/use.cjs", 4, column("function namespaced() { return ['😀', ns.load()] }", "load()"), "namespaced"),
            ("src/use.cjs", 5, column("function inline() { return require('./lib.cjs').load() }", "load()"), "inline"),
            ("src/use.cjs", 6, column("function local() { const value = load(); return value }", "load()"), "local"),
            ("src/use.cjs", 7, 1, "use.cjs"),
        })
        places = {(h["path"], h["line"]) for h in references["hits"]}
        # Lines 1 and 8 are require destructurings, plain and renamed.
        # Line 9 is a JSDoc link: a real reference, but not a call.
        self.assertEqual({line for path, line in places if path == "src/use.cjs"}, {1, 3, 4, 5, 6, 7, 8, 9}, places)
        self.assertNotIn("src/other.cjs", {path for path, _ in places})
        # cart.mjs imports price under another name; pay.mjs only has price in the module path.
        price_places = {h["path"] for h in price_refs["hits"]}
        self.assertIn("src/cart.mjs", price_places, price_refs)
        self.assertNotIn("src/pay.mjs", price_places, price_refs)
        # p() is found by the native answer through the renamed import.
        self.assertEqual({(h["path"], h["line"], h["from"]["symbol"]) for h in esm["hits"]},
                         {("src/cart.mjs", 2, "total")})


if __name__ == "__main__":
    unittest.main()

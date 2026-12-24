"""Check the extension layout recorded in Git, ignoring local build output."""
import json
from pathlib import Path
import subprocess
import unittest

ROOT = Path(__file__).resolve().parents[1]
ENTRIES = {
    "skills": "SKILL.md",
    "tools": "README.md",
    "plugins": "plugin.json",
    "mcp": "README.md",
}


class ExtensionLayout(unittest.TestCase):
    def test_tracked_extensions(self):
        tracked = subprocess.check_output(
            ["git", "ls-files", "-z", "--", *ENTRIES], cwd=ROOT
        ).decode().split("\0")
        files = {Path(name) for name in tracked if name}
        extensions = {Path(*p.parts[:2]) for p in files if len(p.parts) >= 3}
        for folder in sorted(extensions):
            with self.subTest(folder=folder):
                kind, name = folder.parts
                self.assertRegex(name, r"^[a-z]+(?:-[a-z]+)*$")
                entry = folder / ENTRIES[kind]
                self.assertIn(entry, files)
                if kind == "plugins":
                    manifest = json.loads((ROOT / entry).read_text(encoding="utf-8"))
                    self.assertEqual(manifest["id"], name)
                    self.assertTrue(manifest["entry"])
                    if "backend" in manifest["entry"]:
                        self.assertIn(folder / manifest["entry"]["backend"], files)
                    self.assertTrue(manifest["sdk"]["version"])
                    tools = manifest.get("meta", {}).get("tools", [])
                    if tools:
                        capabilities = manifest["sdk"]["capabilities"]
                        self.assertIsInstance(capabilities, list)
                        self.assertIn("tools", capabilities)
                        names = [tool["name"] for tool in tools]
                        self.assertEqual(len(names), len(set(names)))
                        for tool_name in names:
                            self.assertTrue(tool_name.isidentifier(), tool_name)

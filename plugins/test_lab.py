"""Run with python3 -B -m unittest test_lab from plugins/."""
import os
from pathlib import Path
import plistlib
import signal
import subprocess
import sys
import unittest
from unittest.mock import patch

import lab


class LabTest(unittest.TestCase):
    @patch.dict(os.environ, CI="false")
    @patch.object(sys, "platform", "darwin")
    @patch.object(subprocess, "check_output")
    def test_missing_or_wrong_volume(self, info):
        info.side_effect = FileNotFoundError()
        with self.assertRaises(FileNotFoundError):
            lab.storage()
        info.side_effect = None
        volume = {"VolumeUUID": lab.UUID, "MountPoint": str(lab.MOUNT), "Internal": False}
        for change in ({"VolumeUUID": "different"}, {"MountPoint": "/tmp"}, {"Internal": True}):
            with self.subTest(change=change), self.assertRaisesRegex(RuntimeError, "invalid ESSD"):
                info.return_value = plistlib.dumps(volume | change)
                lab.storage()

    @patch.object(subprocess, "check_output")
    def test_system_temp_without_volume_probe(self, info):
        for platform, ci in (("darwin", "true"), ("linux", "false")):
            with self.subTest(platform=platform), patch.object(sys, "platform", platform), \
                    patch.dict(os.environ, CI=ci):
                self.assertEqual(lab.storage(), Path("/tmp").resolve(strict=True))
        info.assert_not_called()

    def test_lifecycle(self):
        base = lab.storage()
        for code, sig in ((0, 0), (7, 0), (0, signal.SIGHUP), (0, signal.SIGINT), (0, signal.SIGTERM)):
            with self.subTest(code=code, sig=sig):
                cmd = [sys.executable, "-B", lab.__file__, "oit", "sh", "-c",
                       'echo "$PLUGIN_LAB"; test "$HOME" = "$TMPDIR" || exit 2; '
                       'touch "$HOME/fixture"; ' + ("exec sleep 30" if sig else f"exit {code}")]
                with subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True) as proc:
                    root = Path(proc.stdout.readline().strip())
                    self.assertEqual(root.parent, base)
                    if sig:
                        proc.send_signal(sig)
                    expected = 128 + sig if sig else code
                    self.assertEqual(proc.wait(timeout=15), expected)
                    self.assertIn(f"exit={expected}, cleaned", proc.stderr.read())
                    self.assertFalse(root.exists())


if __name__ == "__main__":
    unittest.main()

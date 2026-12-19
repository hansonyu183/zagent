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
        info.side_effect = [FileNotFoundError(), plistlib.dumps({
            "VolumeUUID": "different", "MountPoint": str(lab.MOUNT), "Internal": False,
        })]
        with self.assertRaises(FileNotFoundError):
            lab.storage()
        with self.assertRaises(RuntimeError):
            lab.storage()

    def test_lifecycle(self):
        base = lab.storage()
        for sig in (0, signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
            with self.subTest(sig=sig):
                cmd = [sys.executable, "-B", lab.__file__, "oit", "sh", "-c",
                       'echo "$PLUGIN_LAB"; test "$HOME" = "$TMPDIR" || exit 2; '
                       'touch "$HOME/fixture"; ' + ("exec sleep 30" if sig else "exit 7")]
                with subprocess.Popen(cmd, stdout=subprocess.PIPE, text=True) as proc:
                    root = Path(proc.stdout.readline().strip())
                    self.assertEqual(root.parent, base)
                    if sig:
                        proc.send_signal(sig)
                    self.assertEqual(proc.wait(timeout=15), 128 + sig if sig else 7)
                    self.assertFalse(root.exists())


if __name__ == "__main__":
    unittest.main()

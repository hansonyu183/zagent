import json
import os

from cryptography.fernet import Fernet


class Vault:
    """Persist the encrypted bindings and configuration as one atomic snapshot."""

    def __init__(self, root):
        self.path = root / "oit.enc"
        key = root / "secrets" / "oit.key"
        if not key.exists() and not self.path.exists():
            with os.fdopen(os.open(key, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "wb") as f:
                f.write(Fernet.generate_key())
        self.cipher = Fernet(key.read_bytes())

    def read(self):
        return json.loads(self.cipher.decrypt(self.path.read_bytes())) if self.path.exists() else {}

    def save(self, config, rows):
        raw = json.dumps(dict(config=config, rows=rows)).encode()
        temp = self.path.with_suffix(".new")
        with temp.open("wb") as f:
            f.write(self.cipher.encrypt(raw))
            f.flush()
            os.fsync(f.fileno())
        temp.replace(self.path)

"""RSA PKCS#1 v1.5 私钥解密 encrypt_random_key。

优先使用宿主运行时自带的 cryptography（QwenPaw 运行时 site 已内置）；
不可用时回退本机 PATH 上的 openssl pkeyutl（stdin 传密文，不写临时文件）。
私钥与解密出的 random key 只存在内存中，绝不写日志或错误报文。
"""
from __future__ import annotations

import base64
import subprocess
from functools import lru_cache
from pathlib import Path


class RsaDecryptError(Exception):
    def __init__(self, code: str):
        super().__init__(code)
        self.code = code


@lru_cache(maxsize=16)
def _load_key_cached(path: str, mtime_ns: int, size: int):
    from cryptography.hazmat.primitives import serialization

    try:
        data = Path(path).read_bytes()
        return serialization.load_pem_private_key(data, password=None)
    except Exception:
        raise RsaDecryptError("private_key_invalid") from None


def _load_key(path: str):
    p = Path(path)
    try:
        st = p.stat()
    except OSError:
        raise RsaDecryptError("private_key_not_found") from None
    try:
        return _load_key_cached(str(p.resolve()), st.st_mtime_ns, st.st_size)
    except RsaDecryptError:
        raise
    except ImportError:
        raise


def rsa_decrypt_random_key(private_key_path: str, encrypt_random_key_b64: str) -> bytes:
    """base64 解码后用对应版本私钥按 RSA PKCS#1 v1.5 解出明文 random key 字节。"""
    if not isinstance(private_key_path, str) or not private_key_path:
        raise RsaDecryptError("private_key_not_found")
    try:
        cipher = base64.b64decode(encrypt_random_key_b64, validate=True)
    except Exception:
        raise RsaDecryptError("random_key_bad_base64") from None

    try:
        key = _load_key(private_key_path)
    except RsaDecryptError:
        raise
    except ImportError:
        key = None

    if key is not None:
        from cryptography.hazmat.primitives.asymmetric import padding

        try:
            return key.decrypt(cipher, padding.PKCS1v15())
        except Exception:
            raise RsaDecryptError("private_key_mismatch") from None

    # 回退：openssl pkeyutl（部分精简部署无 cryptography 且本机装有 openssl）
    try:
        proc = subprocess.run(
            [
                "openssl", "pkeyutl", "-decrypt", "-inkey", private_key_path,
                "-pkeyopt", "rsa_padding_mode:pkcs1",
            ],
            input=cipher, capture_output=True, timeout=15,
        )
    except FileNotFoundError:
        raise RsaDecryptError("rsa_backend_unavailable") from None
    except Exception:
        raise RsaDecryptError("rsa_backend_unavailable") from None
    if proc.returncode != 0:
        raise RsaDecryptError("private_key_mismatch")
    return proc.stdout

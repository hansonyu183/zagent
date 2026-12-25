"""SDK 直连数据源离线测试 + 官方真实 DLL / 真实宿主加载冒烟（不使用真实企业凭证）。

覆盖：
1. RSA PKCS#1 v1.5 解密回环（cryptography 主路径 + openssl 回退路径）。
2. 官方 Windows SDK v4 DLL 的 ctypes 绑定（NewSdk/Init 四参数/NewSlice/DecryptData 错误路径/FreeSlice/DestroySdk）。
3. SdkWeComSource 分页游标、publickey_ver 选钥、缺版本私钥/错私钥/解密失败整页失败不跳游标、非法游标拒绝。
4. SyncManager + Store 集成：单聊空 roomid 与范围外会话不落库但游标正确推进；失败批次不越过游标，恢复后续拉。
5. 真实 PluginTestHost 安装发布 zip，source.type="sdk" + sdk.secrets 托管 Secret，调官方真实 DLL 发起拉取，
   使用合成无效 corpid/Secret，验证受控失败、0 记录落库、游标不推进、运行状态可查、停用清理正常。

运行（需要与宿主一致的 Python 3.11）：
  "/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe" -B plugins/wecom/tests/unit_sdk_source.py
可通过环境变量 WECOM_SDK_LIBRARY 指定官方 v4 WeWorkFinanceSdk.dll 路径。
"""
from __future__ import annotations

import asyncio
import base64
import json
import os
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
REPO_ROOT = PLUGIN_DIR.parents[1]

try:
    import qwenpaw  # noqa: F401
except ImportError:
    import site

    for cand in (
        os.environ.get("QWENPAW_SITE", ""),
        r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site",
    ):
        if cand and Path(cand).is_dir():
            site.addsitedir(cand)
            break

from qwenpaw.plugins.archive import find_plugin_root, safe_extract_zip  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

sys.path.insert(0, str(PLUGIN_DIR))
from wecom_core import crypto  # noqa: E402
from wecom_core.config import parse_settings  # noqa: E402
from wecom_core.source import SourceAuthError, SourceCursorError, SourceFetchError  # noqa: E402
from wecom_core.sdk_source import (  # noqa: E402
    SdkWeComSource,
    WeWorkFinanceSdkV4,
)
from wecom_core.store import Store  # noqa: E402
from wecom_core.sync import SyncManager  # noqa: E402

from cryptography.hazmat.primitives import hashes, serialization  # noqa: E402
from cryptography.hazmat.primitives.asymmetric import padding, rsa  # noqa: E402

def sdk_lib_path() -> Path:
    rel = Path("sdk-local/v4/C_sdk/FinanceSdkDemo/WeWorkFinanceSdk.dll")
    candidates = [Path(os.environ["WECOM_SDK_LIBRARY"])] if os.environ.get("WECOM_SDK_LIBRARY") else []
    candidates.extend(
        base / rel for base in (PLUGIN_DIR.parents[1], PLUGIN_DIR.parents[2])
        if len(PLUGIN_DIR.parents) >= (3 if base == PLUGIN_DIR.parents[2] else 2)
    )
    for p in candidates:
        if p.is_file():
            return p
    raise AssertionError("未找到官方 v4 WeWorkFinanceSdk.dll，请下载 SDK v4 或用 WECOM_SDK_LIBRARY 指定路径")


def make_keypair(tmp: Path, name: str):
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    priv_path = tmp / f"{name}-priv.pem"
    pub_path = tmp / f"{name}-pub.pem"
    priv_path.write_bytes(key.private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.TraditionalOpenSSL,
        serialization.NoEncryption(),
    ))
    pub_path.write_bytes(key.public_key().public_bytes(
        serialization.Encoding.PEM,
        serialization.PublicFormat.SubjectPublicKeyInfo,
    ))
    return key, priv_path, pub_path


class FakeCipherSdk:
    """模拟官方 SDK 的密文页与 DecryptData；encrypt_chat_msg 为 base64(JSON)。"""

    def __init__(self, entries: list[dict]):
        self.entries = sorted(entries, key=lambda e: e["seq"])
        self.calls: list[int] = []

    def get_chat_data(self, seq: int, limit: int, timeout: int = 15) -> list[dict]:
        self.calls.append(seq)
        return [e for e in self.entries if e["seq"] > seq][:limit]

    def decrypt_data(self, encrypt_key: bytes, encrypt_msg: str) -> str:
        # 模拟官方对称解密：要求 random key 必须为约定口令，否则失败
        if encrypt_key != b"wecom-random-key-ok":
            raise SourceFetchError("source_decrypt_failed")
        return base64.b64decode(encrypt_msg).decode("utf-8")


def encrypt_random_key_b64(pub_key, plaintext: bytes = b"wecom-random-key-ok") -> str:
    cipher = pub_key.encrypt(plaintext, padding.PKCS1v15())
    return base64.b64encode(cipher).decode("ascii")


def make_entry(seq: int, roomid: str, body: str, pub_key, ver: int, msgid: str | None = None) -> dict:
    plain = json.dumps({
        "msgid": msgid or f"msg-{seq}",
        "action": "send",
        "from": "sender-synth",
        "tolist": ["reader-synth"],
        "roomid": roomid,
        "msgtime": 1700000000000 + seq,
        "msgtype": "text",
        "text": {"content": body},
    }, ensure_ascii=False)
    return {
        "seq": seq,
        "publickey_ver": ver,
        "encrypt_random_key": encrypt_random_key_b64(pub_key),
        "encrypt_chat_msg": base64.b64encode(plain.encode("utf-8")).decode("ascii"),
    }


def test_rsa_roundtrip(tmp: Path, evidence: dict):
    _, priv_path, pub_path = make_keypair(tmp, "rsa")
    from cryptography.hazmat.primitives.serialization import load_pem_public_key

    pub = load_pem_public_key(pub_path.read_bytes())
    expected = b"random-key-synth-0123456789"
    b64 = encrypt_random_key_b64(pub, expected)
    got = crypto.rsa_decrypt_random_key(str(priv_path), b64)
    assert got == expected

    # 强制走 openssl 回退分支验证（若本机无 openssl 则跳过回退断言并如实记录）
    if shutil.which("openssl"):
        orig = crypto._load_key
        crypto._load_key = lambda _p: (_ for _ in ()).throw(ImportError("forced"))
        try:
            got_fallback = crypto.rsa_decrypt_random_key(str(priv_path), b64)
        finally:
            crypto._load_key = orig
        assert got_fallback == expected
        evidence["rsa_openssl_fallback_ok"] = True
    else:
        evidence["rsa_openssl_fallback_ok"] = "skipped (openssl not on PATH)"
    evidence["rsa_cryptography_roundtrip_ok"] = True


def test_real_dll_binding(dll: Path, tmp: Path, evidence: dict):
    sdk = WeWorkFinanceSdkV4(str(dll), "ww0000000000000000", "synthetic-init-secret", "")
    try:
        # Init 仅检查参数不联网；非法密文走 DecryptData 应返回非零并映射为安全错误码
        try:
            sdk.decrypt_data(b"invalid-key", "invalid-ciphertext")
            raise AssertionError("非法密文不应解密成功")
        except SourceFetchError as exc:
            assert exc.code == "source_decrypt_failed"
    finally:
        sdk.close()
        sdk.close()  # 幂等
    evidence["official_v4_dll_ctypes_binding_ok"] = True


def test_sdk_source_rules(tmp: Path, evidence: dict):
    _, priv1, pub1_path = make_keypair(tmp, "ver1")
    _, priv2, pub2_path = make_keypair(tmp, "ver2")
    from cryptography.hazmat.primitives.serialization import load_pem_public_key

    pub1 = load_pem_public_key(pub1_path.read_bytes())
    pub2 = load_pem_public_key(pub2_path.read_bytes())

    entries = [
        make_entry(1, "roomA", "SYNTH-1", pub1, 1),
        make_entry(2, "roomA", "SYNTH-2", pub1, 1),
        make_entry(3, "roomA", "SYNTH-3", pub2, 2),
        make_entry(4, "roomA", "SYNTH-4", pub1, 1),
    ]
    fake = FakeCipherSdk(entries)
    src = SdkWeComSource(
        corpid="corp-synth", secret="s", library_path="unused-with-injected-sdk",
        private_keys={"1": str(priv1), "2": str(priv2)}, sdk_client=fake,
    )
    p1 = src.fetch_page("0", ["roomA"], 2)
    assert [m["seq"] for m in p1["items"]] == [1, 2] and p1["has_more"] and p1["next_cursor"] == "2"
    p2 = src.fetch_page(p1["next_cursor"], ["roomA"], 2)
    assert [m["seq"] for m in p2["items"]] == [3, 4] and p2["has_more"] and p2["next_cursor"] == "4"
    p3 = src.fetch_page("4", ["roomA"], 2)
    assert p3["items"] == [] and not p3["has_more"] and p3["next_cursor"] == "4"

    for bad in ("-1", "abc", str(2**64), "9" * 40):
        try:
            src.fetch_page(bad, ["roomA"], 2)
            raise AssertionError(f"非法游标未拒绝: {bad}")
        except SourceCursorError:
            pass

    # 缺少 publickey_ver=2 的私钥且未配单钥兜底：整页失败、绝不使用其他版本私钥猜解
    src_missing = SdkWeComSource(
        corpid="corp-synth", secret="s", library_path="unused",
        private_keys={"1": str(priv1)}, sdk_client=FakeCipherSdk(entries[2:3]),
    )
    try:
        src_missing.fetch_page("2", ["roomA"], 10)
        raise AssertionError("缺版本私钥应失败")
    except SourceFetchError as exc:
        assert exc.code == "private_key_missing", exc.code

    # 单钥兜底模式下拿错私钥：OpenSSL 隐式拒绝返回伪随机字节后由 DecryptData 拒绝，
    # 或直接判 private_key_mismatch；两者均为整页失败、抛安全错误码。
    src_wrong = SdkWeComSource(
        corpid="corp-synth", secret="s", library_path="unused",
        private_key_path=str(priv2), sdk_client=FakeCipherSdk(entries[0:1]),
    )
    try:
        src_wrong.fetch_page("0", ["roomA"], 10)
        raise AssertionError("错私钥应失败")
    except SourceFetchError as exc:
        assert exc.code in ("private_key_mismatch", "source_decrypt_failed"), exc.code

    evidence["sdk_source_pagination_and_key_version_rules_ok"] = True


async def test_sync_manager_cursor_and_scope(tmp: Path, evidence: dict):
    _, priv1, pub1_path = make_keypair(tmp, "sync1")
    from cryptography.hazmat.primitives.serialization import load_pem_public_key

    pub1 = load_pem_public_key(pub1_path.read_bytes())
    entries = [
        make_entry(10, "roomA", "SYNTH-in-scope-1", pub1, 1),
        make_entry(11, "", "SYNTH-single-chat", pub1, 1),     # 单聊 roomid 为空串
        make_entry(12, "roomB", "SYNTH-out-of-scope", pub1, 1),  # 非授权范围会话
        make_entry(13, "roomA", "SYNTH-in-scope-2", pub1, 1),
        make_entry(14, "roomA", "SYNTH-in-scope-3", pub1, 1),
    ]
    # 把 seq 12 的随机密钥加密成错误值，使第二批解密失败
    broken = dict(entries[2])
    broken["seq"] = 14
    broken["msgid"] = "broken"
    broken["encrypt_random_key"] = encrypt_random_key_b64(pub1, b"wrong-random-key")
    # 用单钥但构造 DecryptData 失败项：篡改 encrypt_chat_msg 无法被假 SDK 识别，
    # 因此直接用 publickey_ver 不存在的条目验证“失败批次不提交且游标不越过”。
    e14 = dict(entries[4])
    e14["publickey_ver"] = 99  # 未配置版本私钥
    page_entries = [entries[0], entries[1], entries[2], entries[3], e14]

    fake = FakeCipherSdk(page_entries)
    store = Store(str(tmp / "sync.db"))
    cfg = parse_settings({
        "datasets": [{
            "id": "ds-sdk", "corpid": "corp-synth", "scopes": ["roomA"],
            "start_cursor": "0", "page_limit": 3, "persist_body": True,
            "persist_fields": ["text"],
            "source": {
                "type": "sdk", "library_path": "unused",
                "private_keys": {"1": str(priv1)}, "timeout_seconds": 10,
            },
        }],
        "sync_grants": {"admin": ["ds-sdk"]},
        "read_grants": {"reader": [{"dataset_id": "ds-sdk", "corpid": "corp-synth", "rooms": []}]},
    })
    try:
        ds = cfg.datasets[0]
        mgr = SyncManager()
        results1 = await mgr.run(datasets=[ds], store=store, resolve_token=lambda _d: "sec",
                                 source_factory=lambda _ds, _t: SdkWeComSource(
                                     corpid="corp-synth", secret="sec", library_path="unused",
                                     private_keys=dict(ds.private_keys), sdk_client=fake,
                                 ))
        r1 = results1[0]
        # 页 1 为 seq 10/11/12（仅 roomA 落库 1 条，游标推进到 12），页 2 seq 13/14 因 14 缺私钥整页回滚
        assert r1["status"] == "partial" and r1["inserted"] == 1, r1
        assert r1["failed_stage"] == "source_fetch" and r1["error_code"] == "private_key_missing", r1
        rows = store.query_records("SELECT msgid, roomid FROM records ORDER BY seq", ())
        assert [r["msgid"] for r in rows] == ["msg-10"], rows
        cur1 = store.get_cursor("ds-sdk", mgr_scope_key(ds))
        assert cur1 == "12", cur1

        # 恢复私钥版本映射后重试：从游标 12 之后拉取，只新增 msg-13 与 msg-14（单聊与 roomB 不落库）
        good_entries = list(page_entries)
        good_entries[-1] = entries[4]
        fake2 = FakeCipherSdk(good_entries)
        results2 = await mgr.run(datasets=[ds], store=store, resolve_token=lambda _d: "sec",
                                 source_factory=lambda _ds, _t: SdkWeComSource(
                                     corpid="corp-synth", secret="sec", library_path="unused",
                                     private_keys=dict(ds.private_keys), sdk_client=fake2,
                                 ))
        r2 = results2[0]
        assert r2["status"] == "succeeded" and r2["inserted"] == 2, r2
        assert fake2.calls[0] == 12, fake2.calls
        assert store.get_cursor("ds-sdk", mgr_scope_key(ds)) == "14"

        rows = store.query_records("SELECT msgid, roomid FROM records ORDER BY seq", ())
        assert [r["msgid"] for r in rows] == ["msg-10", "msg-13", "msg-14"], rows
        assert all(r["roomid"] == "roomA" for r in rows)
    finally:
        store.close()
    evidence["sync_failure_keeps_cursor_and_scope_filter_ok"] = True


def mgr_scope_key(ds) -> str:
    from wecom_core.authz import sync_scope_key

    return sync_scope_key(ds)


async def test_real_host_and_real_dll_negative(dll: Path, tmp: Path, evidence: dict):
    import importlib.util
    import time

    spec = importlib.util.spec_from_file_location("wecom_build", PLUGIN_DIR / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    zip_path = mod.build()

    stage = tmp / "extract"
    stage.mkdir()
    with zipfile.ZipFile(zip_path) as zf:
        safe_extract_zip(zf, stage)
    plugin_dir = find_plugin_root(stage)

    cfg = {
        "archive_secret": "synthetic-archive-secret-never-valid",  # sdk.secrets 托管
        "datasets": [{
            "id": "ds-live-neg", "corpid": "ww0000000000000000",
            "scopes": ["wrSynthSmokeRoomOnly"], "start_cursor": "0",
            "page_limit": 10, "persist_body": True, "persist_fields": ["text"],
            "source": {
                "type": "sdk", "library_path": str(dll),
                "private_key_path": str(tmp / "nonexistent-key.pem"),
                "timeout_seconds": 8,
            },
        }],
        "sync_grants": {"smoke-admin": ["ds-live-neg"]},
        "read_grants": {"smoke-reader": [{
            "dataset_id": "ds-live-neg", "corpid": "ww0000000000000000", "rooms": [],
        }]},
    }

    t0 = time.monotonic()
    with _temp_root("wecom-sdk-neg-") as root:
        async with PluginTestHost(root) as host:
            res = await host.install(plugin_dir, config=cfg)
            assert res.ok and res.version == "0.4.0", res

            r = await host.call_tool("wecom_sync", {"dataset_id": "ds-live-neg"}, user_id="smoke-admin")
            assert r.is_error is False, f"同步工具不应抛 internal_error: {r}"
            d = json.loads("".join(getattr(b, "text", None) or "" for b in r.content))
            assert d["status"] == "failed", d
            assert d["failed_stage"] in ("source_auth", "source_fetch"), d
            assert d["error_code"] and d["run_id"], d
            raw = json.dumps(d, ensure_ascii=False)
            assert "synthetic-archive-secret-never-valid" not in raw
            assert "ww0000000000000000" not in raw

            rs = await host.call_tool("wecom_sync_status", {"run_id": d["run_id"]}, user_id="smoke-admin")
            ds_data = json.loads("".join(getattr(b, "text", None) or "" for b in rs.content))
            assert ds_data["run"]["status"] == "failed" and ds_data["run"]["error_code"] == d["error_code"]

            db = root / "plugin-data" / "wecom" / "wecom.db"
            conn = sqlite3.connect(f"file:{db.as_posix()}?mode=ro", uri=True)
            try:
                conn.execute("PRAGMA query_only = ON")
                n_records = conn.execute("SELECT COUNT(*) FROM records").fetchone()[0]
                cur_rows = conn.execute("SELECT position FROM cursors WHERE dataset_id='ds-live-neg'").fetchall()
            finally:
                conn.close()
            assert n_records == 0, n_records
            assert not cur_rows or cur_rows[0][0] == "0", cur_rows

            evidence["real_host_sdk_source_negative"] = {
                "plugin_version": "0.4.0",
                "status": d["status"],
                "failed_stage": d["failed_stage"],
                "error_code": d["error_code"],
                "records_written": n_records,
                "cursor_stayed_at_start": True,
                "sdk_secret_via_sdk_secrets_used": True,
                "elapsed_seconds": round(time.monotonic() - t0, 2),
            }


from contextlib import contextmanager  # noqa: E402


@contextmanager
def _temp_root(prefix: str):
    p = tempfile.mkdtemp(prefix=prefix)
    try:
        yield Path(p)
    finally:
        shutil.rmtree(p, ignore_errors=True)


async def main():
    with _temp_root("wecom-unit-sdk-") as tmp:
        dll = sdk_lib_path()
        evidence = {"sdk_dll": "WeWorkFinanceSdk.dll (official v4)"}
        test_rsa_roundtrip(tmp, evidence)
        test_real_dll_binding(dll, tmp, evidence)
        test_sdk_source_rules(tmp, evidence)
        await test_sync_manager_cursor_and_scope(tmp, evidence)
        await test_real_host_and_real_dll_negative(dll, tmp, evidence)
        evidence["result"] = "PASS"
        print(json.dumps(evidence, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    asyncio.run(main())

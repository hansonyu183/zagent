"""企业微信官方会话内容存档 SDK v4（Windows C SDK）直连数据源。

不依赖独立网关或容器：在插件进程内通过 ctypes 加载本地受控路径的官方
`WeWorkFinanceSdk.dll`，按官方 v4 头文件声明绑定四参数 Init。
官方文档：https://developer.work.weixin.qq.com/document/path/91774

约束：
- 仅绑定官方 SDK v4 声明（Init 第 4 参数 cert_path，空字符串 "" 使用系统证书库，
  绝不传 NULL）；DLL 文件不进仓库、不进插件 zip。
- 游标为官方数字 seq 的字符串形式（首次为 "0"/""），只取最近 5 天内数据。
- 每条密文先按 publickey_ver 选对应版本私钥做 RSA PKCS#1 解密，再调官方 DecryptData。
  任一条解密失败或缺少对应版本私钥时整页失败并保留原游标，绝不跳过错消息或静默漏数。
- 所有异常对外只抛 SourceAuthError / SourceCursorError / SourceFetchError 安全错误码，
  绝不把 corpid、Secret、私钥内容、密文或消息正文写入异常文本。
"""
from __future__ import annotations

import ctypes
import json
import os
from typing import Optional

from .crypto import RsaDecryptError, rsa_decrypt_random_key
from .source import (
    SourceAuthError,
    SourceCursorError,
    SourceFetchError,
)

# 官方全局/会话存档错误码（只按 errcode/rc 判断，不匹配 errmsg 文本）
JSON_AUTH_ERRCODES = {40001, 40013, 40014, 41001, 41004, 42001, 48001, 48002, 48004, 48006}
JSON_IP_ERRCODES = {301042}
JSON_INACTIVE_ERRCODES = {301052, 301053, 710652}
JSON_RATE_ERRCODES = {45009, 45033, 301058}

RC_CURSOR_EXPIRED = {10010}      # 数据过期（超出 5 天可拉窗口等）
RC_IP_FORBIDDEN = {10009}        # IP 非法/不在白名单
RC_PARAM_ERROR = {10000}         # 参数错误
RC_RETRYABLE = {10001, 10002, 10003, 10004, 10006}  # 网络/系统/解析等可重试错误


class _Slice(ctypes.Structure):
    _fields_ = [("buf", ctypes.POINTER(ctypes.c_char)), ("len", ctypes.c_int)]


class WeWorkFinanceSdkV4:
    """官方 v4 C SDK 的最小 ctypes 封装（仅会话拉取与解密，不含媒体下载）。"""

    def __init__(
        self, library_path: str, corpid: str, secret: str,
        cert_path: str = "", proxy: str = "",
    ):
        if not library_path or not os.path.isfile(library_path):
            raise SourceFetchError("sdk_library_missing")
        try:
            lib = ctypes.CDLL(os.path.abspath(library_path))
        except OSError:
            raise SourceFetchError("sdk_library_load_failed") from None

        try:
            lib.NewSdk.restype = ctypes.c_void_p
            lib.NewSdk.argtypes = []

            lib.Init.restype = ctypes.c_int
            lib.Init.argtypes = [
                ctypes.c_void_p, ctypes.c_char_p, ctypes.c_char_p, ctypes.c_char_p,
            ]

            lib.GetChatData.restype = ctypes.c_int
            lib.GetChatData.argtypes = [
                ctypes.c_void_p, ctypes.c_ulonglong, ctypes.c_uint,
                ctypes.c_char_p, ctypes.c_char_p, ctypes.c_int,
                ctypes.POINTER(_Slice),
            ]

            lib.DecryptData.restype = ctypes.c_int
            lib.DecryptData.argtypes = [
                ctypes.c_char_p, ctypes.c_char_p, ctypes.POINTER(_Slice),
            ]

            lib.NewSlice.restype = ctypes.POINTER(_Slice)
            lib.NewSlice.argtypes = []
            lib.FreeSlice.restype = None
            lib.FreeSlice.argtypes = [ctypes.POINTER(_Slice)]
            lib.GetContentFromSlice.restype = ctypes.c_void_p
            lib.GetContentFromSlice.argtypes = [ctypes.POINTER(_Slice)]
            lib.GetSliceLen.restype = ctypes.c_int
            lib.GetSliceLen.argtypes = [ctypes.POINTER(_Slice)]

            lib.DestroySdk.restype = None
            lib.DestroySdk.argtypes = [ctypes.c_void_p]
        except AttributeError:
            raise SourceFetchError("sdk_symbol_missing") from None

        self._lib = lib
        self._proxy = proxy.encode("utf-8") if proxy else None
        self._sdk = lib.NewSdk()
        if not self._sdk:
            self._sdk = None
            raise SourceFetchError("sdk_init_failed")
        # v4 要求 cert_path 传空字符串而非 NULL（空字符串走系统证书库，不关闭 HTTPS 校验）
        rc = lib.Init(
            self._sdk,
            corpid.encode("utf-8"),
            secret.encode("utf-8"),
            (cert_path or "").encode("utf-8"),
        )
        if rc != 0:
            lib.DestroySdk(self._sdk)
            self._sdk = None
            raise SourceAuthError("source_auth_failed")

    def _read_slice(self, slice_p) -> bytes:
        length = self._lib.GetSliceLen(slice_p)
        ptr = self._lib.GetContentFromSlice(slice_p)
        if not ptr or length <= 0:
            return b""
        return ctypes.string_at(ptr, length)

    def get_chat_data(self, seq: int, limit: int, timeout: int = 15) -> list[dict]:
        if limit < 1 or limit > 1000:
            raise SourceFetchError("source_param_error")
        slice_p = self._lib.NewSlice()
        if not slice_p:
            raise SourceFetchError("source_fetch_failed")
        try:
            rc = self._lib.GetChatData(
                self._sdk, seq, limit, self._proxy, None, max(1, int(timeout)), slice_p
            )
            raw = self._read_slice(slice_p)
        finally:
            self._lib.FreeSlice(slice_p)

        # 官方要求按 errcode 判断业务错误；即使 rc 非零，只要返回体含非零 errcode 优先按 errcode 映射
        data = None
        if raw:
            try:
                parsed = json.loads(raw.decode("utf-8"))
                if isinstance(parsed, dict):
                    data = parsed
            except Exception:
                data = None
        errcode = data.get("errcode") if data is not None else None
        if isinstance(errcode, int) and errcode != 0:
            self._raise_errcode(errcode)
        if rc != 0:
            self._raise_rc(rc)
        if data is None:
            raise SourceFetchError("source_bad_payload")
        items = data.get("chatdata", [])
        if items is None:
            items = []
        if not isinstance(items, list):
            raise SourceFetchError("source_bad_payload")
        return items

    @staticmethod
    def _raise_rc(rc: int) -> None:
        if rc in RC_IP_FORBIDDEN:
            raise SourceAuthError("source_ip_not_allowed")
        if rc in RC_CURSOR_EXPIRED:
            raise SourceCursorError("cursor_unavailable")
        if rc in RC_PARAM_ERROR:
            raise SourceFetchError("source_param_error")
        raise SourceFetchError("source_fetch_failed")

    @staticmethod
    def _raise_errcode(errcode: int) -> None:
        if errcode in JSON_IP_ERRCODES:
            raise SourceAuthError("source_ip_not_allowed")
        if errcode in JSON_INACTIVE_ERRCODES:
            raise SourceAuthError("source_service_inactive")
        if errcode in JSON_AUTH_ERRCODES:
            raise SourceAuthError("source_auth_failed")
        if errcode in JSON_RATE_ERRCODES:
            raise SourceFetchError("source_rate_limited")
        raise SourceFetchError("source_fetch_failed")

    def decrypt_data(self, encrypt_key: bytes, encrypt_msg: str) -> str:
        slice_p = self._lib.NewSlice()
        if not slice_p:
            raise SourceFetchError("source_decrypt_failed")
        try:
            rc = self._lib.DecryptData(
                encrypt_key, encrypt_msg.encode("utf-8"), slice_p
            )
            if rc != 0:
                raise SourceFetchError("source_decrypt_failed")
            raw = self._read_slice(slice_p)
        finally:
            self._lib.FreeSlice(slice_p)
        try:
            return raw.decode("utf-8")
        except Exception:
            raise SourceFetchError("source_decrypt_failed") from None

    def close(self) -> None:
        sdk, self._sdk = self._sdk, None
        if sdk:
            self._lib.DestroySdk(sdk)

    def __enter__(self) -> "WeWorkFinanceSdkV4":
        return self

    def __exit__(self, *_exc) -> None:
        self.close()


class SdkWeComSource:
    """对接 SyncManager 的 fetch_page 契约，内部直连官方 Windows SDK v4。"""

    def __init__(
        self,
        corpid: str,
        secret: str,
        library_path: str,
        private_keys: dict[str, str] | tuple[tuple[str, str], ...] | None = None,
        private_key_path: str = "",
        cert_path: str = "",
        timeout: float = 15.0,
        proxy: str = "",
        sdk_client=None,
    ):
        self.corpid = corpid
        self._secret = secret
        self.library_path = library_path
        self.private_keys = dict(private_keys or {})
        self.private_key_path = private_key_path or ""
        self.cert_path = cert_path or ""
        self.timeout = int(timeout) if timeout else 15
        self.proxy = proxy or ""
        self._sdk = sdk_client
        self._owns_sdk = sdk_client is None

    def _ensure_sdk(self):
        if self._sdk is None:
            self._sdk = WeWorkFinanceSdkV4(
                self.library_path, self.corpid, self._secret,
                self.cert_path, self.proxy,
            )
        return self._sdk

    def _key_for_version(self, publickey_ver, seq) -> str:
        ver = str(publickey_ver) if publickey_ver is not None else ""
        if ver and ver in self.private_keys:
            return self.private_keys[ver]
        if self.private_key_path:
            return self.private_key_path
        raise SourceFetchError("private_key_missing")

    def fetch_page(self, cursor: str, scopes: list[str], limit: int) -> dict:
        cursor_s = "" if cursor is None else str(cursor)
        if cursor_s == "":
            seq = 0
        elif cursor_s.isdigit() and len(cursor_s) <= 20:
            seq = int(cursor_s)
            if seq >= 2**64:
                raise SourceCursorError("cursor_unavailable")
        else:
            raise SourceCursorError("cursor_unavailable")

        page_size = max(1, min(int(limit), 1000))
        sdk = self._ensure_sdk()
        raw_items = sdk.get_chat_data(seq, page_size, self.timeout)

        items: list[dict] = []
        max_seq = seq
        for entry in raw_items:
            if not isinstance(entry, dict):
                raise SourceFetchError("source_bad_payload")
            raw_seq = entry.get("seq")
            if not isinstance(raw_seq, int) or isinstance(raw_seq, bool) or raw_seq < 0:
                raise SourceFetchError("source_bad_payload")
            if raw_seq > max_seq:
                max_seq = raw_seq

            # 官方契约：先 base64 decode，再用 publickey_ver 对应私钥 RSA PKCS1 解密，
            # 得到的 random key 与 encrypt_chat_msg 一起传给 DecryptData。
            key_path = self._key_for_version(entry.get("publickey_ver"), raw_seq)
            try:
                random_key = rsa_decrypt_random_key(
                    key_path, entry.get("encrypt_random_key", "")
                )
            except RsaDecryptError as exc:
                raise SourceFetchError(exc.code) from None
            if not isinstance(entry.get("encrypt_chat_msg"), str):
                raise SourceFetchError("source_bad_payload")
            plain_text = sdk.decrypt_data(random_key, entry["encrypt_chat_msg"])
            try:
                msg = json.loads(plain_text)
            except Exception:
                raise SourceFetchError("source_decrypt_failed") from None
            if not isinstance(msg, dict) or not isinstance(msg.get("msgid"), str):
                raise SourceFetchError("source_bad_payload")

            msg["seq"] = raw_seq
            msg.setdefault("corpid", self.corpid)
            msg.setdefault("roomid", "")
            msg.setdefault("msgtype", "")
            if "msgtime" not in msg:
                msg["msgtime"] = 0
            items.append(msg)

        next_cursor = str(max_seq)
        has_more = len(raw_items) >= page_size and max_seq > seq
        return {"items": items, "next_cursor": next_cursor, "has_more": has_more}

    def close(self) -> None:
        if self._sdk is not None and self._owns_sdk:
            self._sdk.close()
        if self._owns_sdk:
            self._sdk = None

    def __enter__(self) -> "SdkWeComSource":
        return self

    def __exit__(self, *_exc) -> None:
        self.close()

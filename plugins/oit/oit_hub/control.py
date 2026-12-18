import json
import logging
import os
from datetime import datetime, timezone
from threading import RLock
from urllib.parse import urlsplit

import httpx
from cryptography.fernet import Fernet

from .catalog import Catalog, Refused, expand, load, require, validate

log = logging.getLogger("oit.audit")
log.setLevel(logging.INFO)


def now():
    return datetime.now(timezone.utc)


def expiry(value):
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def audit(actor, ledger, operator, action, result):
    log.info(
        "%s",
        json.dumps(
            dict(
                time=now().isoformat(),
                actor=actor,
                ledger=ledger,
                operator=operator,
                action=action,
                result=result,
            )
        ),
    )


def sanitized(value):
    if isinstance(value, list):
        return [sanitized(item) for item in value]
    if isinstance(value, dict):
        return {
            k: sanitized(v)
            for k, v in value.items()
            if not k.lower()
            .replace("_", "")
            .endswith(("token", "secret", "password", "privatekey", "authorization"))
        }
    return value


class RemoteError(Refused):
    def __init__(self, status):
        self.status = status
        super().__init__(
            {
                401: "凭证失效，请联系管理员重新授权",
                403: "当前权限不足",
                404: "记录不存在或不可见",
            }.get(status, "OIT 请求失败")
        )


class Control:
    """One Hub worker serializes grant changes and use, including revocation."""

    def __init__(self, root, contracts, transport=None):
        self.contracts = contracts
        self.transport = transport
        self.lock = RLock()
        self.path = root / "oit.enc"
        key = root / "secrets" / "oit.key"
        if not key.exists() and not self.path.exists():
            with os.fdopen(os.open(key, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "wb") as f:
                f.write(Fernet.generate_key())
        self.cipher = Fernet(key.read_bytes())
        state = (
            json.loads(self.cipher.decrypt(self.path.read_bytes())) if self.path.exists() else {}
        )
        self.config = state.get("config", {})
        self.rows = state.get("rows", [])
        self.sessions = {}
        self.doc = load(contracts, self.config["version"]) if self.config else None

    def save(self):
        raw = json.dumps(dict(config=self.config, rows=self.rows)).encode()
        temp = self.path.with_suffix(".new")
        with temp.open("wb") as f:
            f.write(self.cipher.encrypt(raw))
            f.flush()
            os.fsync(f.fileno())
        temp.replace(self.path)

    def overview(self):
        with self.lock:
            return dict(
                config={k: v for k, v in self.config.items() if k != "secret"},
                bindings=[{k: v for k, v in row.items() if k != "grantToken"} for row in self.rows],
            )

    def configure(self, data):
        url = data["url"].rstrip("/")
        u = urlsplit(url)
        require(
            u.hostname
            and not (u.username or u.password or u.path or u.query or u.fragment or "\\" in url)
            and (u.scheme == "https" or (u.scheme == "http" and u.hostname == "127.0.0.1"))
        )
        ledgers = data["ledgers"]
        require(
            isinstance(ledgers, list)
            and ledgers
            and all(isinstance(x, str) and x.strip() == x and x for x in ledgers)
            and len(set(ledgers)) == len(ledgers)
            and (not data.get("default") or data["default"] in ledgers)
        )
        require(data["client"] and data["secret"])
        if self.rows:
            require(
                url == self.config["url"]
                and self.config["client"] == data["client"]
                and all(r["ledger"] in ledgers for r in self.rows),
                "请先解绑受影响的操作员",
            )
        self.doc = load(self.contracts, data["version"])
        self.config = dict(
            url=url,
            client=data["client"],
            secret=data["secret"],
            version=data["version"],
            ledgers=ledgers,
            default=data.get("default"),
        )
        self.sessions.clear()
        self.save()

    def send(self, ledger, path, session=None, body=None, query=None, method=None):
        headers = {"X-OIT-Ledger": ledger, "X-OIT-Client": "service"}
        if session:
            headers.update(
                {
                    "Authorization": "Bearer " + session["token"],
                    "X-CSRF-Token": session["csrfToken"],
                }
            )
        try:
            with httpx.Client(transport=self.transport, trust_env=False, timeout=10) as client:
                response = client.request(
                    method or ("POST" if body is not None else "GET"),
                    self.config["url"] + "/api/v1" + path,
                    headers=headers,
                    json=body,
                    params=query,
                )
            if not response.is_success:
                raise RemoteError(response.status_code)
            return response.json()
        except (httpx.HTTPError, ValueError):
            raise RemoteError(0) from None

    def grants(self, ledger, session):
        query = {}
        while True:
            page = self.send(ledger, "/_session/grants", session, query=query)
            yield from (
                g
                for g in page["grants"]
                if g["clientId"] == self.config["client"] and g["ledger"] == ledger
            )
            if not page["next"]:
                break
            query = {"after": page["next"]}

    def clear(self, row, status):
        self.sessions.pop((row["user"], row["ledger"]), None)
        row.pop("grantToken", None)
        row.pop("expiresAt", None)
        row["status"] = status

    def accept(self, row, grant, renew=False):
        validate(
            grant,
            expand(
                self.doc["components"]["schemas"]["IssuedGrant"], self.doc["components"]["schemas"]
            ),
        )
        require(
            grant["clientId"] == self.config["client"]
            and grant["operator"]["id"] == row["operator"]
            and grant["ledger"]["id"] == row["ledger"]
            and (not renew or grant["grantId"] == row["grantId"])
        )
        row.update(
            status="active",
            **{k: grant[k] for k in ("grantToken", "grantId", "grantExpiresAt", "expiresAt")},
        )
        self.sessions[row["user"], row["ledger"]] = (grant, Catalog(self.doc, grant))

    def reconcile(self, rows, ledger, session):
        active = {
            g["operatorId"]: g for g in self.grants(ledger, session) if g["status"] == "active"
        }
        for row in rows:
            g = active.get(row["operator"])
            if not g:
                self.clear(row, "failed:not_issued" if row["status"] == "verify" else "revoked")
            elif (
                row.get("grantId") != g["grantId"]
                or not row.get("grantToken")
                or row["grantExpiresAt"] != g["grantExpiresAt"]
            ):
                row.update(grantId=g["grantId"], grantExpiresAt=g["grantExpiresAt"])
                self.clear(
                    row, "revoke_pending" if row["status"] == "revoke_pending" else "reauthorize"
                )
        self.save()

    def batch(self, rows, ledger, session, action, actor):
        issuing = action in ("issue", "retry")
        pending = "verify" if issuing else "revoke_pending"
        for row in rows:
            self.clear(row, pending)
        self.save()
        if issuing:
            payload = dict(
                operatorIds=[r["operator"] for r in rows], clientId=self.config["client"]
            )
            endpoint = "batch-issue"
        else:
            payload = dict(grantIds=[r["grantId"] for r in rows])
            endpoint = "revoke"
        try:
            results = self.send(ledger, "/_session/" + endpoint, session, payload)["results"]
            require(len(results) == len(rows))
            for row, result in zip(rows, results):
                if issuing and result.get("operatorId") == row["operator"]:
                    if "grant" in result:
                        self.accept(row, result["grant"])
                    elif result.get("code") in {
                        "not_found",
                        "disabled",
                        "forbidden",
                        "invalid",
                        "unavailable",
                    }:
                        row["status"] = "failed:" + result["code"]
                elif (
                    not issuing
                    and result.get("grantId") == row["grantId"]
                    and result.get("status") == "revoked"
                ):
                    row["status"] = "revoked"
        except (Refused, ValueError, KeyError, TypeError):
            pass
        self.save()
        unknown = [r for r in rows if r["status"] == pending]
        if unknown:
            try:
                self.reconcile(unknown, ledger, session)
            except Refused:
                pass
        for row in rows:
            audit(actor, ledger, row["operator"], action, row["status"])

    @staticmethod
    def bind_targets(pairs, rows, users):
        require(isinstance(pairs, list) and pairs)
        bindings = {p["user"]: p["operator"] for p in pairs}
        require(
            len(set(bindings.values())) == len(bindings) == len(pairs)
            and bindings.keys() <= users.keys()
            and all(isinstance(o, str) and o.strip() == o and o for o in bindings.values()),
            "绑定对象缺失或重复",
        )
        for row in rows:
            if row["operator"] in bindings.values():
                require(bindings.get(row["user"]) == row["operator"], "操作员已绑定，请先解绑")
        return bindings

    def manage(self, data, actor, users):
        with self.lock:
            action = data["action"]
            if action == "configure":
                self.configure(data)
                return self.overview()
            ledger = data["ledger"]
            require(ledger in self.config["ledgers"])
            session = data["session"]
            require(session["token"] and session["csrfToken"])
            identity = self.send(ledger, "/_session", session)
            require(
                identity["ledger"] == ledger
                and identity["administrator"] is True
                and identity.get("csrfVerified") is True,
                "需要本账套管理员直接登录",
            )
            # Derived sessions cannot list grants, even for an administrator.
            self.send(ledger, "/_session/grants", session, query={"limit": 1})
            if action == "directory":
                return {
                    "people": [
                        {
                            k: p[k]
                            for k in ("operator", "employeeId", "state", "department")
                            if k in p
                        }
                        for p in self.send(ledger, "/_admin/organization", session)["people"]
                    ]
                }
            rows = [r for r in self.rows if r["ledger"] == ledger]
            bindings = {}
            if action == "bind":
                bindings = self.bind_targets(data["pairs"], rows, users)
                targets = [
                    r
                    for r in rows
                    if r["user"] in bindings and bindings[r["user"]] != r["operator"]
                ]
            else:
                selected = data.get("users")
                require(selected is None or isinstance(selected, list))
                targets = [r for r in rows if selected is None or r["user"] in selected]
                require(selected is None or len(targets) == len(selected))
            if action == "check":
                self.reconcile(targets, ledger, session)
                return self.overview()
            if action in ("issue", "retry"):
                batch = [
                    r
                    for r in targets
                    if r["status"] not in ("verify", "revoke_pending")
                    and r["user"] in users
                    and (action != "retry" or r["status"].startswith("failed:"))
                ]
            else:
                require(action in ("bind", "revoke", "unbind"), "未知管理操作")
                uncertain = [r for r in targets if r["status"] == "verify"]
                if uncertain:
                    self.reconcile(uncertain, ledger, session)
                batch = [r for r in targets if r.get("grantId") and r["status"] != "revoked"]
            for start in range(0, len(batch), 50):
                self.batch(batch[start : start + 50], ledger, session, action, actor)
            if action in ("bind", "unbind"):
                for row in targets:
                    if row["status"] != "revoke_pending":
                        self.rows.remove(row)
                        audit(actor, ledger, row["operator"], "unbind", "ok")
                for u, o in bindings.items():
                    if not any(r["ledger"] == ledger and r["user"] == u for r in self.rows):
                        self.rows.append(dict(ledger=ledger, user=u, operator=o, status="bound"))
                        audit(actor, ledger, o, "bind", "ok")
                self.save()
            return self.overview()

    def current(self, row):
        key = row["user"], row["ledger"]
        require(
            row["status"] == "active" and expiry(row["grantExpiresAt"]) > now(),
            "授权不可用，请联系管理员查证或重新授权",
        )
        if key not in self.sessions or expiry(row["expiresAt"]) <= now():
            payload = dict(
                clientId=self.config["client"],
                clientSecret=self.config["secret"],
                grantToken=row["grantToken"],
            )
            self.clear(row, "verify")
            self.save()
            try:
                grant = self.send(row["ledger"], "/_session/renew", body=payload)
                self.accept(row, grant, True)
            except RemoteError as exc:
                if exc.status == 401:
                    row["status"] = "reauthorize"
                raise Refused("续签失败，请联系管理员查证或重新授权") from None
            finally:
                self.save()
                audit(row["user"], row["ledger"], row["operator"], "renew", row["status"])
        return self.sessions[key]

    def tool(self, uid, name, args, *, renew_on_expiry=True):
        with self.lock:
            ledger = args.get("ledger", self.config.get("default"))
            args = {k: v for k, v in args.items() if k != "ledger"}
            require(ledger, "请指定已绑定账套")
            row = next((r for r in self.rows if r["user"] == uid and r["ledger"] == ledger), None)
            require(row, "账套未绑定")
            action = name
            result = "denied"
            try:
                session, catalog = self.current(row)
                if name == "oit_apis":
                    data = catalog.search(args)
                else:
                    require(name == "oit_call")
                    template, path = catalog.resolve(args)
                    method = args["method"].upper()
                    action = method + " " + template
                    try:
                        data = self.send(
                            ledger, path, session, args.get("body"), args.get("query"), method
                        )
                        data = sanitized(data)
                    except RemoteError as exc:
                        if exc.status in (401, 403):
                            self.sessions.pop((uid, ledger), None)
                        if method == "GET" and exc.status == 401 and renew_on_expiry:
                            result = "expired"
                            return self.tool(
                                uid, name, dict(args, ledger=ledger), renew_on_expiry=False
                            )
                        if method != "GET" and (
                            not exc.status or exc.status >= 500 or exc.status in (408, 409)
                        ):
                            result = "unknown"
                            raise Refused("写入结果未知，请先核实，禁止自动重放") from None
                        raise
                result = "ok"
                return data
            finally:
                audit(uid, ledger, row["operator"], action, result)

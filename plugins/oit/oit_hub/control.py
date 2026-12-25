import json
import logging
from contextlib import contextmanager
from datetime import UTC, datetime
from threading import RLock
from urllib.parse import urlsplit

import httpx

from .catalog import Catalog, Refused, load, require, validate
from .vault import Vault

ACTIONS = ("configure", "directory", "bind", "issue", "retry", "check", "revoke", "unbind")

log = logging.getLogger("oit.audit")
log.setLevel(logging.INFO)


def now():
    return datetime.now(UTC)


def expiry(value):
    return datetime.fromisoformat(value)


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
        self.vault = Vault(root)
        state = self.vault.read()
        self.config = state.get("config", {})
        self.config.pop("ledgers", None)
        self.ledgers = {}
        self.rows = state.get("rows", [])
        self.sessions = {}
        self.doc, self.model = {}, None
        if self.config.get("version"):
            try:
                self.doc, self.model = load(contracts, self.config["version"])
            except Refused:
                # Keep the admin page available to pin a new release. Never use a stale contract.
                log.warning("OIT 契约与已保存版本不符，等待管理员重新配置")

    def check_version(self, response, url, model):
        echoed = response.headers.get("X-OIT-Model-Version")
        if echoed and echoed != model:
            if url == self.config.get("url") and model == self.model:
                self.sessions.clear()
                self.ledgers = {}
                self.doc, self.model = {}, None
                self.config["version"] = ""
                self.vault.save(self.config, self.rows)
            raise Refused("OIT 模型版本不符，请联系管理员更新契约")

    def catalogue(self, url, model):
        try:
            with httpx.Client(transport=self.transport, trust_env=False, timeout=10) as client:
                response = client.get(
                    url + "/api/v1/_session/ledgers",
                    headers={"X-OIT-Model-Version": model},
                )
            self.check_version(response, url, model)
            response.raise_for_status()
            rows = response.json()["data"]
            ledgers = {}
            for row in rows:
                if row["available"] is True:
                    key = row["id"]
                    require(isinstance(key, str) and key.strip() == key and key and key not in ledgers)
                    ledgers[key] = row["name"]
            return ledgers
        except (httpx.HTTPError, ValueError, KeyError, TypeError):
            raise Refused("无法获取 OIT 账套，请检查服务与契约版本") from None

    def overview(self, *, refresh=False):
        with self.lock:
            error = None
            if refresh:
                self.ledgers = {}
                if self.model:
                    try:
                        self.ledgers = self.catalogue(self.config["url"], self.model)
                    except Refused as exc:
                        error = str(exc)
            return dict(
                configured=bool(self.doc),
                config={k: v for k, v in self.config.items() if k != "secret"}
                | {"ledgers": list(self.ledgers)},
                ledgerNames=self.ledgers,
                ledgerError=error,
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
        require(all(isinstance(data[k], str) and data[k].strip() for k in ("client", "secret")))
        if self.rows:
            require(
                url == self.config["url"]
                and self.config["client"] == data["client"],
                "请先解绑受影响的操作员",
            )
        doc, model = load(self.contracts, data["version"])
        ledgers = self.catalogue(url, model)
        require(not data.get("default") or data["default"] in ledgers, "默认账套不可用")
        self.doc, self.model, self.ledgers = doc, model, ledgers
        self.config = dict(
            url=url,
            client=data["client"],
            secret=data["secret"],
            version=data["version"],
            default=data.get("default"),
        )
        self.sessions.clear()
        self.vault.save(self.config, self.rows)

    def send(self, ledger, path, session=None, body=None, query=None, method=None):
        require(self.model, "请联系管理员核对 OIT 契约版本")
        headers = {"X-OIT-Ledger": ledger}
        if method:
            headers["X-OIT-Model-Version"] = self.model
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
            self.check_version(response, self.config["url"], self.model)
            if not response.is_success:
                if response.status_code == 409 and method == "POST" and isinstance(body, dict):
                    values = body.get("values")
                    if (
                        body.get("action") == "create"
                        and isinstance(values, dict)
                        and {"unitPriceYuan", "spec", "buckets"} <= values.keys()
                    ):
                        error = response.json()
                        if isinstance(error, dict) and error.get("errorKey") == "conflict":
                            raise Refused(
                                "开单冲突，请核对订单并重新报价、确认规格和价格，禁止自动重放"
                            )
                raise RemoteError(response.status_code)
            return response.json()
        except (httpx.ConnectError, httpx.ConnectTimeout, httpx.PoolTimeout):
            raise RemoteError(-1) from None
        except (httpx.HTTPError, ValueError):
            raise RemoteError(0) from None

    def grants(self, ledger, session):
        query: dict[str, str] = {}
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
        validate(grant, self.doc["components"]["schemas"]["IssuedGrant"])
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
                # Renewal preserves the ID and can preserve the second-resolution expiry.
                row["status"] == "verify"
                or row.get("grantId") != g["grantId"]
                or not row.get("grantToken")
                or row["grantExpiresAt"] != g["grantExpiresAt"]
            ):
                row.update(grantId=g["grantId"], grantExpiresAt=g["grantExpiresAt"])
                self.clear(
                    row, "revoke_pending" if row["status"] == "revoke_pending" else "reauthorize"
                )
        self.vault.save(self.config, self.rows)

    def batch(self, rows, ledger, session, action, actor):
        issuing = action in ("issue", "retry")
        pending = "verify" if issuing else "revoke_pending"
        for row in rows:
            self.clear(row, pending)
        self.vault.save(self.config, self.rows)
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
        self.vault.save(self.config, self.rows)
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
            require(action in ACTIONS, "未知管理操作")
            if action == "configure":
                self.configure(data)
                return self.overview()
            ledger = data["ledger"]
            require(self.model, "请联系管理员核对 OIT 契约版本")
            self.ledgers = self.catalogue(self.config["url"], self.model)
            require(ledger in self.ledgers, "账套不可用，请刷新目录")
            session = data["session"]
            require(session["token"] and session["csrfToken"], "请填写当前账套的管理员 Bearer 和 CSRF")
            identity = self.send(ledger, "/_session", session)
            require(
                identity["ledger"] == ledger
                and identity["administrator"] is True
                and identity.get("csrfVerified") is True,
                "需要本账套管理员直接登录",
            )
            # Derived sessions cannot list grants, even for an administrator.
            if action != "check":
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
                for row in targets:
                    audit(actor, ledger, row["operator"], action, row["status"])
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
                self.vault.save(self.config, self.rows)
            return self.overview()

    @staticmethod
    def require_active(row):
        require(
            row["status"] == "active" and expiry(row["grantExpiresAt"]) > now(),
            "授权不可用，请联系管理员查证或重新授权",
        )

    def current(self, row):
        self.require_active(row)
        key = row["user"], row["ledger"]
        if key not in self.sessions or expiry(row["expiresAt"]) <= now():
            payload = dict(
                clientId=self.config["client"],
                clientSecret=self.config["secret"],
                grantToken=row["grantToken"],
            )
            row["status"] = "verify"
            outcome = "verify"
            self.sessions.pop(key, None)
            self.vault.save(self.config, self.rows)
            try:
                grant = self.send(row["ledger"], "/_session/renew", body=payload)
                self.accept(row, grant, True)
                outcome = "ok"
            except RemoteError as exc:
                if exc.status == -1:
                    row["status"] = "active"
                    outcome = "not_sent"
                    raise Refused("未连接到 OIT，请稍后重试") from None
                if exc.status == 401:
                    self.clear(row, "reauthorize")
                    outcome = "reauthorize"
                raise Refused("续签失败，请联系管理员查证或重新授权") from None
            finally:
                self.vault.save(self.config, self.rows)
                audit(row["user"], row["ledger"], row["operator"], "renew", outcome)
        return self.sessions[key]

    @contextmanager
    def chat_scope(self, uid, ledger, operator, owner, directory_session):
        """Hold the same authorization lock through verification and tool dispatch."""
        with self.lock:
            rows = [r for r in self.rows if r["user"] == uid and r["ledger"] == ledger]
            require(len(rows) == 1 and rows[0]["operator"] == operator)
            self.require_active(rows[0])
            main, session = directory_session()
            directory = self.send(main, "/_admin/chat/bindings", session, method="GET")
            matches = [
                p for p in directory["data"]["bindings"]
                if p["ledgerId"] == ledger and p["operatorId"] == operator
            ]
            require(len(matches) == 1 and matches[0]["state"] == "active"
                    and matches[0]["chatUserId"] == owner)
            yield

    def tool(self, uid, name, args, *, renew_on_expiry=True):
        with self.lock:
            require(self.doc, "请联系管理员核对 OIT 契约版本")
            ledger = args.get("ledger", self.config.get("default"))
            args = {k: v for k, v in args.items() if k != "ledger"}
            row = next((r for r in self.rows if r["user"] == uid and r["ledger"] == ledger), None)
            if not row:
                audit(
                    uid,
                    ledger if ledger in self.ledgers else None,
                    None,
                    name,
                    "unbound",
                )
                raise Refused("账套未绑定" if ledger else "请指定已绑定账套")
            action = name
            result = "denied"
            try:
                session, catalog = self.current(row)
                if name == "oit_apis":
                    data = catalog.search(args)
                else:
                    template, path, readonly = catalog.resolve(args)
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
                        if readonly and exc.status == 401 and renew_on_expiry:
                            result = "expired"
                            return self.tool(
                                uid, name, dict(args, ledger=ledger), renew_on_expiry=False
                            )
                        if not readonly and (
                            not exc.status or exc.status >= 500 or exc.status in (408, 409)
                        ):
                            result = "unknown"
                            raise Refused("写入结果未知，请先核实，禁止自动重放") from None
                        raise
                result = "ok"
                return data
            finally:
                audit(uid, ledger, row["operator"], action, result)

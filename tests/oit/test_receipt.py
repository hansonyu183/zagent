"""#35 and #45. Live tests require the disposable za35 ledger in docs/research/oit-go.md."""
import hashlib
import http.client
import json
import os
import subprocess
import sys
import unittest
from decimal import Decimal
from pathlib import Path
from urllib.parse import urlencode

AB = "/sup/v_ab"
DAY = "20260102"
LIST = f"{AB}?from={DAY}&to={DAY}"
SUPPLIER = "S1"


def mysql_rows(sql):
    output = subprocess.check_output(
        ["mysql", "--defaults-file=" + os.environ["ZA35_MY_CNF"], "-NB", "za35"],
        input=sql, text=True, timeout=15,
    )
    return [row.split("\t") for row in output.splitlines()]


def database_lines():
    # Independent acceptance client. Never use the DB to discover API candidates.
    sql = """
        SELECT v.voucher_no, i.item_id, i.inp_num, i.tax_amount
        FROM ebs_v v JOIN ebs_vr h USING (voucher_id)
        JOIN ebs_vr_item i USING (voucher_id)
        WHERE v.voucher_type='AB' AND h.eba_id='S1' AND v.voucher_date='20260102'
        ORDER BY v.voucher_no, i.item_id
    """
    return [(no, int(item), Decimal(qty), Decimal(amount))
            for no, item, qty, amount in mysql_rows(sql)]


@unittest.skipUnless(os.environ.get("ZA45_CONTRACTS"), "requires published oit-go contracts")
class ReceiptContract(unittest.TestCase):
    """Offline evidence requirements only. No login, submission or retry."""

    def test_aa_workflow(self):
        directory = Path(os.environ["ZA45_CONTRACTS"])
        manifest = json.loads((directory / "manifest.json").read_bytes())
        name = "service.openapi.json"
        raw = (directory / name).read_bytes()
        self.assertEqual(hashlib.sha256(raw).hexdigest(), manifest["sha256"][name])
        service = json.loads(raw)

        def operation(method, suffix):
            return service["paths"]["/api/v1" + AB + suffix][method]

        def response(op):
            return op["responses"]["200"]["content"]["application/json"]["schema"]["$ref"]

        by_number = response(operation("get", "/by-number/{number}"))
        posting = response(operation("get", "/{id}/posting"))
        self.assertEqual(by_number, "#/components/schemas/Receipt")
        self.assertEqual(posting, "#/components/schemas/PostingResult")
        schemas = service["components"]["schemas"]
        receipt = schemas["Receipt"]
        self.assertLessEqual({"id", "number", "date", "state", "supplier", "warehouse",
                              "currency", "nativeAmount", "lines"}, set(receipt["required"]))
        line = receipt["properties"]["lines"]["items"]
        self.assertLessEqual({"id", "sourceVoucherId", "sourceItemId", "product", "quantity",
                              "unit", "nativeTaxPrice", "nativeTaxAmount"}, set(line["required"]))
        result = schemas["PostingResult"]
        self.assertLessEqual({"receipt", "revision"}, set(result["required"]))
        self.assertEqual(result["properties"]["receipt"], receipt)

        self.assertEqual(result["properties"]["revision"]["type"], "string")
        for method, suffix, fields, readback, actions in [
            ("post", "", {"number", "date", "sourceNumber", "sourceItemId", "quantity"}, by_number, "ABSTU"),
            ("put", "/{id}", {"baseline", "quantity"}, posting, "A"),
            ("post", "/{id}/send", {"baseline"}, posting, "A"),
            ("post", "/{id}/withdraw", {"baseline"}, posting, "A"),
            ("post", "/{id}/approve", {"baseline"}, posting, "ABSTUC"),
            ("post", "/{id}/unapprove", {"baseline"}, posting, "ABSTUD"),
        ]:
            with self.subTest(method=method, suffix=suffix):
                op = operation(method, suffix)
                self.assertEqual(op["x-mapping"], "unmapped")
                self.assertEqual(op["security"], [{"bearer": []}])
                headers = {p["name"]: p["schema"] for p in op["parameters"]
                           if p["in"] == "header" and p["required"]}
                self.assertEqual(headers["X-OIT-Client"]["enum"], ["service"])
                self.assertIn("X-OIT-Ledger", headers)
                self.assertIn("X-CSRF-Token", headers)
                body = op["requestBody"]["content"]["application/json"]["schema"]
                self.assertEqual(set(body["required"]), fields)
                if "baseline" in fields:
                    self.assertEqual(body["properties"]["baseline"]["pattern"], "^[0-9a-fA-F]{64}$")
                    self.assertFalse(body["additionalProperties"])
                self.assertEqual(response(op), readback)
                permissions = op["x-online-permissions"]
                self.assertEqual(permissions["requiredActions"], {"AA": "A", "AB": actions})
                if suffix in ("/{id}", "/{id}/send", "/{id}/withdraw"):
                    self.assertEqual(permissions["anyOfActions"], {"AB": "BU"})

    def check_mode_b(self, initial, steps):
        # Compare evidence, never calculate a server revision or send a request.
        current = initial
        self.assertRegex(current["revision"], r"^[0-9a-fA-F]{64}\Z")
        seen = {current["revision"]}
        for action, body, result, log in steps:
            before, after, expected_log = {
                "send": ("A", "F", "J"),
                "withdraw": ("F", "A", "K"),
            }[action]
            self.assertEqual(current["receipt"]["state"], before)
            self.assertEqual(body, {"baseline": current["revision"]})
            self.assertEqual(result["receipt"], dict(current["receipt"], state=after))
            self.assertEqual(log, expected_log)
            self.assertRegex(result["revision"], r"^[0-9a-fA-F]{64}\Z")
            self.assertNotIn(result["revision"], seen)
            seen.add(result["revision"])
            current = result

    def test_mode_b_evidence(self):
        # Synthetic observations only, including return to the same state.
        def snapshot(state, digit):
            return {"receipt": {"id": 22, "number": "AB-22", "state": state},
                    "revision": digit * 64}

        draft, sent, withdrawn, resent = (snapshot("A", "B"), snapshot("F", "c"),
                                          snapshot("A", "D"), snapshot("F", "e"))
        steps = [("send", {"baseline": draft["revision"]}, sent, "J"),
                 ("withdraw", {"baseline": sent["revision"]}, withdrawn, "K")]
        self.check_mode_b(draft, steps + [("send", {"baseline": withdrawn["revision"]}, resent, "J")])
        with self.assertRaises(AssertionError):
            self.check_mode_b(draft, steps + [("send", {"baseline": draft["revision"]}, resent, "J")])
        with self.assertRaises(AssertionError):
            self.check_mode_b(draft, [steps[0], ("withdraw", steps[1][1], draft, "K")])


ITEM_FIELDS = ("item_id", "res_id", "inp_num", "std_num", "tax_amount", "total_amount",
               "ref_voucher_type", "ref_voucher_id", "ref_voucher_no", "ref_item_id")


class Receipt(unittest.TestCase):
    port = int(os.environ.get("ZA45_BROWSER_PORT", "35319"))

    def request(self, path, token=None, *, web=False, body=None, status=200):
        headers = {"X-OIT-Ledger": "za35", "Content-Type": "application/json"}
        if web:
            headers["X-OIT-Model-Version"] = "oit-application-model-27"
        else:
            headers["X-OIT-Client"] = "service"
        if token:
            headers["Authorization"] = "Bearer " + token
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=10)
        try:
            conn.request("POST" if body else "GET", "/api/v1" + path,
                         json.dumps(body) if body else None, headers)
            response = conn.getresponse()
            self.assertEqual(response.status, status, path)
            data = json.load(response)
        finally:
            conn.close()
        if status != 200:
            self.assert_denied(data, status, web)
            return
        return data["data"] if web else data

    def assert_denied(self, data, status, web):
        key, message = {400: ("invalid_input", "请求参数无效。"),
                        404: ("not_found", "没有找到对应记录。"),
                        401: ("unauthenticated", "登录凭据或会话无效。"),
                        403: ("forbidden", "当前操作员没有所需权限。")}[status]
        expected = {"code": key, "message": message}
        if web:
            data.pop("requestId")
            expected.update(code=status, errorKey=key, data=None)
        self.assertEqual(data, expected)

    def browser_login(self, operator):
        password = os.environ["ZA35_PASSWORD"]
        session = self.request("/_session/signin", web=True, body={
            "ledgerId": "za35", "identifier": operator, "password": password})
        self.assertEqual(session["ledger"]["id"], "za35")
        self.assertEqual(session["operator"]["id"], operator)
        self.assertEqual(session["routes"]["voucher:AB"], AB.lstrip("/"))
        self.assertFalse(session["permissions"]["administrator"])
        return session

    def login(self, operator):
        session = self.browser_login(operator)
        password = os.environ["ZA35_PASSWORD"]
        service = self.request("/_session/signin", body={"operator": operator, "password": password})
        self.assertEqual(self.request("/_session", service["token"]),
                         {"ledger": "za35", "operator": operator, "administrator": False})
        return session["token"], service["token"]

    def test_supplier_day(self):
        web_token, service_token = self.login("reader")
        page = self.request(LIST, web_token, web=True)
        self.assertIsNone(page["next"])
        self.assertCountEqual([row["number"] for row in page["rows"]], ["AB-11", "AB-12"])
        lines = []
        for row in page["rows"]:
            detail = self.request(AB + "/" + row["id"], web_token, web=True)
            head, material, items = [s["rows"] for s in detail["sections"][:3]]
            self.assertEqual(head[0]["voucher_date"], DAY)
            self.assertEqual(head[0]["voucher_no"], row["number"])
            if material[0]["eba_id"] != SUPPLIER:
                continue
            lines.extend((row["number"], int(i["item_id"]), Decimal(i["inp_num"]),
                          Decimal(i["tax_amount"])) for i in items)

        check = self.request(AB + "/by-number/AB-11", service_token)
        self.assertEqual((check["supplier"], check["date"]), (SUPPLIER, DAY))
        independent = [(check["number"], i["id"], Decimal(i["quantity"]),
                        Decimal(i["nativeTaxAmount"])) for i in check["lines"]]
        stored = database_lines()
        self.assertEqual(stored, [("AB-11", 1, Decimal("1.25"), Decimal("4.25")),
                                  ("AB-11", 2, Decimal("2"), Decimal("10"))])
        self.assertCountEqual(lines, stored)
        self.assertCountEqual(independent, stored)
        self.assertEqual(Decimal(check["nativeAmount"]), sum(line[3] for line in stored))

    def supplier_lines(self, session, supplier, start, end):
        path = "/" + session["routes"]["voucher:AB"]
        token = session["token"]
        query = {"from": start, "to": end, "pageSize": 2}
        lines, pages = [], []
        previous = None
        while True:
            page = self.request(path + "?" + urlencode(query), token, web=True)
            pages.append([r["id"] for r in page["rows"]])
            for row in page["rows"]:
                voucher = row["id"]
                if previous is not None:
                    self.assertLess(int(voucher), int(previous))
                previous = voucher
                detail = self.request(path + "/" + voucher, token, web=True)
                self.assertEqual((detail["type"], detail["id"]), ("AB", voucher))
                sections = {s["title"]: s["rows"] for s in detail["sections"]}
                head, = sections["通用头（原值）"]
                material, = sections["物资头（金额为存储值）"]
                self.assertEqual((head["voucher_type"], head["voucher_id"], material["voucher_id"]),
                                 ("AB", voucher, voucher))
                self.assertEqual((head["voucher_no"], head["voucher_date"], head["state"]),
                                 (row["number"], row["date"], row["state"]))
                self.assertTrue(start <= head["voucher_date"] <= end)
                self.assertEqual(material["eba_type"], "B")
                self.assertTrue((material["eba_id"] or "").strip())
                if material["eba_id"] != supplier:
                    continue
                for item in sections["物资主子项（数量及金额为存储值）"]:
                    lines.append((voucher, row["number"], row["date"], row["state"], material["eba_id"],
                                  *(item[k] for k in ITEM_FIELDS)))
            if page["next"] is None:
                return pages, lines
            self.assertTrue(page["rows"])
            self.assertEqual(page["next"], previous)
            query["before"] = page["next"]

    @unittest.skipUnless(os.environ.get("ZA45_BROWSER_PORT"), "requires online_ab.sql")
    def test_browser_receipts(self):
        session = self.browser_login("reader")
        pages, lines = self.supplier_lines(session, "S1", "20260201", "20260203")
        self.assertEqual(pages, [["23", "22"], ["21"]])
        if os.environ.get("ZA43_FREEHAND"):
            receipts = json.load(sys.stdin)
            self.assertEqual([d["ID"] for d in receipts], ["23", "21"])
            actual = [(d["ID"], d["Number"], d["Date"], d["State"], d["Supplier"],
                       *(item[k] for k in ITEM_FIELDS)) for d in receipts for item in d["Items"]]
            self.assertEqual(actual, lines)
        # Independent SQL for this fixture's reader-only creator scope. Do not
        # follow AA references or use database results to construct API calls.
        stored = mysql_rows("""
            SELECT v.voucher_id,v.voucher_no,v.voucher_date,v.state,h.eba_id,
                   i.item_id,i.res_id,i.inp_num,i.std_num,i.tax_amount,i.total_amount,
                   i.ref_voucher_type,NULLIF(i.ref_voucher_id,0),i.ref_voucher_no,i.ref_item_id
            FROM ebs_v v JOIN ebs_vr h USING(voucher_id) JOIN ebs_vr_item i USING(voucher_id)
            WHERE v.voucher_type='AB' AND v.create_user_id='reader'
              AND v.voucher_date BETWEEN '20260201' AND '20260203'
              AND h.eba_type='B' AND h.eba_id='S1'
            ORDER BY v.voucher_id DESC,i.item_id
        """)
        self.assertEqual(len(stored), 3)
        self.assertEqual(lines, [tuple(None if v == "NULL" else v for v in r) for r in stored])
        path = "/" + session["routes"]["voucher:AB"]
        self.request(path + "?supplierId=S1", session["token"], web=True, status=400)
        self.request(path + "/24", session["token"], web=True, status=404)

    def denied(self, web_token, service_token, status):
        self.request(LIST, web_token, web=True, status=status)
        self.request(AB + "/11", web_token, web=True, status=status)
        self.request(AB + "/by-number/AB-11", service_token, status=status)

    def test_anonymous(self):
        self.denied(None, None, 401)

    def test_missing_grant(self):
        self.denied(*self.login("denied"), 403)


if __name__ == "__main__":
    unittest.main()

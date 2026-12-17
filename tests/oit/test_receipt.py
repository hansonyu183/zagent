"""#29 P0 / #35. Run only against the disposable za35 ledger in sample.sql."""
import http.client
import json
import os
import subprocess
import unittest
from decimal import Decimal

AB = "/sup/v_ab"
DAY = "20260102"
LIST = f"{AB}?from={DAY}&to={DAY}"
SUPPLIER = "S1"


def database_lines():
    # Independent acceptance client. Never use the DB to discover API candidates.
    sql = """
        SELECT v.voucher_no, i.item_id, i.inp_num, i.tax_amount
        FROM ebs_v v JOIN ebs_vr h USING (voucher_id)
        JOIN ebs_vr_item i USING (voucher_id)
        WHERE v.voucher_type='AB' AND h.eba_id='S1' AND v.voucher_date='20260102'
        ORDER BY v.voucher_no, i.item_id
    """
    output = subprocess.check_output(
        ["mysql", "--defaults-file=" + os.environ["ZA35_MY_CNF"], "-NB", "za35"],
        input=sql, text=True, timeout=15,
    )
    return [(no, int(item), Decimal(qty), Decimal(amount))
            for no, item, qty, amount in (row.split("\t") for row in output.splitlines())]


class Receipt(unittest.TestCase):
    def request(self, path, token=None, *, web=False, body=None, status=200):
        headers = {"X-OIT-Ledger": "za35", "Content-Type": "application/json"}
        if web:
            headers["X-OIT-Model-Version"] = "oit-application-model-27"
        else:
            headers["X-OIT-Client"] = "service"
        if token:
            headers["Authorization"] = "Bearer " + token
        conn = http.client.HTTPConnection("127.0.0.1", 35319, timeout=10)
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
        key, message = {401: ("unauthenticated", "登录凭据或会话无效。"),
                        403: ("forbidden", "当前操作员没有所需权限。")}[status]
        expected = {"code": key, "message": message}
        if web:
            data.pop("requestId")
            expected.update(code=status, errorKey=key, data=None)
        self.assertEqual(data, expected)

    def login(self, operator):
        password = os.environ["ZA35_PASSWORD"]
        session = self.request("/_session/signin", web=True, body={
            "ledgerId": "za35", "identifier": operator, "password": password})
        self.assertEqual(session["ledger"]["id"], "za35")
        self.assertEqual(session["operator"]["id"], operator)
        self.assertEqual(session["routes"]["voucher:AB"], AB.lstrip("/"))
        self.assertFalse(session["permissions"]["administrator"])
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

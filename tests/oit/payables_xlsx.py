"""#45 local workbook acceptance. Only API results are inputs to the writer."""

import json
import os
import subprocess
import sys
from decimal import Decimal
from hashlib import sha256
from pathlib import Path

import openpyxl
import xlsxwriter


def write(target, ledger, route, views):
    # No alternate location, overwrite or on-disk worksheet staging.
    with target.open("xb") as dest, xlsxwriter.Workbook(dest, {"in_memory": True}) as book:
        header = book.add_format({"bold": True, "font_color": "white", "bg_color": "#164C5B"})
        money = book.add_format({"num_format": "#,##0.00;[Red](#,##0.00);0.00"})
        for cutoff, parties, bills in views:
            sheet = book.add_worksheet("截至" + cutoff if cutoff else "当前未结")
            sheet.set_column("A:E", 20)
            sheet.freeze_panes(6, 1)
            sheet.write_row(0, 0, ["账套", "类别", "截止日", "范围", "币种"], header)
            sheet.write_row(1, 0, [ledger, "C / DX", cutoff or "当前", "可见供应商未结", "未提供，不折算"])
            for i, path in enumerate(["books/parties/read", "books/bills/read", "C/open"], 2):
                sheet.write(i, 0, route + path)

            def table(row, label, records):
                sheet.write_row(row, 0, ["供应商", label, "金额", "已核销", "未结余额"], header)
                for record in records:
                    row += 1
                    sheet.write_row(row, 0, record[:2])
                    sheet.write_row(row, 2, record[2:], money)
                return row + 1

            total = table(5, "笔数", parties)
            sheet.write(total, 0, "样本分组合计", header)
            sheet.write(total, 1, sum(p[1] for p in parties))
            sheet.write_row(total, 2, [sum(p[i] for p in parties) for i in range(2, 5)], money)
            table(total + 1, "账单 ID", bills)


def sql_rows(cutoff):
    # Independent oracle for #72's finance operator (department B).
    sql = """
        WITH later AS (
            SELECT bill_id, sum(amount) FILTER (WHERE bill_oper_type='A') added,
                   sum(amount) FILTER (WHERE bill_oper_type='B') paid
            FROM isolated.ebm_io
            WHERE :'through' <> '' AND create_voucher_date > :'through'
            GROUP BY bill_id
        ), scoped AS (
            SELECT eba_id, bill_id, amount - coalesce(added,0) gross,
                   finish_amount - coalesce(paid,0) settled
            FROM isolated.ebm_bill LEFT JOIN later USING (bill_id)
            WHERE bill_type='C' AND 'B'=ANY(string_to_array(dept_id,','))
              AND (:'through'='' OR voucher_date <= :'through')
        )
        SELECT eba_id, bill_id, count(*), round(sum(gross),2), round(sum(settled),2),
               round(sum(gross-settled),2)
        FROM scoped WHERE gross <> settled
        GROUP BY GROUPING SETS ((eba_id), (eba_id,bill_id), ())
        ORDER BY bill_id NULLS FIRST, eba_id
    """
    output = subprocess.check_output(["psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-v", "through="+cutoff],
                                     input=sql, text=True)
    parties, bills = [], []
    for line in output.splitlines():
        party, bill, count, *values = line.split("|")
        (bills if bill else parties).append((party or "样本分组合计", int(bill or count), *map(Decimal, values)))
    assert len(parties) == 4 and len(bills) == 29
    return parties, bills


def api_rows(records, key):
    return [(r["PartyID"], r[key], Decimal(r["Amount"]), Decimal(r["Settled"]), Decimal(r["Balance"]))
            for r in records]


def excel_rows(rows):
    return [(party, key, *(Decimal(str(n)) for n in values)) for party, key, *values in rows]


def check(ledger, route, root, mode):
    views = [(v["Through"], api_rows(v["Parties"], "Count"), api_rows(v["Bills"], "BillID"))
             for v in json.load(sys.stdin)]
    os.chdir(root)
    target = Path("finance.xlsx")
    write(target, ledger, route, views)
    with target.open("rb") as source:
        book = openpyxl.load_workbook(source, read_only=True)
        try:
            assert book.sheetnames == ["当前未结", "截至20261216"]
            for sheet, (cutoff, parties, bills) in zip(book, views, strict=True):
                expected, details = sql_rows(cutoff)
                assert parties == expected[:-1] and bills == details
                rows = list(sheet.values)
                assert rows[1] == ("east", "C / DX", cutoff or "当前", "可见供应商未结", "未提供，不折算")
                assert [r[0] for r in rows[2:5]] == [
                    "/api/v1/ebm/ebm_rep.pay/books/parties/read",
                    "/api/v1/ebm/ebm_rep.pay/books/bills/read",
                    "/api/v1/ebm/ebm_rep.pay/C/open"]
                end = 6 + len(expected)
                assert excel_rows(rows[6:end]) == expected
                assert excel_rows(rows[end+1:]) == details
                print(cutoff or "current", "API/SQL/XLSX verified", *expected)
        finally:
            book.close()
    if mode == "--summary":
        return

    # A separate request has a different, unwritable destination. The current
    # directory remains writable and the earlier workbook must not be reused.
    before = sha256(target.read_bytes()).digest()
    blocked = Path("read-only")
    blocked.mkdir(mode=0o500)
    denied = blocked / "sample.xlsx"
    try:
        write(denied, ledger, route, views)
    except PermissionError as error:
        assert error.filename == str(denied)
    else:
        raise AssertionError("read-only destination accepted")
    assert set(Path(".").rglob("*")) == {blocked, target}
    assert sha256(target.read_bytes()).digest() == before
    print("xlsx and sources verified; denied request left only the unchanged original workbook")


if __name__ == "__main__":
    directory = Path(sys.argv[3]) / "outputs"
    directory.mkdir()
    check(sys.argv[1], sys.argv[2], directory, sys.argv[4])

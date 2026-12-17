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


def write(target, ledger, route, bills):
    # No alternate location, overwrite or on-disk worksheet staging.
    with target.open("xb") as dest, xlsxwriter.Workbook(dest, {"in_memory": True}) as book:
        sheet = book.add_worksheet("C 类当前未结样本")
        header = book.add_format({"bold": True, "font_color": "white", "bg_color": "#164C5B"})
        money = book.add_format({"num_format": "#,##0.00;[Red](#,##0.00);0.00"})
        sheet.set_column("A:C", 17)
        sheet.set_column("D:D", 38)
        sheet.freeze_panes(5, 1)
        sheet.write_row(0, 0, ["账套", "类别", "可见未结笔数", "来源接口"], header)
        sheet.write_row(1, 0, [ledger, "C", len(bills), route])
        sheet.write_row(4, 0, ["账单 ID", "金额", "已核销", "未结余额"], header)
        for row, bill in enumerate(bills, 5):
            sheet.write_number(row, 0, bill[0])
            sheet.write_row(row, 1, bill[1:], money)
        sheet.write(2, 0, "样本合计", header)
        sheet.write_row(2, 1, [sum(col) for col in zip(*(b[1:] for b in bills))], money)


def sql_rows():
    # Independent oracle for #72's finance operator (department B).
    sql = """
        SELECT bill_id, amount, finish_amount, amount - finish_amount,
               sum(amount) OVER (), sum(finish_amount) OVER (),
               sum(amount - finish_amount) OVER ()
        FROM isolated.ebm_bill
        WHERE bill_type = 'C' AND amount <> finish_amount
          AND 'B' = ANY(string_to_array(dept_id, ','))
        ORDER BY bill_id
    """
    output = subprocess.check_output(["psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-c", sql], text=True)
    rows = [line.split("|") for line in output.splitlines()]
    assert len(rows) == 29
    return [(int(r[0]), *map(Decimal, r[1:4])) for r in rows], tuple(map(Decimal, rows[0][4:]))


def check(ledger, route, root):
    bills = [(b["BillID"], Decimal(b["Amount"]), Decimal(b["Settled"]), Decimal(b["Balance"]))
             for b in json.load(sys.stdin)]
    os.chdir(root)
    target = Path("finance.xlsx")
    write(target, ledger, route, bills)
    expected, sql_totals = sql_rows()
    assert bills == expected
    with target.open("rb") as source:
        book = openpyxl.load_workbook(source, read_only=True)
        try:
            rows = list(book.active.values)
        finally:
            book.close()
    assert rows[1] == ("east", "C", len(expected), "/api/v1/ebm/ebm_rep.pay/C/open")
    assert [(row[0], *(Decimal(str(n)) for n in row[1:])) for row in rows[5:]] == expected
    totals = tuple(Decimal(str(n)) for n in rows[2][1:])
    assert totals == sql_totals
    print("C/open sample", len(expected), "rows; amount, settled, balance:", *(f"{n:.2f}" for n in totals))

    # A separate request has a different, unwritable destination. The current
    # directory remains writable and the earlier workbook must not be reused.
    before = sha256(target.read_bytes()).digest()
    blocked = Path("read-only")
    blocked.mkdir(mode=0o500)
    denied = blocked / "sample.xlsx"
    try:
        write(denied, ledger, route, bills)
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
    check(sys.argv[1], sys.argv[2], directory)

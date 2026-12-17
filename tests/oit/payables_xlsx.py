"""Read the sandbox workbook independently of the Agent and its writer."""

import io
import subprocess
import sys
from decimal import Decimal

import openpyxl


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
        (bills if bill else parties).append((party or "分组显示值合计", int(bill or count), *map(Decimal, values)))
    assert len(parties) == 4 and len(bills) == 29
    return parties, bills


def excel_rows(rows):
    return [(party, key, *(Decimal(str(n)) for n in values)) for party, key, *values in rows]


book = openpyxl.load_workbook(io.BytesIO(sys.stdin.buffer.read()), read_only=True)
try:
    assert book.sheetnames == ["当前未结", "截至20261216"]
    for sheet, cutoff in zip(book, ["", "20261216"], strict=True):
        expected, details = sql_rows(cutoff)
        rows = list(sheet.values)
        assert rows[1] == ("east", "C / DX", cutoff or "当前", "可见供应商未结", "未提供，不折算")
        assert [r[0] for r in rows[2:4]] == [
            "/api/v1/ebm/ebm_rep.pay/books/parties/read",
            "/api/v1/ebm/ebm_rep.pay/books/bills/read"]
        end = 6 + len(expected)
        assert excel_rows(rows[6:end]) == expected
        assert excel_rows(rows[end+1:]) == details
        print(cutoff or "current", "API/SQL/XLSX verified", *expected)
finally:
    book.close()

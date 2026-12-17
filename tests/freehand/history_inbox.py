"""Private #44 acceptance. Only newly collected, approved turns get Inbox provenance."""

import os
import sys
from pathlib import Path

from tests.freehand.acceptance import upload
from tests.freehand.history_pg import APPEND, SCHEMA, collect, database

# A missing receipt fails NOT NULL. Multiple candidates collide on the turn key.
# Both failures roll back the append and cursor along with the mapping.
LINK = f"""
WITH added AS ({APPEND} RETURNING agent, sid, n)
INSERT INTO turn_sources
SELECT a.agent,a.sid,a.n,m.ledger,m.operator_id,m.message_id,m.conversation
FROM added a LEFT JOIN freehand_messages m
  ON (m.agent,m.native_session,m.turn)=(a.agent,a.sid,a.n)
 AND m.ledger=:'ledger' AND m.operator_id=:'operator' AND m.reply IS NOT NULL AND m.turn>0
"""


def main(ledger, operator, agent):
    sql = database(os.environ["PGHOST"], "inbox")
    box = os.environ["ZA40_INBOX_BOX"]
    upload(box, "/tmp/history.py", Path("adapters/freehand/history.py").read_text())
    sql(
        SCHEMA
        + """
        CREATE TABLE turn_sources (
            agent text, sid text, n integer,
            ledger text NOT NULL, operator_id text NOT NULL, message_id text NOT NULL, conversation text NOT NULL,
            PRIMARY KEY (agent,sid,n),
            FOREIGN KEY (agent,sid,n) REFERENCES turns,
            FOREIGN KEY (ledger,operator_id,message_id) REFERENCES freehand_messages
        );
    """
    )
    sessions = sql(
        """
        SELECT DISTINCT native_session FROM freehand_messages
        WHERE ledger=:'ledger' AND operator_id=:'operator' AND agent=:'agent' AND turn>0 AND reply IS NOT NULL
    """,
        ledger=ledger,
        operator=operator,
        agent=agent,
    )
    approved = [
        f'请归纳此单\ncontext.document: {{"ledger":"west","type":"AB","number":"AB-{n}"}}' for n in (1, 2)
    ]
    approved.extend(["violet-original", "green-original", "history-next", "violet-followup"])
    for sid in sessions.splitlines():
        if collect(sql, box, agent, sid, approved, LINK, ledger=ledger, operator=operator) is None:
            raise AssertionError("unapproved native history")


if __name__ == "__main__":
    main(*sys.argv[1:])

import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chromium } from "playwright";
import { cli, webDecision } from "./governance-test.mjs";

export async function verifyScope({
  base,
  worker,
  proofs,
  headers,
  sql,
  verifyOperator,
  openPage,
  login,
}) {
  const peer = { ...worker, operator: "peer" };
  const admin = { ...worker, operator: "auditor" };
  sql(
    `INSERT INTO isolated.mup_user(user_id,state,is_admin,pwd,user_name,ask_chg_pwd)
       SELECT name,state,is_admin,pwd,name,ask_chg_pwd FROM isolated.mup_user
       CROSS JOIN (VALUES ('peer'),('auditor')) AS extra(name) WHERE user_id='worker'`,
    process.env.LEDGER_DB,
  );
  const other = await verifyOperator(peer);
  await verifyOperator(admin);
  const agents = [
    ["alice", "worker", "confirm"],
    ["bob", "peer", "deny"],
    ["bot", "manager", "allow"],
  ];
  const resource = "tool:files";
  async function setup(action, input) {
    const res = await fetch(base + "/governance/" + action, {
      method: "POST",
      headers,
      body: JSON.stringify(input),
    });
    assert.equal(res.status, 200, action);
  }
  for (const [id, operator] of agents) {
    const kind =
      id === "bot"
        ? { kind: "dedicated", owner: "alice", department: "company" }
        : { kind: "user" };
    await setup("create", { ...kind, id, operator, ledger: "trial" });
  }
  function verify(name) {
    execFileSync(
      "go",
      [
        "test",
        "-count=1",
        "-race",
        "-run",
        "^" + name + "$",
        "./tests/management",
      ],
      {
        env: {
          ...process.env,
          ZA41_WORKER: proofs.worker.token,
          ZA41_MANAGER: proofs.manager.token,
          ZA46_PEER: other.token,
        },
        stdio: "inherit",
      },
    );
  }
  verify("TestConnect");
  for (const [agent, , decision] of agents) {
    await setup("activate", { agent, enabled: true });
    await setup("template", { name: agent, rules: { [resource]: decision } });
    await setup("assign", { scope: "agent:" + agent, template: agent });
  }
  verify("TestPersonalScope");

  const ids = new Set();
  async function audit(user, action, code, id) {
    assert.match(id, /^[0-9a-f-]{36}$/);
    assert(!ids.has(id));
    ids.add(id);
    const actor = createHash("sha256")
      .update(user.ledger + "\0" + user.operator)
      .digest("hex");
    const record = await (
      await fetch(base + "/operations/" + id, { headers })
    ).json();
    assert.deepEqual(
      [record.id, record.actor, record.action, record.code],
      [id, actor, action, code],
    );
    assert.equal(
      sql(
        `SELECT actor,action,code,status FROM management_operations WHERE id='${id}'`,
      ),
      [actor, action, code, record.status].join("|"),
    );
    return record;
  }
  const browser = await chromium.launch();
  try {
    for (const user of [worker, peer, admin]) {
      const status = user === admin ? 200 : 403;
      const { page, id } = await openPage(browser, user, status);
      const terminal = cli(base, user, ["status"], status);
      await audit(user, "GET /status", status, id);
      await audit(user, "GET /status", status, terminal.id);
      if (user === admin) {
        await page.getByRole("link", { name: "平台治理" }).click();
        await page.getByText("策略验证", { exact: true }).first().click();
      } else {
        assert.equal(
          await page.getByRole("link", { name: "平台治理" }).count(),
          0,
        );
      }
      const ordinary = user === admin ? null : await login(user);
      for (const [agent, , decision] of agents) {
        const code = user === admin && decision !== "deny" ? 200 : 403;
        const result = cli(base, user, ["govern", "check"], code, {
          agent,
          resource,
        });
        await audit(user, "POST /governance/check", code, result.id);
        if (ordinary) {
          // Web signs out on the initial 403. Exercise the protected API separately.
          const res = await fetch(base + "/governance/check", {
            method: "POST",
            headers: ordinary,
            body: JSON.stringify({ agent, resource }),
          });
          assert.equal(res.status, 403);
          assert.equal(await res.text(), "");
          await audit(
            user,
            "POST /governance/check",
            403,
            res.headers.get("x-operation-id"),
          );
          continue;
        }
        assert.equal(result.data?.decision ?? "deny", decision);
        const web = await webDecision(page, base, agent, resource, decision);
        const record = await audit(user, "POST /governance/check", code, web);
        assert.deepEqual(cli(base, admin, ["audit", web], 200).data, record);
        const denied = cli(base, worker, ["audit", web], 403);
        await audit(worker, "GET /operations/{id}", 403, denied.id);
        console.log(decision, web.slice(0, 8), result.id.slice(0, 8));
      }
      await page.close();
    }
    console.log(
      ids.size,
      "distinct receipts match actor, action and HTTP result in API and SQL",
    );
  } finally {
    await browser.close();
  }
}

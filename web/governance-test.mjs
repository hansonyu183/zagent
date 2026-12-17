import { verifyConfiguration } from "./configuration-test.mjs";
import assert from "node:assert/strict";
import { spawn, spawnSync, execFileSync } from "node:child_process";
import { randomBytes } from "node:crypto";

export async function verifyGovernance({
  base,
  login,
  local,
  manager,
  worker,
  sql,
  proofs,
  start,
  stop,
  verifyOperator,
}) {
  let headers = await login(local);
  const user = await login(worker);
  const operator = await login(manager);
  async function call(action, input = {}, expected = 200, auth = headers) {
    const res = await fetch(base + "/governance/" + action, {
      method: "POST",
      headers: { ...auth, "Content-Type": "application/json" },
      body: JSON.stringify(input),
    });
    assert.equal(res.status, expected, action + " HTTP " + res.status);
    const id = res.headers.get("X-Operation-ID");
    const audit = await (
      await fetch(base + "/operations/" + id, { headers })
    ).json();
    assert.equal(audit.code, expected);
    assert.equal(audit.action, "POST /governance/" + action);
    if (expected === 200) return res.json();
    assert.equal(await res.text(), "");
  }
  const person = {
    kind: "user",
    id: "alice",
    department: "sales",
    ledger: "trial",
    operator: "worker",
  };
  const bot = {
    kind: "dedicated",
    id: "bot",
    department: "company",
    owner: "alice",
    ledger: "trial",
    operator: "manager",
  };
  await call("create", person, 403, user);
  await call("create", { kind: "user", id: "alice", department: "sales" });
  await call("activate", { agent: "alice", enabled: true }, 403);
  await call("associate", {
    agent: "alice",
    ledger: "trial",
    operator: "worker",
  });
  await call("create", { ...bot, owner: "" }, 400);
  await call("create", { ...person, id: "bob" }, 409);
  await call("create", { ...bot, department: "" }, 400);
  await call("create", { ...bot, owner: "absent" }, 400);
  await call("create", bot);
  for (const agent of ["alice", "bot"])
    await call("activate", { agent, enabled: true }, 403);
  execFileSync(
    "go",
    ["test", "-count=1", "-run", "^TestConnect$", "./tests/management"],
    {
      env: {
        ...process.env,
        ZA41_WORKER: proofs.worker.token,
        ZA46_CSRF: proofs.worker.csrfToken,
        ZA41_MANAGER: proofs.manager.token,
      },
    },
  );
  for (const agent of ["alice", "bot"])
    await call("activate", { agent, enabled: true });
  sql(
    "update isolated.mup_user set is_admin='Y' where user_id='manager'",
    process.env.LEDGER_DB,
  );
  await call("sync", {}, 403);
  assert.equal((await call("sync", {}, 200, operator)).created, 1);
  assert.equal((await call("sync", {}, 200, operator)).created, 0);
  const agents = await call("agents");
  assert.equal(agents.length, 3);
  const newcomer = agents.find((a) => a.operator === "newcomer");
  assert.equal(newcomer.enabled, false);
  await call("department", { agent: newcomer.id, department: "sales" });
  assert.equal(
    (await call("agents")).find((a) => a.id === newcomer.id).department,
    "sales",
  );
  assert.equal(sql("select count(*) from gov_agents where enabled"), "2");
  assert.equal(
    sql("select count(*) from isolated.mup_user", process.env.LEDGER_DB),
    "3",
  );
  console.log(
    "OIT directory, user uniqueness, B2 activation and dedicated identity OK",
  );
  const agent = "alice";
  const resources = [
    "tool:files",
    "network:example.org:443",
    "document:work:space:folder:file:read",
    "operation:files:send",
  ];
  for (const [scope, name, value] of [
    ["enterprise", "all", "allow"],
    ["department:sales", "team", "deny"],
    ["agent:alice", "personal", "confirm"],
  ]) {
    const expected = (key) =>
      key === resources[1] && value === "confirm" ? "allow" : value;
    await call("template", {
      name,
      rules: Object.fromEntries(resources.map((key) => [key, expected(key)])),
    });
    await call("assign", { scope, template: name });
    for (const resource of resources) {
      const input = { agent, resource, ip: "192.0.2.1" };
      const data = await call(
        "check",
        input,
        expected(resource) === "deny" ? 403 : 200,
      );
      if (data) assert.equal(data.decision, expected(resource));
    }
  }
  await call("template", {
    name: "personal",
    rules: {
      network: "open",
      "network:example.org:443": "allow",
      "tool:files": "allow",
      "operation:files:send": "confirm",
      "document:work:read": "allow",
      "document:work:space:folder:file:read": "deny",
    },
  });
  await call(
    "check",
    { agent, resource: resources[1], ip: "10.0.0.4", peer: true },
    403,
  );
  await call("check", { agent, resource: resources[2] }, 403);
  assert.equal(
    (await call("check", { agent, resource: resources[3] })).decision,
    "confirm",
  );
  await call("activate", { agent, enabled: false });
  await call("check", { agent, resource: "operation:files:send" }, 403);
  await call("activate", { agent, enabled: true });
  await compareClients({ base, local, headers, agent, resources });
  console.log("three policy levels, immediate replacement, peer denial OK");
  const secret = randomBytes(16).toString("hex");
  const key = { id: "key1", provider: "one", account: "primary", secret };
  for (const [id, provider, account] of [
    ["key1", "one", "primary"],
    ["key2", "one", "backup"],
    ["key3", "two", "backup"],
  ])
    await call("key", { id, provider, account, secret });
  const model = {
    agent,
    key: key.id,
    model: "large",
    rate: 5,
    alternative: "small",
    lowerRate: 1,
    switchAt: 50,
  };
  await call("model", model);
  await call("model", model, 403, user);
  await verifyConfiguration({
    call,
    user,
    sql,
    base,
    local,
    model,
    admin: headers,
  });
  const scope = "agent:alice";
  const limit = (settings) => call("limits", { scope, ...settings });
  const report = () => call("usage", { scope });
  function gateway(action, input, expected = "") {
    const out = spawnSync(process.env.BIN + "/zagent-quota", [action], {
      input: JSON.stringify(input),
      stdio: ["pipe", "pipe", "pipe", "pipe"],
    });
    assert.equal(out.status, expected ? 1 : 0, out.stderr.toString());
    assert.equal(out.stderr.toString().trim(), expected);
    if (expected || action === "settle") return;
    assert.ok(!out.stdout.toString().includes(secret));
    const grant = JSON.parse(out.stdout);
    return {
      ...grant,
      match:
        out.output[3].toString() === (grant.version === 1 ? secret : rotated),
    };
  }
  const reserve = (tokens, err) => gateway("reserve", { agent, tokens }, err);
  const settle = (id, tokens) => gateway("settle", { id, tokens });
  await limit({ day: { cost: 100 }, warn: 50, concurrent: 1 });
  const first = reserve(10);
  assert.ok(first.match);
  assert.equal(first.model, "large");
  assert.equal((await report()).alert, "warning:day.cost");
  assert.equal((await call("alerts"))[0].reason, "warning:day.cost");
  await call("model", model, 409);
  gateway("settle", { id: first.id }, "invalid configuration");
  assert.equal((await report()).concurrent, 1);
  settle(first.id, 10);
  gateway("settle", { id: first.id, tokens: 10 }, "conflict");
  const rotated = randomBytes(16).toString("hex");
  await call("key", { ...key, secret: rotated });
  const second = reserve(5);
  assert.equal(second.version, 2);
  assert.ok(second.match);
  assert.equal(second.model, "small");
  assert.equal((await call("configuration", { agent })).model, "small");
  reserve(1, "quota exhausted");
  assert.equal((await report()).alert, "concurrent");
  settle(second.id, 4);
  assert.equal(
    (await call("models")).find((row) => row.agent === agent).model,
    "small",
  );
  for (const level of [scope, "department:sales", "enterprise"]) {
    const summary = await call("usage", { scope: level });
    assert.deepEqual(summary.day, { tokens: 14, cost: 54, requests: 2 });
    assert.deepEqual(summary.month, summary.day);
  }
  for (const period of ["day", "month"])
    for (const [field, max] of [
      ["cost", 54],
      ["tokens", 14],
      ["requests", 2],
    ]) {
      await limit({ [period]: { [field]: max } });
      reserve(1, "quota exhausted");
      assert.equal((await report()).alert, "paused:" + period + "." + field);
    }
  await limit({ day: { requests: 3 } });
  const contenders = await Promise.all(
    Array.from(
      { length: 4 },
      () =>
        new Promise((resolve, reject) => {
          const proc = spawn(process.env.BIN + "/zagent-quota", ["reserve"], {
            stdio: ["pipe", "pipe", "pipe", "pipe"],
          });
          let out = "",
            err = "";
          proc.stdout.on("data", (chunk) => (out += chunk));
          proc.stderr.on("data", (chunk) => (err += chunk));
          proc.stdio[3].resume();
          proc.on("error", reject);
          proc.on("close", (code) =>
            code === 0
              ? resolve(JSON.parse(out))
              : err.trim() === "quota exhausted"
                ? resolve(null)
                : reject(Error(err)),
          );
          proc.stdin.end(JSON.stringify({ agent, tokens: 1 }));
        }),
    ),
  );
  const winners = contenders.filter(Boolean);
  assert.equal(winners.length, 1);
  settle(winners[0].id, 1);
  console.log("four simultaneous requests, one remaining slot, one grant");
  await limit({});
  gateway(
    "reserve",
    { agent, tokens: 1, model: "other" },
    "invalid configuration",
  );
  await call("revoke", { id: key.id });
  await call("configuration", { agent }, 409);
  reserve(1, "denied");
  assert.equal(
    sql("select count(*),sum(tokens),sum(tokens*rate) from gov_usage"),
    "3|15|55",
  );
  const dump = sql(
    "select row_to_json(k) from gov_keys k union all select row_to_json(m) from management_operations m",
  );
  for (const value of [secret, rotated]) assert.ok(!dump.includes(value));
  console.log(
    "key rotation, revocation, single model, daily/monthly caps and concurrent limit OK",
  );
  // #46 exercises the offline grant and policy persistence separately.
  const check = { agent, resource: "operation:oit:post" };
  await call("template", {
    name: "personal",
    rules: { "tool:oit": "allow", [check.resource]: "confirm" },
  });
  assert.equal((await call("check", check)).decision, "confirm");
  const operations = () => sql("select count(*) from management_operations");
  const before = operations();
  await stop();
  await assert.rejects(
    fetch(base + "/status"),
    (err) => err.cause?.code === "ECONNREFUSED",
  );
  const ledger = (query) => sql(query, process.env.LEDGER_DB);
  const receipt = () =>
    ledger("select amount from isolated.ebs_vr where voucher_id=1");
  const amount = receipt();
  assert.equal(amount, "11.25");
  const independent = (await verifyOperator(worker)).token;
  const lookup = () =>
    fetch("http://127.0.0.1:18737/api/v1/sup/v_ab/by-number/AB-1", {
      headers: {
        "X-OIT-Client": "service",
        "X-OIT-Ledger": worker.ledger,
        Authorization: "Bearer " + independent,
      },
    });
  const response = await lookup();
  assert.equal(response.status, 200);
  assert.equal((await response.json()).nativeAmount, amount);
  function read(denied) {
    execFileSync(
      "go",
      ["test", "-count=1", "-run", "^TestBoundRead$", "./tests/management"],
      {
        env: {
          ...process.env,
          ZA46_AMOUNT: amount,
          ZA46_DENIED: denied ? "1" : "0",
        },
        stdio: "inherit",
      },
    );
  }
  read(false);
  ledger(
    "update isolated.mup_role_priv set actions='' where role_id='buyer' and priv_obj_id='v_ab'",
  );
  read(true);
  assert.equal((await lookup()).status, 403);
  assert.equal(operations(), before);
  await start();
  headers = await login(local);
  assert.equal((await call("check", check)).decision, "confirm");
  assert.equal(receipt(), amount);
  console.log(
    "management stopped: offline AB read/API/SQL agree, source revocation denied; confirm policy persisted",
  );
}

export function cli(base, user, args, code, input) {
  const cmd = spawnSync(process.env.BIN + "/zagentctl", args, {
    env: {
      ZAGENT_PORT: new URL(base).port,
      ZAGENT_OPERATOR: user.operator,
      OIT_LEDGER: user.ledger,
    },
    input: user.password + "\n" + (input ? JSON.stringify(input) : ""),
  });
  assert.equal(cmd.status, code === 200 ? 0 : 1);
  const result = JSON.parse(cmd.stdout);
  assert.equal(result.code, code);
  if (code === 403) assert.equal(result.data, undefined);
  return result;
}

export async function webDecision(page, base, agent, resource, expected) {
  await page.getByRole("textbox", { name: "Agent 编号" }).fill(agent);
  await page.getByRole("textbox", { name: "资源或操作" }).fill(resource);
  const pending = page.waitForResponse(base + "/governance/check");
  await page.getByRole("button", { name: "查询", exact: true }).click();
  const web = await pending;
  assert.equal(web.status(), expected === "deny" ? 403 : 200);
  const webID = web.headers()["x-operation-id"];
  await page
    .getByText(expected === "deny" ? "拒绝" : expected, {
      exact: expected !== "deny",
    })
    .first()
    .waitFor();
  await page.getByText(webID, { exact: false }).first().waitFor();
  return webID;
}

async function compareClients({ base, local, headers, agent, resources }) {
  const { chromium } = await import("playwright");
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    page.on("pageerror", (e) => console.log(e.message));
    page.setDefaultTimeout(3500);
    await page.goto(base);
    await page.getByLabel("登录名").fill("admin");
    await page.getByLabel("密码", { exact: true }).fill(local.password);
    await page.getByRole("button", { name: "登录" }).click();
    await page.getByRole("link", { name: "平台治理" }).click();
    await page.getByText("策略验证", { exact: true }).first().click();
    await page.getByRole("textbox", { name: "网络目标 IP" }).fill("192.0.2.1");
    for (const [i, resource] of resources.entries()) {
      const expected = ["allow", "allow", "deny", "confirm"][i];
      const args = { agent, resource, ip: "192.0.2.1" };
      const receipt = cli(
        base,
        local,
        ["govern", "check"],
        expected === "deny" ? 403 : 200,
        args,
      );
      assert.equal(receipt.data?.decision || "deny", expected);
      const webID = await webDecision(page, base, agent, resource, expected);
      for (const id of [webID, receipt.id]) {
        const record = await (
          await fetch(base + "/operations/" + id, { headers })
        ).json();
        assert.equal(record.code, receipt.code);
        assert.equal(record.action, "POST /governance/check");
      }
      console.log(resource, webID, receipt.id, expected);
    }
    await page.getByText("管理配置", { exact: true }).first().click();
    await page
      .getByRole("row", { name: /保存权限模板/ })
      .getByRole("button", { name: "编辑" })
      .click();
    await page
      .getByRole("textbox", { name: "模板名", exact: true })
      .fill("personal");
    await page
      .getByRole("textbox", { name: /完整规则/ })
      .fill("tool:files=deny");
    const pending = page.waitForResponse(base + "/governance/template");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    assert.equal((await pending).status(), 200);
    const denied = await fetch(base + "/governance/check", {
      method: "POST",
      headers,
      body: JSON.stringify({ agent, resource: resources[0] }),
    });
    assert.equal(denied.status, 403);
  } finally {
    await browser.close();
  }
}

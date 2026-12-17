import { cli, verifyGovernance } from "./governance-test.mjs";
import { chromium } from "playwright";
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import { setTimeout as sleep } from "node:timers/promises";
import { randomBytes } from "node:crypto";

process.env.ZAGENT_VAULT_KEY = randomBytes(32).toString("hex");
const scope = process.argv[2] === "scope";
const base = "http://127.0.0.1:18738";
const password = randomBytes(24).toString("hex");
const local = { operator: "admin", password };
const worker = { ledger: "trial", operator: "worker", password: "abc123" };
const manager = { ...worker, operator: "manager" };
const cases = [
  [local, 200],
  [worker, 403],
  [manager, 200],
];
let server;
async function start() {
  server = spawn(process.env.BIN + "/zagent", [], {
    env: {
      ...process.env,
      ZAGENT_PASSWORD: password,
      ZAGENT_FREEHAND_GATEWAY: "https://gateway.test/v1",
      ZAGENT_PORT: "18738",
      OIT_URL: "http://127.0.0.1:18737",
      OIT_ADMIN: scope ? "trial:auditor" : "trial:manager",
    },
    stdio: "inherit",
  });
  for (let i = 0; i < 100; i++) {
    if (server.exitCode !== null) break;
    if ((await fetch(base + "/openapi.yaml").catch(() => null))?.ok) return;
    await sleep(100);
  }
  throw Error("management unavailable");
}
async function stop() {
  if (server?.kill()) await once(server, "exit");
}
async function login(credentials) {
  const res = await fetch(base + "/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(credentials),
  });
  assert.equal(res.status, 200);
  assert.ok(res.headers.has("x-operation-id"));
  return { Authorization: "Bearer " + (await res.json()).token };
}
const sql = (query, db = process.env.PGDATABASE) =>
  execFileSync("psql", ["-XAt", "-d", db, "-c", query]).toString().trim();
async function verifyOperator({ operator, password, ledger }) {
  const url = "http://127.0.0.1:18737/api/v1/_session";
  const headers = {
    "X-OIT-Client": "service",
    "X-OIT-Ledger": ledger,
    "Content-Type": "application/json",
  };
  const auth = await fetch(url + "/signin", {
    method: "POST",
    headers,
    body: JSON.stringify({ operator, password }),
  });
  assert.equal(auth.status, 200);
  const proof = await auth.json();
  headers.Authorization = "Bearer " + proof.token;
  const session = await (await fetch(url, { headers })).json();
  assert.deepEqual(
    [session.ledger, session.operator, session.administrator],
    ["trial", operator, false],
  );
  assert.equal(
    sql(
      "select user_id,state,is_admin from isolated.mup_user where user_id='" +
        operator +
        "'",
      process.env.LEDGER_DB,
    ),
    operator + "|A|N",
  );
  console.log("oit-go API and ledger agree", operator);
  return proof;
}
async function openPage(browser, identity, code) {
  const page = await browser.newPage();
  page.setDefaultTimeout(4000);
  page.on("pageerror", (e) => console.error(e.message));
  const index = await page.goto(base);
  assert.equal(index.status(), 200);
  await page
    .getByLabel("登录名")
    .fill(
      identity.ledger
        ? identity.ledger + ":" + identity.operator
        : identity.operator,
    );
  await page.getByLabel("密码", { exact: true }).fill(identity.password);
  const response = page.waitForResponse(base + "/status");
  await page.getByRole("button", { name: /登.*录/ }).click();
  const res = await response;
  assert.equal(res.status(), code);
  const id = res.headers()["x-operation-id"];
  await page
    .getByText(code === 200 ? "运行中" : "无管理权限")
    .first()
    .waitFor();
  await page.getByText(id, { exact: false }).first().waitFor();
  return { page, id };
}
async function run() {
  const proofs = {
    worker: await verifyOperator(worker),
    manager: await verifyOperator(manager),
  };
  await start();
  const headers = await login(local);
  if (scope) {
    const { verifyScope } = await import("./scope-test.mjs");
    return verifyScope({
      base,
      worker,
      proofs,
      headers,
      sql,
      verifyOperator,
      openPage,
      login,
    });
  }
  const status = await fetch(base + "/status", { headers });
  assert.equal(status.status, 200);
  assert.equal((await status.json()).status, "running");
  const ordinary = await login(worker);
  const denied = await fetch(base + "/status", { headers: ordinary });
  assert.equal(denied.status, 403);
  const allowed = await fetch(base + "/status", {
    headers: await login(manager),
  });
  assert.equal(allowed.status, 200);
  for (const path of ["/operations/", "/events/"]) {
    const res = await fetch(
      base + path + status.headers.get("x-operation-id"),
      { headers: ordinary },
    );
    assert.equal(res.status, 403);
    assert.equal(await res.text(), "");
  }
  const logout = await fetch(base + "/sessions", {
    method: "DELETE",
    headers: ordinary,
  });
  assert.equal(logout.status, 204);
  assert.ok(logout.headers.has("x-operation-id"));
  const expired = await fetch(base + "/status", { headers: ordinary });
  assert.equal(expired.status, 401);
  assert.ok(expired.headers.has("x-operation-id"));
  const malformed = await fetch(base + "/sessions", {
    method: "POST",
    body: JSON.stringify({ ...local, message: "synthetic-message" }),
  });
  assert.equal(malformed.status, 400);
  assert.equal(
    (
      await fetch(base + "/sessions", {
        method: "POST",
        body: JSON.stringify({ ...local, password: "invalid" }),
      })
    ).status,
    401,
  );
  const results = [status, denied, allowed].map((r, i) => [
    r.headers.get("x-operation-id"),
    r.status,
    cases[i][0],
  ]);
  for (const [identity, code] of cases) {
    const result = cli(base, identity, ["status"], code);
    assert.equal(result.data?.status, code === 200 ? "running" : undefined);
    results.push([result.id, code, identity]);
  }
  const agent = "d1-" + randomBytes(6).toString("hex");
  const sandboxURL = base + "/sandboxes/" + agent;
  const docker = (...args) =>
    execFileSync("docker", [
      "-H",
      "unix://" + process.env.ZAGENT_SOCKET,
      ...args,
    ])
      .toString()
      .trim();
  const container = docker(
    "run",
    "-d",
    "--stop-timeout=1",
    "--network=none",
    "--name",
    "zagent-" + agent,
    "--label",
    "com.zagent.agent=" + agent,
    process.env.ZAGENT_IMAGE,
    "sleep",
    "300",
  );
  try {
    const refused = await fetch(sandboxURL + "/stop", {
      method: "POST",
      headers: await login(worker),
    });
    assert.equal(refused.status, 403);
    results.push([refused.headers.get("x-operation-id"), 403]);
    assert.equal(
      docker("inspect", "-f", "{{.State.Status}}", container),
      "running",
    );
    const sandbox = await fetch(sandboxURL, { headers });
    assert.equal(sandbox.status, 200);
    assert.equal((await sandbox.json()).id, container);
    results.push([sandbox.headers.get("x-operation-id"), 200]);
    const stopped = await fetch(sandboxURL + "/stop", {
      method: "POST",
      headers,
    });
    assert.equal(stopped.status, 204);
    assert.equal(
      docker("inspect", "-f", "{{.State.Status}}", container),
      "exited",
    );
    results.push([stopped.headers.get("x-operation-id"), 204]);
  } finally {
    docker("rm", "-fv", container);
  }
  const browser = await chromium.launch();
  try {
    for (const [identity, code] of cases) {
      const { page, id } = await openPage(browser, identity, code);
      if (code === 200) {
        await page
          .getByLabel("操作编号（回读审计）", { exact: true })
          .last()
          .fill(id);
        await page.getByRole("button", { name: "查询", exact: true }).click();
        await page.getByText("GET /status", { exact: true }).waitFor();
      }
      results.push([id, code, identity]);
      await page.close();
    }
  } finally {
    await browser.close();
  }
  await stop();
  await start();
  assert.equal((await fetch(base + "/status", { headers })).status, 401);
  const admin = await login(local);
  const dump = sql("select row_to_json(m) from management_operations m");
  for (const secret of [
    password,
    worker.password,
    headers.Authorization.slice(7),
    "synthetic-message",
    "manager",
    "worker",
    agent,
  ]) {
    assert.ok(!dump.includes(secret), "unredacted audit");
  }
  const actors = new Map();
  for (const [id, code, identity] of results) {
    assert.match(id, /^[a-f0-9-]{36}$/);
    const record = await (
      await fetch(base + "/operations/" + id, { headers: admin })
    ).json();
    assert.equal(record.code, code);
    assert.equal(record.id, id);
    assert.equal(record.status, code === 200 ? "running" : "");
    if (identity) {
      assert.equal(record.action, "GET /status");
      if (actors.has(identity))
        assert.equal(actors.get(identity), record.actor);
      else actors.set(identity, record.actor);
    }
    const event = await (
      await fetch(base + "/events/" + id, { headers: admin })
    ).text();
    assert.deepEqual(JSON.parse(event.split("data: ")[1]), record);
    const row = sql(
      "select code,status,actor from management_operations where id='" +
        id +
        "'",
    );
    assert.equal(row, [record.code, record.status, record.actor].join("|"));
    console.log(
      id,
      record.action,
      record.code,
      record.status,
      "restart/API/SSE/database OK",
    );
  }
  assert.equal(new Set(actors.values()).size, cases.length);
  await verifyGovernance({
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
  });
}
try {
  await run();
} finally {
  await stop();
}

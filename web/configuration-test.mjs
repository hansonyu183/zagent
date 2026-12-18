import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { chromium } from "playwright";

export async function verifyConfiguration({
  call,
  user,
  sql,
  base,
  local,
  model,
  admin,
}) {
  const agent = "alice",
    scope = "department:sales";
  const read = (agent) => call("configuration", { agent });
  const edit = {
    agent,
    framework: "freehand",
    native: { max_output_tokens: 256 },
    expectedVersion: 0,
  };
  const instruction = { scope, content: "sales-internal", expectedVersion: 0 };
  await call("instructions", instruction, 401, user);
  await call("framework", edit, 401, user);
  await call("configuration", { agent }, 401, user);
  await call("instruction", { scope }, 401, user);
  for (const [key, content] of [
    ["enterprise", "enterprise-internal"],
    [scope, instruction.content],
    ["agent:alice", "alice-internal"],
  ]) {
    assert.equal((await call("instruction", { scope: key })).version, 0);
    await call("instructions", { scope: key, content, expectedVersion: 0 });
  }
  await call("instructions", instruction, 409);
  const concurrent = await Promise.all(
    ["one", "two"].map((content) =>
      fetch(base + "/governance/instructions", {
        method: "POST",
        headers: admin,
        body: JSON.stringify({
          scope: "department:race",
          content,
          expectedVersion: 0,
        }),
      }),
    ),
  );
  assert.deepEqual(concurrent.map((r) => r.status).sort(), [200, 409]);
  await call("framework", { ...edit, native: { model: "override" } }, 400);
  await call("framework", { ...edit, gateway: "https://untrusted.test" }, 400);
  await call("framework", { ...edit, native: { api_key: "forbidden" } }, 400);
  await call("framework", { ...edit, framework: "unregistered" }, 400);
  const first = await call("framework", edit);
  assert.equal(first.desiredVersion, 1);
  assert.equal(first.model, "large");
  assert.deepEqual(
    first.instructions.map((i) => i.content),
    ["enterprise-internal", "sales-internal", "alice-internal"],
  );
  assert.match(first.digest, /^[0-9a-f]{64}$/);
  await call("model", {
    agent: "bot",
    key: "key2",
    model: "independent",
    rate: 1,
  });
  const bot = await call("framework", {
    ...edit,
    agent: "bot",
    native: { max_output_tokens: 512 },
  });
  assert.deepEqual(
    bot.instructions.map((i) => i.content),
    ["enterprise-internal", "", ""],
  );
  assert.equal(bot.model, "independent");
  await call("instructions", {
    ...instruction,
    content: "x".repeat(40000),
    expectedVersion: 1,
  });
  await call("framework", edit, 409);
  await call("configuration", { agent }, 400);
  await call("instructions", {
    ...instruction,
    content: "new-sales",
    expectedVersion: 2,
  });
  await call("framework", { ...edit, expectedVersion: 1 }, 409);
  const second = await read(agent);
  assert.equal(second.desiredVersion, 2);
  assert.notEqual(second.digest, first.digest);
  assert.deepEqual(await read("bot"), bot);
  const cli = JSON.parse(
    execFileSync(process.env.BIN + "/zagentctl", ["govern", "configuration"], {
      input: local.password + "\n" + JSON.stringify({ agent }),
      env: { ZAGENT_PORT: "18738", ZAGENT_OPERATOR: "admin" },
    }),
  );
  assert.deepEqual(cli.data, second);
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    page.setDefaultTimeout(5000);
    await page.goto(base);
    await page.getByLabel("登录名").fill("admin");
    await page.getByLabel("密码", { exact: true }).fill(local.password);
    await page.getByRole("button", { name: "登录" }).click();
    await page.getByRole("link", { name: "平台治理" }).click();
    await page.getByText("框架配置", { exact: true }).first().click();
    await page.getByRole("textbox", { name: "Agent 编号" }).fill(agent);
    const pending = page.waitForResponse(base + "/governance/configuration");
    await page.getByRole("button", { name: "查询", exact: true }).click();
    const res = await pending;
    assert.deepEqual(await res.json(), cli.data);
    await page.getByText(second.digest, { exact: true }).first().waitFor();
    console.log(
      "configuration Web / CLI",
      res.headers()["x-operation-id"],
      cli.id,
    );
    await page.getByText("管理配置", { exact: true }).first().click();
    const save = async (native, expected) => {
      const button = page.getByRole("button", { name: "保存", exact: true });
      if (!(await button.isVisible())) {
        await page
          .getByRole("row", { name: /配置运行框架/ })
          .getByRole("button", { name: "编辑" })
          .click();
      }
      await page
        .getByRole("textbox", { name: "Agent 编号" })
        .last()
        .fill("bot");
      await page.getByRole("textbox", { name: /预期版本/ }).fill("1");
      await page
        .getByRole("textbox", { name: "框架（freehand、codex、pi）" })
        .fill("freehand");
      await page.getByRole("textbox", { name: /专属配置 JSON/ }).fill(native);
      const saved = page.waitForResponse(base + "/governance/framework");
      await button.click();
      assert.equal((await saved).status(), expected);
    };
    await save('{"max_output_tokens":256,"max_output_tokens":513}', 400);
    assert.deepEqual(await read("bot"), bot);
    await save('{"max_output_tokens":513}', 200);
    const changed = await read("bot");
    assert.equal(changed.desiredVersion, 2);
    assert.equal(changed.native.max_output_tokens, 513);
    assert.deepEqual(await read(agent), second);
  } finally {
    await browser.close();
  }
  await call("model", { ...model, model: "changed" });
  assert.equal((await read(agent)).desiredVersion, 3);
  await call("model", model);
  assert.equal((await read(agent)).desiredVersion, 4);
  if (process.env.ZA40_LOAD === "1")
    await isolatedLoad({ base, admin, sql, read });
  assert.equal((await read(agent)).appliedVersion, undefined);
  const audit = sql("select row_to_json(m) from management_operations m");
  for (const v of [
    "sales-internal",
    "new-sales",
    "alice-internal",
    "max_output_tokens",
    "forbidden",
  ])
    assert.ok(!audit.includes(v));
  assert.ok(audit.includes(second.digest));
  console.log(
    "two agent kinds, revisions, model binding and redacted audit OK",
  );
}

async function isolatedLoad({ base, admin, sql, read }) {
  const headers = admin;
  const docker = (...args) =>
    execFileSync(
      "docker",
      ["-H", "unix://" + process.env.ZAGENT_SOCKET, ...args],
      { encoding: "utf8" },
    ).trim();
  const targets = new Map();
  try {
    for (const agent of ["alice", "bot"]) {
      const url = base + "/sandboxes/" + agent;
      const res = await fetch(url, {
        method: "POST",
        headers,
        body: JSON.stringify({ cpus: 1, memoryMiB: 512, diskMiB: 256 }),
      });
      assert.equal(res.status, 201);
      const id = docker("inspect", "-f", "{{.Id}}", "zagent-" + agent);
      targets.set(agent, id);
      assert.equal(
        (await fetch(url + "/wake", { method: "POST", headers })).status,
        204,
      );
      assert.equal(
        docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", id),
        "none",
      );
      assert.equal((await read(agent)).appliedVersion, undefined);
    }
    const bin = process.env.BIN + "/verify-load";
    execFileSync("go", ["test", "-c", "-o", bin, "./tests/management"]);
    execFileSync(bin, ["-test.v", "-test.run", "^TestIsolatedLoad$"], {
      stdio: "inherit",
    });
    for (const [agent, id] of targets) {
      const current = await read(agent);
      assert.equal(current.appliedVersion, current.desiredVersion);
      assert.equal(
        sql(
          "select container_id,version,digest from gov_loads where agent='" +
            agent +
            "'",
        ),
        [id, current.desiredVersion, current.digest].join("|"),
      );
      const raw = JSON.parse(
        docker("exec", id, "cat", "/etc/zagent-freehand.json"),
      );
      assert.equal(raw.model, current.model);
      assert.equal(raw.department, agent === "alice" ? "new-sales" : "");
      assert.deepEqual(raw.native, current.native);
      assert.deepEqual(Object.keys(raw).sort(), [
        "agent",
        "department",
        "enterprise",
        "gateway",
        "model",
        "native",
      ]);
      console.log(agent, current.appliedVersion, current.digest);
    }
  } finally {
    for (const id of targets.values()) docker("rm", "-fv", id);
  }
}

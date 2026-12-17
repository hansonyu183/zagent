import { chromium } from "playwright";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createInterface } from "node:readline";

const [, , base, cliPath] = process.argv;
const employee = process.argv[4] === "--employee";
const lines = createInterface({ input: process.stdin });
const input = lines[Symbol.asyncIterator]();
async function advance(event) {
  console.log(JSON.stringify(event));
  assert.equal((await input.next()).value, "done");
}
const browser = await chromium.launch();
try {
  for (const admin of [false, true]) {
    const page = await browser.newPage();
    page.setDefaultTimeout(5000);
    const password = admin ? (await input.next()).value : "abc123";
    await page.goto(base);
    await page.getByLabel("登录名").fill(admin ? "admin" : "trial:worker");
    await page.getByLabel("密码", { exact: true }).fill(password);
    const status = page.waitForResponse(base + "/status");
    await page.getByRole("button", { name: "登录" }).click();
    const initial = await status;
    assert.equal(initial.status(), admin ? 200 : 403);
    await page
      .getByText(admin ? "运行中" : "无管理权限")
      .first()
      .waitFor();
    await page.getByText(initial.headers()["x-operation-id"]).first().waitFor();
    assert.equal(
      await page.getByRole("link", { name: "平台治理" }).count(),
      admin ? 1 : 0,
    );
    await page.getByRole("link", { name: "个人偏好" }).click();
    async function compare(agent, code, message, version) {
      const cli = spawnSync(cliPath, ["memory", agent], {
        env: {
          ZAGENT_PORT: new URL(base).port,
          ZAGENT_OPERATOR: admin ? "admin" : "worker",
          OIT_LEDGER: admin ? "" : "trial",
        },
        input: password + "\n",
      });
      const result = JSON.parse(cli.stdout);
      assert.equal(cli.status, code === 200 ? 0 : 1);
      assert.equal(result.code, code);
      await page.getByLabel("偏好所属 Agent 编号").last().fill(agent);
      const pending = page.waitForResponse(base + "/memory/" + agent);
      await page.getByRole("button", { name: "查询", exact: true }).click();
      const response = await pending;
      assert.equal(response.status(), code);
      const id = response.headers()["x-operation-id"];
      await page.getByText(id).first().waitFor();
      await page.getByText(message).first().waitFor();
      if (code === 200) {
        assert.deepEqual(await response.json(), result.data);
        assert.equal(result.data.version, version);
        await page
          .getByRole("cell", { name: String(result.data.version), exact: true })
          .first()
          .waitFor();
      } else {
        assert.equal(result.data, undefined);
        assert.equal(await page.getByText("格式：列表").count(), 0);
      }
      console.log(JSON.stringify([id, result.id, code]));
    }
    await compare("alice", 200, "格式：列表", employee ? 1 : 2);
    if (employee) break;
    if (admin) {
      await advance("forget");
      await compare("alice", 200, "暂无偏好", 3);
      assert.equal(await page.getByText("格式：列表").count(), 0);
      await advance("stop");
      await compare("alice", 503, "偏好读取服务未接通或暂不可用");
      assert.equal(await page.getByText("暂无偏好").count(), 0);
    } else await compare("bot", 403, "无权查阅该 Agent 的偏好");
    await page.close();
  }
} finally {
  lines.close();
  await browser.close();
}

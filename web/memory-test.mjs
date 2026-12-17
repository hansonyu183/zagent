import { chromium } from "playwright";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";

const base = process.argv[2];
const browser = await chromium.launch();
try {
  for (const admin of [false, true]) {
    const page = await browser.newPage();
    page.setDefaultTimeout(5000);
    const password = admin ? "fixture" : "abc123";
    await page.goto(base);
    await page.getByLabel("登录名").fill(admin ? "admin" : "east:worker");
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
    async function compare(agent, code, message) {
      const cli = spawnSync(process.env.ZA44_CLI, ["memory", agent], {
        env: {
          ZAGENT_PORT: new URL(base).port,
          ZAGENT_OPERATOR: admin ? "admin" : "worker",
          OIT_LEDGER: admin ? "" : "east",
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
        await page
          .getByRole("cell", { name: String(result.data.version), exact: true })
          .first()
          .waitFor();
      } else {
        assert.equal(result.data, undefined);
        assert.equal(await page.getByText("语言：中文").count(), 0);
      }
      console.log(id, result.id, code);
    }
    await compare("alice", 200, "语言：中文");
    if (admin) {
      await compare("offline", 503, "偏好读取服务未接通或暂不可用");
      await compare("empty", 200, "暂无偏好");
    } else await compare("other", 403, "无权查阅该 Agent 的偏好");
    await page.close();
  }
} finally {
  await browser.close();
}

import { chromium } from "playwright";
import assert from "node:assert/strict";
import { person } from "./person-test.mjs";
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
    const password = admin ? (await input.next()).value : "abc123";
    const { page, command } = await person(
      browser,
      base,
      cliPath,
      admin,
      password,
    );
    await page.getByRole("link", { name: "个人偏好" }).click();
    async function compare(agent, code, message, version) {
      const result = command(["memory", agent], code);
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

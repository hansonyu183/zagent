import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";

export async function person(browser, base, cliPath, admin, password) {
  const page = await browser.newPage();
  page.setDefaultTimeout(5000);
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
  return {
    page,
    command(args, code, body = "") {
      const cli = spawnSync(cliPath, args, {
        env: {
          ZAGENT_PORT: new URL(base).port,
          ZAGENT_OPERATOR: admin ? "admin" : "worker",
          OIT_LEDGER: admin ? "" : "trial",
        },
        input: password + "\n" + body,
      });
      const result = JSON.parse(cli.stdout);
      assert.equal(cli.status, code === 200 ? 0 : 1);
      assert.equal(result.code, code);
      return result;
    },
  };
}

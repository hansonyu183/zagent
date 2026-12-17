import { chromium } from "playwright";
import assert from "node:assert/strict";
import { person } from "./person-test.mjs";

const [, , base, cliPath] = process.argv;
const browser = await chromium.launch();
try {
  for (const admin of [false, true]) {
    const { page, command } = await person(
      browser,
      base,
      cliPath,
      admin,
      admin ? "fixture" : "abc123",
    );
    await page.getByRole("link", { name: "会话历史" }).click();
    async function compare(agent, term, code, feedback, hits) {
      const body = JSON.stringify({ term });
      const cli = command(["search", agent], code, body);
      await page.getByLabel("历史所属 Agent 编号").last().fill(agent);
      await page.getByLabel("检索词").last().fill(term);
      const pending = page.waitForResponse(
        base + "/history/" + agent + "/search",
      );
      await page.getByRole("button", { name: "查询", exact: true }).click();
      const web = await pending;
      assert.equal(web.status(), code);
      assert.equal(web.request().postData(), body);
      const id = web.headers()["x-operation-id"];
      await page.getByText(id).first().waitFor();
      await page.getByText(feedback).first().waitFor();
      if (code === 200) {
        assert.equal(web.headers()["cache-control"], "no-store");
        assert.deepEqual(await web.json(), { hits });
        assert.deepEqual(cli.data, { hits });
      } else {
        assert.equal(cli.data, undefined);
        assert.equal(web.headers()["content-length"], "0");
      }
      if (!hits?.length)
        assert.equal(await page.getByText("message-one").count(), 0);
      console.log(id, cli.id, code);
    }
    await compare(
      admin ? "bob" : "alice",
      "private-keyword",
      200,
      "message-one",
      [{ messageId: "message-one", conversationId: "channel-thread", turn: 3 }],
    );
    if (admin) await compare("bob", "offline", 503, "历史搜索服务未接通");
    else {
      await compare("bob", "private-keyword", 403, "无权搜索");
      await compare("alice", "empty", 200, "没有匹配的历史记录", []);
    }
    await page.close();
  }
} finally {
  await browser.close();
}

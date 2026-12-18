"""Drive the installed management page against the same isolated Hub."""

from playwright.sync_api import expect, sync_playwright


def setup(admin, a, b, version):
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch()
        try:
            page = browser.new_page()
            page.set_default_timeout(5000)

            def bridge(route):
                request = route.request
                assert request.url.startswith("https://hub.invalid/oit")
                response = admin.client.request(
                    request.method,
                    request.url.split(".invalid")[1],
                    headers={
                        k: v
                        for k, v in request.headers.items()
                        if k in ("authorization", "content-type")
                    },
                    content=request.post_data,
                )
                route.fulfill(
                    status=response.status_code,
                    body=response.content,
                    content_type=response.headers["content-type"],
                )

            page.route("**/*", bridge)
            page.on("dialog", lambda d: d.accept())
            page.goto("https://hub.invalid/oit")
            page.fill("#hub", admin.headers["Authorization"].split()[1])
            page.click("#load")
            page.get_by_text("服务与契约").click()
            for key, value in dict(
                url="https://oit.invalid",
                client="sync",
                secret="sensitive-key",
                ledgers="east,west",
                default="east",
                version=version,
            ).items():
                page.fill("#" + key, value)
            page.click("[data-action=configure]")
            expect(page.locator("#ledger")).to_have_value("east")
            page.fill("#token", "sensitive-admin")
            page.fill("#csrf", "sensitive-csrf")
            page.get_by_text("绑定用户或更换操作员").click()
            page.fill("#pairs", f"{a.uid} one\n{b.uid} two")
            page.click("[data-action=bind]")
            expect(page.locator("tbody tr")).to_have_count(2)
            page.click("[data-action=issue]")
            expect(page.locator("tbody")).to_contain_text("failed:not_found")
            assert "sensitive-" not in page.locator("body").inner_text()
        finally:
            browser.close()

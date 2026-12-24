"""Drive the host Console and the plugin's isolated page in Chromium."""

from playwright.sync_api import expect, sync_playwright


def setup(admin, a, b, version, *, directory=True):
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch()
        try:
            console = browser.new_page(locale="en-US")
            console.set_default_timeout(15000)

            def bridge(route):
                request = route.request
                assert request.url.startswith("https://hub.invalid/")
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

            console.route("**/*", bridge)
            token = admin.headers["Authorization"].split()[1]
            console.add_init_script(
                f"if (self===top) localStorage.setItem('qwenpaw_auth_token','{token}')"
            )
            console.goto("https://hub.invalid/hub/admin")
            console.get_by_text("Plugin Manager", exact=True).first.click()
            configure = console.get_by_role("button", name="Configure", exact=True)
            configure.click()
            page = console.frame_locator('iframe[title="plugin/oit"]')
            expect(page.locator("#url")).to_be_visible()
            assert page.locator("body").evaluate("""() => {
                try { void parent.localStorage; return false } catch { return true }
            }""")
            for key, value in dict(
                url="https://oit.invalid",
                client="sync",
                secret="sensitive-key",
                default="east",
                version=version,
            ).items():
                page.locator("#" + key).fill(value)
            page.locator("[data-action=configure]").press("Enter")
            expect(page.locator("#ledger")).to_have_value("east")
            console.get_by_role("dialog").get_by_role("button", name="Close").click()
            configure.click()
            expect(page.locator("#ledger")).to_have_value("east")
            expect(page.locator("#secret")).to_have_value("")
            page.locator("#token").fill("sensitive-admin")
            page.locator("#csrf").fill("sensitive-csrf")
            page.get_by_text("绑定用户或更换操作员").press("Enter")
            page.locator("#pairs").fill(f"{a.uid} one\n{b.uid} two")
            page.locator("[data-action=bind]").press("Enter")
            page.locator("dialog [value=ok]").press("Enter")
            expect(page.locator("tbody tr")).to_have_count(2)
            page.locator("[data-action=issue]").press("Enter")
            page.locator("dialog [value=ok]").press("Enter")
            expect(page.locator("tbody")).to_contain_text("failed:not_found")
            assert "sensitive-" not in page.locator("body").inner_text()
            console.get_by_role("dialog").get_by_role("button", name="Close").click()
            console.get_by_text("Users", exact=True).first.click()
            console.get_by_text("Personal credentials", exact=True).click()
            console.get_by_role("combobox").click()
            console.get_by_text("alice · " + a.uid, exact=True).click()
            console.get_by_text("plugin/oit", exact=True).click()
            expect(page.locator("tbody tr")).to_have_count(1)
            expect(page.locator("tbody")).to_contain_text("alice")
            expect(page.locator("#url")).to_be_hidden()
            expect(page.locator("[data-action=all]")).to_be_hidden()
            expect(page.locator("#operator")).to_be_visible()
            expect(page.locator("#pairs")).to_be_hidden()
            def check_directory(ledger):
                if directory:
                    expect(page.locator("#operators option")).to_have_attribute("value", ledger)
                else:
                    expect(page.locator("#notice")).to_contain_text("Bearer 和 CSRF")

            check_directory("east")
            expect(page.locator("#token")).to_be_hidden()
            expect(page.locator("#operator")).to_have_value("one")
            page.locator("[data-action=bind]").click()
            expect(page.locator("#notice")).to_contain_text("Bearer 和 CSRF")
            page.locator("#token").fill("synthetic")
            page.locator("#csrf").fill("synthetic")
            page.locator("#operator").fill("one")
            page.locator("#ledger").select_option("west")
            check_directory("west")
            for key in ("token", "csrf", "operator"):
                expect(page.locator("#" + key)).to_have_value("")
            expect(page.locator("tbody tr")).to_have_count(0)
        finally:
            browser.close()

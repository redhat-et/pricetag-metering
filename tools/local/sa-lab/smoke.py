"""Use a fresh browser context; never record cookies, HAR or credentials."""
import sys
import uuid
from playwright.sync_api import sync_playwright

with sync_playwright() as pw:
    browser = pw.chromium.launch(channel="chrome")
    p = browser.new_page()
    p.set_default_timeout(6000)
    p.goto("http://127.0.0.1:18787/")
    prefix = uuid.uuid4().hex[:7]

    def role(name):
        p.get_by_role("button", name=name, exact=True).click()
        p.locator("main").wait_for()
        assert p.locator("#who").inner_text() == name.lower() + "@example.invalid"

    def create(form, name):
        f = p.locator(form)
        f.locator('[name=name]').fill(name)
        f.locator('[value=free]').last.check()
        f.locator('[value=paid]').check()
        f.locator("button").click()

    def account(kind):
        name = prefix + kind
        p.select_option("#kind", kind)
        p.fill("#account [name=purpose]", "smoke")
        create("#account", name)
        card = p.locator("article").filter(has_text=name)
        card.wait_for()
        card.get_by_text("Mint key").click()
        card.get_by_text("Test free", exact=True).wait_for()
        if "--gateway" in sys.argv:
            for model, status in [("free-mini",403),("free",200),("paid",200),("paid",429)]:
                card.get_by_text("Test "+model, exact=True).click()
                p.get_by_text(f"{name} / {model} · HTTP {status}").wait_for()
                if model=="paid" and status==200:
                    for _ in range(15):
                        p.get_by_text("Refresh usage").click()
                        p.get_by_text("Usage refreshed.",exact=True).wait_for()
                        if "$30 spent" in card.inner_text():
                            break
                    assert "$30 spent" in card.inner_text()
        print(kind, "passed")
        return card

    def disable(card):
        p.once("dialog",lambda dialog:dialog.accept())
        card.get_by_text("Disable",exact=True).click()
        card.get_by_text("inactive",exact=False).wait_for()

    def exercise(card, model, status):
        card.get_by_text("Test "+model, exact=True).click()
        p.locator("#result").get_by_text(f"/ {model} · HTTP {status}").wait_for()

    try:
        role("User")
        p.fill("#account [name=purpose]", "free subset")
        p.fill("#account [name=name]", prefix+"free")
        p.check("#account [name=free]")
        assert p.is_disabled("#account [value=paid]")
        assert p.is_checked("#account [value=free-mini]")
        p.uncheck("#account [value=free-mini]")
        p.locator("#account button").click()
        free = p.locator("article").filter(has_text=prefix+"free")
        free.get_by_text("Mint key").click()
        free.get_by_text("Test free", exact=True).wait_for()
        if "--gateway" in sys.argv:
            exercise(free, "free", 200)
            exercise(free, "free-mini", 403)
            exercise(free, "paid", 403)
        disable(free)
        p.uncheck("#account [name=free]")
        p.fill("#account [name=cap]", "20")
        disable(account("personal"))
        role("Admin")
        p.fill("#policy [name=budget]", "20")
        create("#policy",prefix)
        p.locator("#balances").get_by_text(prefix).wait_for()
        p.select_option("#kind","group")
        p.select_option("#link",label=prefix)
        group=account("group")
        create("#account", prefix+"sibling")
        sibling = p.locator("article").filter(has_text=prefix+"sibling")
        sibling.get_by_text("Mint key").click()
        sibling.get_by_text("Test free", exact=True).wait_for()
        if "--gateway" in sys.argv:
            exercise(sibling,"paid",429)
            exercise(sibling,"free",200)
        disable(sibling)
        role("Manager")
        group.wait_for()
        group.get_by_text("Revoke",exact=True).click()
        p.get_by_text("Revoked.",exact=True).wait_for()
        disable(group)
        role("User")
        assert group.count()==0
        print("manager and visibility passed")
    except Exception:
        print(p.locator("#result").inner_text())
        raise
    finally:
        browser.close()

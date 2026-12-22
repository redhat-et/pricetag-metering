"""Browser regression against the isolated service with the fixture IdP."""
from uuid import uuid4
from playwright.sync_api import sync_playwright, expect

origin = "http://127.0.0.1:18880"
prefix = uuid4().hex[:7]


def login(persona):
    p = browser.new_page()
    p.set_default_timeout(10000)
    p.on("dialog", lambda dialog: dialog.accept())
    p.on("pageerror", lambda e: print("script error:", e.message[:120]))
    p.on("response", lambda r: print("failed", r.status, r.url.split("?")[0]) if r.status >= 400 and "/v1/chat" not in r.url else None)
    p.goto(origin + "/login", wait_until="domcontentloaded")
    p.locator(f'a[href="/oauth/login?persona={persona}"]').click()
    p.locator('a[href="/service-accounts"]').first.click()
    expect(p.locator("#personal")).to_be_enabled(timeout=10000)
    print(persona, "signed in through dashboard")
    return p


def click(label):
    p.get_by_role("button", name=label, exact=True).click()


def submit():
    click("Next")
    expect(p.locator("#review")).to_be_visible()
    click("Submit")


def select_models():
    p.fill("#search", "mini")
    p.check("#free")
    p.fill("#search", "")
    assert p.is_checked('[name=model][value=free]')
    assert p.is_disabled('[name=model][value=paid]')
    if p.locator('[name=model][value=free-mini]').count():
        p.uncheck('[name=model][value=free-mini]')


def create(name, group=False, free=False):
    click("Create for group" if group else "Create for myself")
    p.fill("#name", prefix+name)
    p.fill("#purpose", "Dashboard smoke")
    if group:
        p.fill("#center", "DEV")
        p.locator("#managers label").filter(has_text="manager-user@example.com").locator("input").check()
        p.select_option("#policy", label=prefix)
    elif not free:
        p.fill("#cap", "101")
        expect(p.locator("#capError")).to_contain_text("exceeds")
        p.fill("#cap", "20")
    select_models()
    expect(p.locator("#cap")).to_be_hidden()
    if not free:
        p.uncheck("#free")
        p.check("[name=model][value=paid]")
    if not group:
        click("Next")
        expect(p.locator("#review")).to_contain_text("will use your budget")
        click("Back")
        expect(p.locator("#name")).to_have_value(prefix+name)
    submit()
    expect(p.locator("#title")).to_have_text(prefix+name)


def mint(name="Test"):
    click("Keys")
    click("+ Create key")
    p.fill("#keyName", name)
    click("Create key")
    expect(p.locator("#secret")).to_be_visible()
    expect(p.get_by_role("button",name="Done",exact=True)).to_be_disabled()
    click("Show")
    click("Hide")
    p.check("#keySaved")


def test(model,code):
    click("Test "+model)
    expect(p.locator("#status")).to_contain_text(model+" · HTTP "+str(code))


def manage(name, label="Manage"):
    p.locator("#rows tr").filter(has_text=prefix+name).get_by_role("button", name=label).click()


def finish():
    click("Done")
    expect(p.locator("#secret")).to_have_count(0)
    p.locator("#tabs").get_by_role("button", name="Usage", exact=True).click()
    expect(p.locator("#sheet.wide")).to_be_visible()
    expect(p.locator("#report")).to_contain_text("Recent activity")
    expect(p.locator(".ring")).to_have_count(2)
    p.select_option("#chartMetric","tokens")
    p.select_option("#period","7")
    expect(p.locator("#report")).to_contain_text("Tools")
    p.select_option("#byModel","paid")
    expect(p.locator("#panel")).to_contain_text("$30")
    click("Close")


with sync_playwright() as pw:
    browser = pw.chromium.launch(channel="chrome")
    try:
        p = login("new-user")
        assert not p.locator("#group").is_visible()
        expect(p.locator("#metrics")).not_to_contain_text("Group SA spend")
        expect(p.locator("#metrics")).not_to_contain_text("balance")
        create("free", free=True)
        mint()
        test("free",200)
        test("free-mini",403)
        test("paid",403)
        click("Close")
        create("ci")
        mint()
        test("paid",200)
        test("free",200)
        test("paid",429)
        finish()
        p.locator("#month").fill("2020-01")
        expect(p.locator("#scope")).to_contain_text("2020-01")
        expect(p.locator(".metric").filter(has_text="Personal SA spend").locator("b")).to_have_text("$0.00")
        p.locator("#month").fill(p.locator("#month").get_attribute("max"))
        expect(p.locator("#scope")).not_to_contain_text("2020-01")
        manage("ci")
        mint("Second key")
        test("paid",429)
        test("free",200)
        click("Done")
        click("Overview")
        click("Edit cap")
        p.fill("#cap","0")
        submit()
        expect(p.locator("#title")).to_have_text(prefix+"ci")
        click("Edit models")
        p.check("#free")
        submit()
        expect(p.locator("#panel")).to_contain_text("Free only")
        click("Close")
        user=p
        p=login("admin")
        admin=p
        create("admin-personal",free=True)
        mint()
        test("free",200)
        test("paid",403)
        click("Done")
        click("Overview")
        click("Disable")
        expect(p.locator("#body")).to_contain_text("inactive")
        click("Close")
        click("Create policy")
        p.fill("#name",prefix)
        p.fill("#budget","30")
        p.check("[name=groups][value=GE]")
        p.check("[name=model][value=free]")
        p.check("[name=model][value=paid]")
        submit()
        expect(p.locator("#policies")).to_contain_text(prefix)
        for name,code in [("first",200),("second",429)]:
            create(name,group=True)
            mint()
            test("paid",code)
            test("free",200)
            click("Close")
        click("Refresh")
        expect(p.locator("#policies").get_by_text(prefix,exact=True).locator("../..")).to_contain_text("$30.00 of $30.00")
        p=login("manager-user")
        expect(p.locator("#group")).to_be_hidden()
        expect(p.locator("#metrics")).to_contain_text("Assigned group accounts")
        with p.expect_download() as download:
            click("Export CSV")
        csv=download.value.path().read_text()
        assert prefix+"ci" in csv and prefix+"admin-personal" not in csv
        manage("first")
        expect(p.locator("#panel")).to_contain_text("$30.00 / No SA cap")
        expect(p.locator("#panel")).not_to_contain_text("Budget headroom")
        mint()
        test("free",200)
        click("Done")
        p.get_by_role("button",name="Revoke",exact=True).first.click()
        expect(p.locator("#panel")).to_contain_text("revoked")
        click("Overview")
        click("Disable")
        expect(p.locator("#body")).to_contain_text("inactive")
        click("Close")
        manage("ci","Usage")
        expect(p.locator("#tabs")).not_to_contain_text("Keys")
        account=p.locator("#body code").inner_text().removeprefix("sa:")
        assert p.request.get(origin+"/api/v1/service-accounts/"+account+"/keys").status==403
        click("Close")
        p=admin
        policy=p.locator("#policies").get_by_text(prefix,exact=True).locator("../..")
        policy.get_by_text("Retire",exact=True).click()
        expect(p.locator("#flash")).to_contain_text("blocked")
        policy.get_by_text("Edit policy",exact=True).click()
        p.fill("#budget","50")
        submit()
        expect(policy).to_contain_text("$30.00 of $50.00")
        click("Create policy")
        p.fill("#name",prefix+"-new")
        p.fill("#budget","100")
        p.check("[name=groups][value=GE]")
        p.check("[name=model][value=free]")
        p.check("[name=model][value=paid]")
        submit()
        new_policy=p.locator("#policies").get_by_text(prefix+"-new",exact=True).locator("../..")
        expect(new_policy).to_be_visible()
        manage("second")
        click("Edit group")
        p.fill("#center","DEV-2")
        p.select_option("#policy",label=prefix+"-new")
        p.check("[name=model][value=free]")
        p.check("[name=model][value=paid]")
        submit()
        expect(p.locator("#title")).to_have_text(prefix+"second")
        mint("After relink")
        test("paid",200)
        click("Done")
        expect(p.locator("#secret")).to_have_count(0)
        p.locator("#tabs").get_by_role("button",name="Usage",exact=True).click()
        expect(p.locator("#panel")).to_contain_text("DEV-2")
        expect(policy).to_contain_text("$30.00 of $50.00")
        expect(new_policy).to_contain_text("$30.00 of $100.00")
        click("Overview")
        click("Disable")
        expect(p.locator("#body")).to_contain_text("inactive")
        click("Re-enable")
        expect(p.locator("#body")).to_contain_text("pending")
        click("Disable")
        expect(p.locator("#body")).to_contain_text("inactive")
        click("Close")
        policy.get_by_text("Retire",exact=True).click()
        expect(policy).to_have_count(0)
        new_policy.get_by_text("Retire",exact=True).click()
        expect(new_policy).to_have_count(0)
        p=user
        click("Refresh")
        expect(p.locator("#flash")).to_have_text("Updated.")
        expect(p.locator("#rows")).not_to_contain_text(prefix+"first")
        for name in ["ci","free"]:
            manage(name)
            click("Disable")
            expect(p.locator("#body")).to_contain_text("inactive")
            click("Close")
        print("Personal, free subset, cap, policy, shared group budget, manager, report visibility passed")
    except Exception:
        for page in browser.contexts:
            for tab in page.pages:
                print(tab.url.split("?")[0],tab.locator("#flash,#status").all_text_contents())
        raise
    finally:
        browser.close()

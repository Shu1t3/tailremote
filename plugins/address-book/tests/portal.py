"""Opt-in browser checks against the isolated TLS server from TestPortalBrowser."""
from pathlib import Path
import os
import sys

from playwright.sync_api import sync_playwright, expect

url = sys.argv[1]
screens = os.environ.get("TAILREMOTE_SCREENSHOTS")
errors = []


def screenshot(page, name):
    if screens:
        page.screenshot(path=str(Path(screens) / (name + ".png")))


def button(page, name):
    return page.get_by_role("button", name=name, exact=True)


def login(context):
    page = context.new_page()
    page.set_default_timeout(6000)
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(url)
    expect(page.locator("#login")).to_be_visible()
    screenshot(page, "login")
    page.fill("#secret", "001234")
    button(page, "Войти").click()
    expect(page.locator("#shell")).to_be_visible()
    return page


def folder(page, name):
    button(page, "Новая папка").click()
    page.fill('[name="name"]', name)
    button(page, "Сохранить").click()
    expect(page.locator("#title")).to_have_text(name)


def add(page, name, host, tags):
    button(page, "Добавить компьютер").click()
    page.fill('[name="name"]', name)
    page.fill('[name="host"]', host)
    page.fill('[name="tags"]', tags)
    button(page, "Сохранить").click()
    expect(page.locator("dialog")).not_to_be_visible()
    expect(page.locator("article").filter(has_text=name)).to_be_visible()


def edit(page, name, new_name):
    page.locator("article .info").filter(has_text=name).click()
    button(page, "Изменить").click()
    page.fill('[name="name"]', new_name)


def check_approval(host):
    request = host.evaluate("devicePost('access-requests',{host:'studio.example.ts.net',port:7443})")
    link = url + "/#access=" + request["id"]
    context = host.context.browser.new_context(viewport={"width": 375, "height": 810})
    page = context.new_page()
    page.set_default_timeout(6000)
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.goto(link)
    expect(page.locator("#login")).to_be_visible()
    expect(page.locator("#devicePin")).not_to_be_visible()
    page.fill("#secret", "001234")
    button(page, "Войти").click()
    expect(page.locator("#deviceName")).to_have_text("Mac студии")
    expect(page.locator("#deviceAddress")).to_have_text("https://studio.example.ts.net:7443")
    assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    screenshot(page, "approval-mobile")
    page.set_viewport_size({"width": 1280, "height": 800})
    page.fill("#devicePin", "100000")
    button(page, "Разрешить подключение").click()
    expect(page.locator("#approve .error")).to_contain_text("Неверный PIN")
    expect(page.locator("#devicePin")).to_have_value("")
    page.wait_for_function("navigator.serviceWorker.controller !== null")
    context.set_offline(True)
    page.reload()
    expect(page.locator("#retryApproval")).to_be_visible()
    expect(page.locator("#devicePin")).not_to_be_visible()
    context.set_offline(False)
    button(page, "Повторить запрос").click()
    expect(page.locator("#devicePin")).to_be_visible()
    screenshot(page, "approval")
    page.fill("#devicePin", "009852")
    button(page, "Разрешить подключение").click()
    expect(page.locator("#approvalTitle")).to_have_text("Подключение разрешено")
    expect(page.locator("#devicePin")).not_to_be_visible()
    expect(page).to_have_url(url + "/")
    assert page.evaluate("localStorage.length") == 0
    lease = host.evaluate("id => devicePost('redeem',{requestId:id})", request["id"])
    assert lease["leaseId"]
    host.evaluate("leaseId => devicePost('end',{leaseId,reason:'closed'})", lease["leaseId"])
    page.goto(link)
    expect(page.locator("#approvalTitle")).to_have_text("Запрос недоступен")
    expect(page.locator("#devicePin")).not_to_be_visible()
    context.close()


def check_viewer(host, html):
    # The login HTML comes from the Swift plugin. Simulate only its private
    # browser-facing routes, using the real signed device and TLS portal.
    origin = "https://studio.example.ts.net:7443"
    context = host.context.browser.new_context()
    viewer = context.new_page()
    viewer.on("pageerror", lambda e: errors.append(str(e)))
    state = {}

    def route_host(route):
        path = route.request.url[len(origin):]
        if path == "/":
            route.fulfill(content_type="text/html; charset=utf-8",
                          body="viewer ready" if "leaseId" in state else html)
        elif path == "/api/managed/begin":
            assert route.request.method == "POST"
            state.update(host.evaluate("devicePost('access-requests',{host:'studio.example.ts.net',port:7443})"))
            route.fulfill(json={"portal": url + "/#access=" + state["id"]})
        elif path == "/api/managed/poll":
            grant = host.evaluate("id => devicePost('redeem',{requestId:id})", state["id"])
            state.update(grant)
            route.fulfill(json={"approved": "leaseId" in grant})
        else:
            route.fulfill(status=404)

    context.route(origin + "/**", route_host)
    viewer.goto(origin)
    button(viewer, "Запросить доступ").click()
    expect(viewer.locator("#portal")).to_be_visible()
    screenshot(viewer, "host-login")
    with context.expect_page() as opened:
        viewer.locator("#portal").click()
    portal = opened.value
    portal.fill("#secret", "001234")
    button(portal, "Войти").click()
    portal.fill("#devicePin", "009852")
    button(portal, "Разрешить подключение").click()
    expect(portal.locator("#approvalTitle")).to_have_text("Подключение разрешено")
    viewer.bring_to_front()
    expect(viewer.locator("body")).to_have_text("viewer ready", timeout=10000)
    host.evaluate("leaseId => devicePost('end',{leaseId,reason:'closed'})", state["leaseId"])
    context.close()


def check_registry(page):
    # Exercise the deployed JSON and signature formats using an ephemeral
    # browser key. No native keychain or Tailscale account is involved.
    page.evaluate("""async () => {
      const keys = await crypto.subtle.generateKey('Ed25519', false, ['sign','verify']);
      const b64 = bytes => btoa(String.fromCharCode(...new Uint8Array(bytes)));
      const publicKey = b64(await crypto.subtle.exportKey('raw', keys.publicKey));
      const send = async (path, data) => {
        const stamp = String(Math.floor(Date.now()/1000)), nonce = crypto.randomUUID();
        const body = JSON.stringify(data);
        const message = new TextEncoder().encode(['POST',path,stamp,nonce,body].join('\\n'));
        const signature = b64(await crypto.subtle.sign('Ed25519',keys.privateKey,message));
        const response = await fetch(path,{method:'POST',credentials:'omit',body,headers:{
          'Content-Type':'application/json','X-Device-Time':stamp,
          'X-Device-Nonce':nonce,'X-Device-Signature':signature
        }});
        if (!response.ok) throw Error(await response.text());
        return response.json();
      };
      const device = await send('/api/v1/devices', {
        secret:'001234', publicKey, name:'Mac студии', platform:'macos', version:'3.0',
        host:'studio.example.ts.net', port:7443
      });
      window.devicePost = (action, data) => send('/api/v1/devices/'+device.id+'/'+action,data);
    }""")
    button(page, "Обновить книгу").click()
    card = page.locator("article").filter(has_text="Mac студии")
    expect(card).to_contain_text("Ожидает назначения PIN")
    expect(card.locator("a")).to_have_count(0)
    page.evaluate("devicePost('pin',{pin:'009852',confirmation:'009852'})")
    button(page, "Обновить книгу").click()
    expect(card.locator("a")).to_have_count(1)
    check_approval(page)
    if os.getenv("TAILREMOTE_MANAGED_HTML"):
        check_viewer(page, Path(os.environ["TAILREMOTE_MANAGED_HTML"]).read_text())
    card.locator(".info").click()
    button(page, "Изменить").click()
    expect(page.locator('[name="host"]')).to_be_disabled()
    button(page, "Удалить").click()
    button(page, "Удалить").click()
    expect(card).to_have_count(0)
    page.locator('[data-section="devices"]').click()
    page.locator("[data-device]").click()
    page.locator("#linkDevice").click()
    page.locator("#save").click()
    expect(card).to_have_count(1)
    page.evaluate("devicePost('heartbeat',{host:'new.example.ts.net',port:7443,version:'3.1'})")
    button(page, "Обновить книгу").click()
    expect(card).to_contain_text("Новый адрес на проверке")
    page.locator('[data-section="devices"]').click()
    expect(page.locator("[data-device]")).to_contain_text("Есть связь с сервером")
    expect(page.locator("#toast")).not_to_be_visible()
    screenshot(page, "devices")
    page.locator("[data-device]").click()
    expect(page.locator("dialog")).to_contain_text("new.example.ts.net")
    page.evaluate("devicePost('revoke',{})")
    button(page, "Закрыть").click()
    button(page, "Обновить книгу").click()
    expect(page.locator("[data-device]")).to_contain_text("Регистрация отозвана")
    page.locator('[data-section="all"]').first.click()
    expect(card.locator("a")).to_have_count(0)


def check_server_card(first, second, code):
    formatted = " ".join(code[i:i+4] for i in range(0, 12, 4))
    card = first.locator("article").filter(has_text=formatted)
    expect(card).to_contain_text("macOS")
    expect(card).to_contain_text("В сети")
    expect(card.locator("a")).to_have_attribute("href", "/viewer/#connect=" + code)
    first.fill("#query", code)
    expect(card).to_be_visible()
    card.locator(".star").click()
    expect(card.locator(".star")).to_have_attribute("aria-pressed", "true")
    first.fill("#query", "")
    folder(first, "Хосты")
    first.locator('[data-section="all"]').first.click()
    edit(first, "Mac", "Mac для пилота")
    expect(first.locator('[name="host"]')).to_have_count(0)
    first.select_option('[name="folderId"]', label="Хосты")
    first.fill('[name="tags"]', "Лаборатория, macOS")
    first.fill('[name="note"]', "Заметка")
    button(first, "Сохранить").click()
    expect(first.locator("dialog")).not_to_be_visible()
    button(second, "Обновить книгу").click()
    expect(second.locator("article")).to_contain_text("Mac для пилота")
    expect(second.locator("article")).to_contain_text("Лаборатория")
    expect(second.locator("article footer")).to_contain_text("Хосты")
    second.locator('[data-section="devices"]').click()
    second.locator('[data-device]').click()
    expect(second.locator("dialog")).to_contain_text("Заметка")
    expect(second.locator("dialog a")).to_have_attribute("href", "/viewer/#connect=" + code)
    button(second, "Закрыть").click()
    assert code not in (first.evaluate("localStorage.getItem('tailremote.book.v1.snapshot')") or "")
    # A heartbeat change must update the card even when the book cursor stays unchanged.
    data = first.evaluate("fetch('/api/v2/devices').then(r => r.json())")
    data["devices"][0]["state"] = "offline"
    first.route("**/api/v2/devices", lambda route: route.fulfill(json=data))
    first.bring_to_front()
    expect(card).to_contain_text("Не в сети", timeout=11000)
    expect(card.locator("a")).to_have_count(0)


with sync_playwright() as pw:
    browser = pw.chromium.launch(
        channel=os.getenv("TAILREMOTE_CHROME_CHANNEL"),
        args=["--ignore-certificate-errors-spki-list=" + sys.argv[2]],
    )
    a = browser.new_context()
    b = browser.new_context()
    first, second = login(a), login(b)
    if len(sys.argv) > 3 and sys.argv[3]:
        check_server_card(first, second, sys.argv[3])
        assert not errors, errors
        browser.close()
        sys.exit(0)
    folder(first, "Офис")
    folder(first, "Студия")
    add(first, "Монтаж", "studio.example.ts.net", "Видео, macOS")
    expect(second.locator("article")).to_have_count(1, timeout=10000)
    button(first, "В избранное").click()
    expect(second.locator(".star")).to_have_attribute("aria-pressed", "false")
    edit(first, "Монтаж", "Монтаж 01")
    edit(second, "Монтаж", "Монтаж 02")
    button(first, "Сохранить").click()
    expect(first.locator("article")).to_contain_text("Монтаж 01")
    button(second, "Сохранить").click()
    expect(second.locator("#conflict")).to_contain_text("Монтаж 01")
    expect(second.locator("#conflict")).to_contain_text("Монтаж 02")
    screenshot(second, "conflict")
    button(second, "Сохранить мою").click()
    expect(first.locator("article")).to_contain_text("Монтаж 02", timeout=10000)
    button(first, "Изменить папку").click()
    button(first, "Удалить").click()
    expect(first.locator("#move")).to_be_visible()
    button(first, "Удалить").click()
    expect(first.locator("article footer")).to_contain_text("Офис")
    add(first, "Рабочий ноутбук", "laptop.example.ts.net", "Windows")
    add(first, "Сервер сборки", "192.168.10.23", "Linux, Тестирование")
    first.fill("#query", "linux")
    expect(first.locator("article")).to_have_count(1)
    first.fill("#query", "")
    expect(first.locator("article")).to_have_count(3)
    first.locator("#title").click()
    expect(first.locator("#toast")).not_to_be_visible()
    screenshot(first, "desktop")
    button(first, "Список").click()
    expect(first.locator("#results")).to_have_class("list")
    button(first, "Карточки").click()
    first.set_viewport_size({"width": 375, "height": 810})
    screenshot(first, "mobile")
    assert first.evaluate("document.documentElement.scrollWidth <= window.innerWidth")
    button(first, "Меню").click()
    first.locator('[data-section="favorites"]').click()
    expect(first.locator("article")).to_have_count(1)
    expect(first.locator("article a")).to_have_attribute("href", "https://studio.example.ts.net:7443")
    a.route("https://studio.example.ts.net:7443/**", lambda route: route.fulfill(body="Test host"))
    with first.expect_popup() as popup:
        first.locator("article a").click()
    popup.value.close()
    button(first, "Меню").click()
    first.locator('[data-section="recent"]').click()
    expect(first.locator("article")).to_have_count(1)
    first.wait_for_function("navigator.serviceWorker.controller !== null")
    a.set_offline(True)
    first.reload()
    expect(first.locator("#offline")).to_be_visible()
    expect(first.locator("article")).to_have_count(3)
    expect(first.locator("#newEntry")).to_be_disabled()
    a.set_offline(False)
    expect(first.locator("#offline")).not_to_be_visible(timeout=10000)
    button(first, "Меню").click()
    button(first, "Выйти").click()
    expect(first.locator("#login")).to_be_visible()
    assert first.evaluate("localStorage.getItem('tailremote.book.v1.snapshot')") is None
    second.locator('[data-section="all"]').first.click()
    button(second, "Обновить книгу").click()
    second.locator("article .info").filter(has_text="Сервер сборки").click()
    button(second, "Изменить").click()
    button(second, "Удалить").click()
    button(second, "Удалить").click()
    expect(second.locator("article")).to_have_count(2)
    check_registry(second)
    assert not errors, errors
    browser.close()

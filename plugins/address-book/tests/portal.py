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


with sync_playwright() as pw:
    browser = pw.chromium.launch(
        channel=os.getenv("TAILREMOTE_CHROME_CHANNEL"),
        args=["--ignore-certificate-errors-spki-list=" + sys.argv[2]],
    )
    a = browser.new_context()
    b = browser.new_context()
    first, second = login(a), login(b)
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

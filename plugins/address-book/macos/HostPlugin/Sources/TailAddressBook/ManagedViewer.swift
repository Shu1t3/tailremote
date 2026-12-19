import Foundation

/// Served only by a managed host. No viewer code or status is sent before approval.
public enum ManagedViewer {
    public static let loginPage = Data("""
    <!doctype html>
    <html lang="ru"><head>
    <meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
    <meta name="referrer" content="no-referrer">
    <title>TailRemote · Подключение</title>
    <style>
    *{box-sizing:border-box}body{margin:0;display:grid;place-items:center;min-height:100svh;
    background:#f4f6fa;color:#17233b;font:16px/1.5 system-ui,sans-serif}
    main{margin:16px;max-width:440px;padding:32px;background:white;border-radius:20px;
    box-shadow:0 12px 42px #20305012}strong{color:#2358c8}h1{font-size:26px;line-height:1.2}
    p{color:#495873;overflow-wrap:anywhere}button,a{font:inherit;font-weight:600;background:#2156c4;
    border:none;color:white;text-decoration:none;padding:12px 18px;border-radius:10px;cursor:pointer}
    button:disabled{opacity:.6}a:not([hidden]){display:inline-block}
    </style></head>
    <body><main><strong>TailRemote</strong><h1>Подтвердите подключение</h1>
    <p id="host"></p><p id="info" role="status">Для доступа понадобится PIN этого компьютера.</p>
    <button id="begin">Запросить доступ</button>
    <a id="portal" target="_blank" rel="noopener noreferrer" hidden>Открыть адресную книгу ↗</a></main>
    <script>
    const host = document.querySelector('#host'), info = document.querySelector('#info');
    const begin = document.querySelector('#begin'), portal = document.querySelector('#portal');
    host.textContent = location.host;
    async function post(action) {
      const r = await fetch('/api/managed/' + action, {method:'POST', cache:'no-store', redirect:'error'});
      if (!r.ok) throw Error();
      return r.json();
    }
    begin.onclick = async () => {
      begin.disabled = true;
      info.textContent = 'Запрашиваем доступ…';
      try {
        const url = new URL((await post('begin')).portal);
        if (url.protocol !== 'https:') throw Error();
        portal.href = url.href;
        portal.hidden = false;
        begin.hidden = true;
        info.textContent = 'Откройте книгу в новой вкладке, введите PIN и вернитесь сюда. Запрос действует две минуты.';
        const until = Date.now() + 120000;
        while (Date.now() < until) {
          await new Promise(resolve => setTimeout(resolve, 2000));
          if ((await post('poll')).approved) { location.reload(); return; }
        }
      } catch {}
      portal.hidden = true;
      info.textContent = 'Нет подтверждения. Проверьте связь с сервером и повторите запрос.';
      begin.hidden = begin.disabled = false;
    };
    </script></body></html>
    """.utf8)

    // The host enforces expiration even with JS disabled or the tab suspended.
    public static func page(_ body: Data) -> Data? {
        guard var html = String(data: body, encoding: .utf8), let pos = html.range(of: "<script") else { return nil }
        html.insert(contentsOf: """
        <script>
        (() => {
          async function check() {
            try {
              const r = await fetch('/api/managed/current', {cache:'no-store'});
              if (r.status === 403) { location.reload(); return; }
            } catch {}
            setTimeout(check, 5000);
          }
          setTimeout(check, 5000);
        })();
        </script>
        """, at: pos.lowerBound)
        return Data(html.utf8)
    }

    public static func status(_ data: Data) throws -> Data {
        guard let fields = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw DeviceError.invalidResponse
        }
        let allowed = ["name", "platform", "sameDevice", "screenRecording", "accessibility", "displays", "codecs"]
        var result = fields.filter { allowed.contains($0.key) }
        result["localSettings"] = false
        result["virtualDisplays"] = false
        result["sessions"] = [String]()
        return try JSONSerialization.data(withJSONObject: result)
    }

    public static func allowedOffer(_ body: Data) -> Bool {
        guard let json = try? JSONSerialization.jsonObject(with: body) as? [String: Any] else { return false }
        return ["switchDirection", "trace"].allSatisfy { json[$0] == nil || json[$0] as? Bool == false }
    }
}

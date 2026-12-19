import AppKit
import Security

@MainActor
public final class DeviceRegistration: NSObject {
    private let address: () -> URL?
    private var heartbeat: Task<Void, Never>?
    private var interaction: Task<Void, Never>?
    private var status = "Связь ещё не проверена"

    private let marker: URL
    private let shutdown: () async -> Void
    private let invalidate: () async -> Void
    private var managed: Bool {
        var info = stat()
        return lstat(marker.path, &info) == 0 || errno != ENOENT
    }

    public init(marker: URL, shutdown: @escaping () async -> Void,
                invalidate: @escaping () async -> Void, address: @escaping () -> URL?) {
        self.invalidate = invalidate
        self.marker = marker
        self.shutdown = shutdown
        self.address = address
    }

    public func start() {
        guard heartbeat == nil, interaction == nil else { return }
        heartbeat = Task { [weak self] in
            guard let self else { return }
            do {
                guard let binding = try DeviceKey.load(), let id = binding.id else { return }
                let api = try binding.client()
                var retry = 5
                while !Task.isCancelled {
                    let seconds: Int
                    do {
                        let device = try await report(api, id)
                        try Task.checkCancellation()
                        if !device.pinSet || device.pendingHost != nil { await invalidate() }
                        status = device.pinSet ? "Есть связь с сервером" : "Ожидает назначения PIN"
                        retry = 5
                        seconds = 30
                    } catch DeviceError.rejected("device_revoked") {
                        await invalidate()
                        status = "Регистрация отозвана"
                        return
                    } catch {
                        try Task.checkCancellation()
                        status = Self.message(error)
                        seconds = retry + Int.random(in: 0...5)
                        retry = min(retry * 2, 300)
                    }
                    try await Task.sleep(for: .seconds(seconds))
                }
            } catch {
                if !Task.isCancelled { status = Self.message(error) }
            }
        }
    }

    public func stop() {
        heartbeat?.cancel()
        heartbeat = nil
        interaction?.cancel()
        interaction = nil
    }

    public func addMenuItem(to menu: NSMenu) {
        let item = menu.addItem(withTitle: "Адресная книга…", action: #selector(open), keyEquivalent: "")
        item.target = self
        item.toolTip = status
        menu.addItem(withTitle: managed ? "Снять обязательный контроль…" : "Включить обязательный контроль…",
                     action: #selector(changeMode), keyEquivalent: "").target = self
    }

    // A portal login alone must never turn off host enforcement.
    private func authorizeAdmin() -> Bool {
        "system.privilege.admin".withCString { right in
            var item = AuthorizationItem(name: right, valueLength: 0, value: nil, flags: 0)
            return withUnsafeMutablePointer(to: &item) { pointer in
                var rights = AuthorizationRights(count: 1, items: pointer)
                var auth: AuthorizationRef?
                guard AuthorizationCreate(&rights, nil, [.interactionAllowed, .extendRights], &auth) == errAuthorizationSuccess,
                      let auth else { return false }
                AuthorizationFree(auth, [.destroyRights])
                return true
            }
        }
    }

    @objc private func changeMode() {
        guard interaction == nil else { return }
        heartbeat?.cancel()
        heartbeat = nil
        interaction = Task {
            defer {
                interaction = nil
                if !Task.isCancelled { start() }
            }
            do {
                if managed { try await disableControl() }
                else { try await enableControl() }
            } catch {
                prompt("Не удалось изменить режим", Self.message(error))
            }
        }
    }

    private func enableControl() async throws {
        guard let host = address() else { throw DeviceError.invalidHost }
        let test = ManagedAccess { _ in }
        let login = try await test.begin(origin: host.absoluteString)
        defer { Task { await test.cancel(cookie: login.cookie) } }
        guard NSWorkspace.shared.open(login.portal) else { throw DeviceError.invalidOrigin }
        guard prompt("Проверьте вход в браузере",
                     "Подтвердите запрос с помощью PIN этого Mac в адресной книге. Затем вернитесь сюда.",
                     buttons: ["Проверить", "Отмена"]) == 0 else { return }
        guard try await test.poll(cookie: login.cookie) else {
            prompt("Нет подтверждения", "Повторите проверку и дождитесь подтверждения в браузере.")
            return
        }
        guard prompt("Включить обязательный контроль?",
                     "Все подключения завершатся. Запустите TailRemote снова. Для удалённого входа потребуются Tailscale HTTPS, сервер и PIN. Ссылки LAN перестанут работать.",
                     buttons: ["Отмена", "Включить и выйти"]) == 1, authorizeAdmin() else { return }
        guard host == address(), await test.reserve(cookie: login.cookie, origin: host.absoluteString) != nil
        else { throw DeviceError.rejected("access_denied") }
        try FileManager.default.createDirectory(at: marker.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data("managed-v1".utf8).write(to: marker, options: .withoutOverwriting)
        await test.cancel(cookie: login.cookie)
        await shutdown()
        NSApp.terminate(nil)
    }

    private func disableControl() async throws {
        guard prompt("Снять обязательный контроль?",
                     "Регистрация будет отозвана, локальный ключ удалён, сеансы завершены. Запустите TailRemote снова для возврата к штатному входу, включая настроенные ссылки LAN.",
                     buttons: ["Отмена", "Снять контроль и выйти"]) == 1, authorizeAdmin() else { return }
        let key = try DeviceKey.load()
        var emergency = true
        if let key, let id = key.id {
            do {
                let api = try key.client()
                let result = try await api.send(api.request("/\(id)/revoke", body: [:]))
                emergency = result.id != id || !result.revoked
            } catch DeviceError.rejected("device_revoked") { emergency = false }
            catch { emergency = true }
        }
        if emergency {
            let id = key?.id ?? "неизвестен"
            guard prompt("Отзыв не подтверждён",
                         "ID регистрации: \(id). После восстановления связи проверьте отзыв на сервере. Локальное снятие контроля будет записано в журнал.",
                         buttons: ["Отмена", "Снять локально"]) == 1 else { return }
            let record = "\(Date().ISO8601Format()) local-recovery \(id)\n"
            try Data(record.utf8).write(to: marker.appendingPathExtension("recovery-" + UUID().uuidString),
                                        options: .withoutOverwriting)
        }
        try DeviceKey.remove()
        try FileManager.default.removeItem(at: marker)
        await shutdown()
        NSApp.terminate(nil)
    }

    private func report(_ api: DeviceAPI, _ id: String) async throws -> RegisteredDevice {
        let request = try api.request("/\(id)/heartbeat", body: DeviceAPI.address(address()))
        let device = try await api.send(request)
        guard device.id == id else { throw DeviceError.invalidResponse }
        if device.revoked { throw DeviceError.rejected("device_revoked") }
        return device
    }

    @objc private func open() {
        guard interaction == nil else { return }
        heartbeat?.cancel()
        heartbeat = nil
        interaction = Task {
            defer {
                interaction = nil
                if !Task.isCancelled { start() }
            }
            do {
                let binding = try DeviceKey.load()
                if let binding, let id = binding.id {
                    let api = try binding.client()
                    do {
                        let device = try await report(api, id)
                        try Task.checkCancellation()
                        try await manage(api, device)
                    } catch DeviceError.rejected("device_revoked") {
                        await invalidate()
                        if managed {
                            prompt("Регистрация отозвана", "Доступ заблокирован. Для замены регистрации сначала снимите обязательный контроль на этом Mac.")
                            return
                        }
                        if prompt("Регистрация отозвана", "Удалить локальную привязку к \(api.origin)?",
                                  buttons: ["Отмена", "Удалить"]) == 1 {
                            try DeviceKey.remove()
                            status = "Не зарегистрирован"
                        }
                    }
                } else {
                    guard !managed else {
                        prompt("Нет привязки", "Удалённый доступ заблокирован. Для новой регистрации сначала снимите обязательный контроль.")
                        return
                    }
                    try await register(binding)
                }
            } catch {
                if !Task.isCancelled { prompt("Адресная книга", Self.message(error)) }
            }
        }
    }

    private func register(_ previous: DeviceKey?) async throws {
        let endpoint = try DeviceAPI.address(address())
        let server = NSTextField(string: previous?.origin ?? "")
        server.placeholderString = "https://book.example.ts.net"
        let name = NSTextField(string: Host.current().localizedName ?? "Mac")
        let secret = NSSecureTextField()
        let choice = prompt("Добавить этот Mac", "Регистрация не меняет правила доступа к рабочему столу.",
                            buttons: ["Добавить", "Отмена"],
                            fields: [("Адрес сервера", server), ("Имя компьютера", name), ("Пароль или PIN сервера", secret)])
        guard choice == 0 else { return }
        let origin = try DeviceAPI.origin(server.stringValue)
        let title = name.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !title.isEmpty, !secret.stringValue.isEmpty else { throw DeviceError.rejected("invalid_body") }
        var binding = previous.flatMap { $0.origin == origin ? $0 : nil } ?? DeviceKey(origin: origin)
        try binding.save()
        let api = try binding.client()
        let request = try api.enrollment(endpoint, name: title, secret: secret.stringValue)
        secret.stringValue = ""
        let device = try await api.send(request)
        binding.id = device.id
        try binding.save()
        try Task.checkCancellation()
        if !device.pinSet { try await assignPIN(api, device) }
        else { try await manage(api, device) }
    }

    private func manage(_ api: DeviceAPI, _ device: RegisteredDevice) async throws {
        var info = "\(api.origin)\n\(device.host):\(device.port)\nID: \(device.id)\nЕсть связь с сервером. "
        info += device.pinSet ? "PIN назначен." : "Ожидает назначения PIN."
        if let pending = device.pendingHost {
            info += "\nНовый адрес \(pending) ожидает подтверждения."
        }
        let choice = prompt(device.name, info, buttons: [
            device.pinSet ? "Сменить PIN" : "Назначить PIN", "Закрыть", "Отозвать…"
        ])
        if choice == 0 {
            try await assignPIN(api, device)
        } else if choice == 2,
                  prompt("Отозвать регистрацию?", "Запись станет недоступна в книге. Для повторной регистрации потребуется подтверждение администратора.",
                         buttons: ["Отмена", "Отозвать"]) == 1 {
            let response = try await api.send(api.request("/\(device.id)/revoke", body: [:]))
            guard response.id == device.id && response.revoked else { throw DeviceError.invalidResponse }
            await invalidate()
            if !managed { try DeviceKey.remove() }
            status = "Регистрация отозвана"
        }
    }

    private func assignPIN(_ api: DeviceAPI, _ device: RegisteredDevice) async throws {
        let current = NSSecureTextField()
        let pin = NSSecureTextField()
        let confirmation = NSSecureTextField()
        var fields: [(String, NSTextField)] = [("Новый PIN", pin), ("Повторите PIN", confirmation)]
        if device.pinSet { fields.insert(("Текущий PIN", current), at: 0) }
        var info = "Введите шесть цифр. Можно начать с нуля."
        while !Task.isCancelled {
            let choice = prompt(device.pinSet ? "Смените PIN клиента" : "Назначьте PIN клиента",
                                info, buttons: ["Сохранить", "Отмена"], fields: fields)
            guard choice == 0 else { return }
            do {
                let body = try DeviceAPI.pin(pin.stringValue, confirmation.stringValue,
                                             current: device.pinSet ? current.stringValue : nil)
                for (_, field) in fields { field.stringValue = "" }
                let saved = try await api.send(api.request("/\(device.id)/pin", body: body))
                guard saved.id == device.id, saved.pinSet else { throw DeviceError.invalidResponse }
                await invalidate()
                prompt("PIN сохранён", managed
                    ? "Для следующего подключения используйте новый PIN. Прежние разрешения отозваны."
                    : "Для проверки PIN при подключении выберите «Включить обязательный контроль…» в меню TailRemote.")
                return
            } catch DeviceError.invalidPIN {
                info = Self.message(DeviceError.invalidPIN)
            }
        }
    }

    @discardableResult
    private func prompt(_ title: String, _ detail: String, buttons: [String] = ["OK"],
                        fields: [(String, NSTextField)] = []) -> Int {
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = detail
        for button in buttons { alert.addButton(withTitle: button) }
        if let cancel = alert.buttons.first(where: { ["Отмена", "Закрыть"].contains($0.title) }) {
            cancel.keyEquivalent = "\u{1b}"
        }
        if !fields.isEmpty {
            let view = NSView(frame: NSRect(x: 0, y: 0, width: 330, height: fields.count * 58))
            for (index, row) in fields.enumerated() {
                let y = CGFloat(fields.count - index - 1) * 58
                let label = NSTextField(labelWithString: row.0)
                label.frame = NSRect(x: 0, y: y + 32, width: 330, height: 20)
                row.1.frame = NSRect(x: 0, y: y + 4, width: 330, height: 24)
                row.1.setAccessibilityLabel(row.0)
                view.addSubview(label)
                view.addSubview(row.1)
            }
            alert.accessoryView = view
            alert.window.initialFirstResponder = fields.first?.1
        }
        NSApp.activate(ignoringOtherApps: true)
        return alert.runModal().rawValue - NSApplication.ModalResponse.alertFirstButtonReturn.rawValue
    }

    private static func message(_ error: Error) -> String {
        switch error {
        case DeviceError.invalidHost: return "Сначала подключите этот Mac к Tailscale через HTTPS."
        case DeviceError.invalidOrigin: return "Укажите адрес сервера HTTPS без пути, параметров и пароля."
        case DeviceError.invalidPIN, DeviceError.rejected("invalid_pin"):
            return "PIN должен содержать шесть цифр. Проверьте повторный ввод."
        case DeviceError.keychain: return "Нет доступа к ключу устройства в связке ключей macOS."
        case DeviceError.rejected("unauthorized"): return "Проверьте пароль сервера или текущий PIN."
        case DeviceError.rejected("address_in_use"): return "Этот адрес уже зарегистрирован. Обратитесь к администратору."
        case DeviceError.rejected("rate_limited"): return "Слишком много попыток. Повторите позже."
        case DeviceError.rejected("device_revoked"): return "Регистрация отозвана."
        case DeviceError.rejected("access_denied"): return "Проверьте PIN, подтверждение адреса и срок запроса."
        case DeviceError.rejected("not_found"): return "Обновите сервер адресной книги."
        case DeviceError.rejected: return "Сервер отклонил запрос. Проверьте введённые данные."
        default: return "Не удалось связаться с сервером. Проверьте HTTPS и повторите попытку."
        }
    }
}

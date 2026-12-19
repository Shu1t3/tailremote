import AppKit
import Security

@MainActor
public final class DeviceRegistration: NSObject {
    private let address: () -> URL?
    private var heartbeat: Task<Void, Never>?
    private var interaction: Task<Void, Never>?
    private var status = "Связь ещё не проверена"

    public let independent = IndependentHost()
    private let launchMode: DeviceMode
    public var serverMode: Bool { launchMode.requiresServerMode }
    public nonisolated static func requiresServerMode(_ marker: URL) -> Bool {
        DeviceMode.read(marker).requiresServerMode
    }
    private var registered: ServerDevice?
    public var serverStatus: String {
        guard let device = registered else { return status }
        let state: String
        if device.revoked || independent.revoked { state = "Регистрация отозвана" }
        else if !device.pinSet { state = "Ожидает назначения PIN" }
        else if !independent.online { state = "Нет связи с сервером" }
        else if launchMode == .active { state = independent.route ?? "В сети" }
        else { state = independent.probed ? "Проверка пройдена" : "Контроль не включён" }
        return "ID \(device.formattedID) · \(state)"
    }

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
        launchMode = DeviceMode.read(marker)
        self.shutdown = shutdown
        self.address = address
    }

    public func start() {
        guard heartbeat == nil, interaction == nil else { return }
        if serverMode {
            do { try startServer() } catch { status = Self.message(error) }
            return
        }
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
        independent.stop()
        heartbeat?.cancel()
        heartbeat = nil
        interaction?.cancel()
        interaction = nil
    }

    public func addMenuItem(to menu: NSMenu) {
        if launchMode == .legacy {
            menu.addItem(withTitle: "Перенести регистрацию…", action: #selector(migrate), keyEquivalent: "").target = self
        }
        if serverMode, launchMode != .blocked, (try? ServerBinding.store.load()?.migration) != nil {
            menu.addItem(withTitle: "Вернуть регистрацию Tailscale…", action: #selector(rollbackMigration), keyEquivalent: "").target = self
        }
        if serverMode || !managed {
            menu.addItem(withTitle: "Сервер без Tailscale…", action: #selector(openServer), keyEquivalent: "").target = self
        }
        if serverMode {
            if launchMode == .moving || launchMode == .returning { return }
            menu.addItem(withTitle: "Отключить серверный режим…", action: #selector(changeMode), keyEquivalent: "").target = self
            return
        }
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
                if serverMode || managed { try await disableControl() }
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
        var emergency = true
        var recoveryID = "неизвестен"
        if serverMode {
            independent.stop()
            registered = nil
            if let binding = try ServerBinding.store.load() {
                if let device = binding.device {
                    recoveryID = device.id
                    do {
                        let api = try binding.key.client()
                        let request = try api.request("/\(device.id)/revoke", body: [:], server: true)
                        let response = try await api.sendServer(request, previous: device)
                        emergency = !response.revoked
                    } catch DeviceError.rejected("device_revoked") { emergency = false }
                    catch { emergency = true }
                }
            } else if launchMode == .pending { emergency = false }
        } else if let key = try DeviceKey.load(), let id = key.id {
            recoveryID = id
            do {
                let api = try key.client()
                let result = try await api.send(api.request("/\(id)/revoke", body: [:]))
                emergency = result.id != id || !result.revoked
            } catch DeviceError.rejected("device_revoked") { emergency = false }
            catch { emergency = true }
        }
        if emergency {
            let id = recoveryID
            guard prompt("Отзыв не подтверждён",
                         "ID регистрации: \(id). После восстановления связи проверьте отзыв на сервере. Локальное снятие контроля будет записано в журнал.",
                         buttons: ["Отмена", "Снять локально"]) == 1 else { return }
            let record = "\(Date().ISO8601Format()) local-recovery \(id)\n"
            try Data(record.utf8).write(to: marker.appendingPathExtension("recovery-" + UUID().uuidString),
                                        options: .withoutOverwriting)
        }
        if serverMode { try ServerBinding.store.remove() } else { try DeviceKey.remove() }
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
        guard let body = try promptPIN(pinSet: device.pinSet) else { return }
        let saved = try await api.send(api.request("/\(device.id)/pin", body: body))
        guard saved.id == device.id, saved.pinSet else { throw DeviceError.invalidResponse }
        await invalidate()
        prompt("PIN сохранён", managed
            ? "Для следующего подключения используйте новый PIN. Прежние разрешения отозваны."
            : "Для проверки PIN при подключении выберите «Включить обязательный контроль…» в меню TailRemote.")
    }

    private func promptPIN(pinSet: Bool) throws -> [String: Any]? {
        let current = NSSecureTextField()
        let pin = NSSecureTextField()
        let confirmation = NSSecureTextField()
        var fields: [(String, NSTextField)] = [("Новый PIN", pin), ("Повторите PIN", confirmation)]
        if pinSet { fields.insert(("Текущий PIN", current), at: 0) }
        var info = "Введите шесть цифр. Можно начать с нуля."
        while !Task.isCancelled {
            let choice = prompt(pinSet ? "Смените PIN клиента" : "Назначьте PIN клиента",
                                info, buttons: ["Сохранить", "Отмена"], fields: fields)
            guard choice == 0 else { return nil }
            do {
                let body = try DeviceAPI.pin(pin.stringValue, confirmation.stringValue,
                                             current: pinSet ? current.stringValue : nil)
                for (_, field) in fields { field.stringValue = "" }
                return body
            } catch DeviceError.invalidPIN {
                info = Self.message(DeviceError.invalidPIN)
            }
        }
        return nil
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
        case DeviceError.rejected("migration_unavailable"): return "Проверьте резервную копию, ключ, PIN и регистрацию этого Mac. Отозванную регистрацию переносить нельзя."
        case DeviceError.invalidHost: return "Сначала подключите этот Mac к Tailscale через HTTPS."
        case DeviceError.invalidOrigin: return "Укажите адрес сервера HTTPS без пути, параметров и пароля."
        case DeviceError.invalidPIN, DeviceError.rejected("invalid_pin"):
            return "PIN должен содержать шесть цифр. Проверьте повторный ввод."
        case DeviceError.keychain: return "Нет доступа к ключу устройства в связке ключей macOS."
        case DeviceError.rejected("offline"): return "Нет связи с сервером. Повторите после подключения."
        case DeviceError.rejected("unsupported_version"): return "Обновите сервер и включите поддержку подключений по ID."
        case BookAPI.Failure.status(401), DeviceError.rejected("unauthorized"): return "Проверьте пароль сервера или текущий PIN."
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

extension DeviceRegistration {
    private func startServer() throws {
        guard launchMode != .blocked, DeviceMode.read(marker) == launchMode else {
            status = "Повреждён режим доступа. Вход заблокирован."
            return
        }
        if launchMode == .moving || launchMode == .returning {
            status = "Перенос не завершён. Управление заблокировано."
            return
        }
        guard let binding = try ServerBinding.store.load(), let device = binding.device else {
            status = launchMode == .pending ? "Добавьте Mac на сервер" : "Нет ключа. Вход заблокирован."
            return
        }
        let api = try binding.key.client()
        guard launchMode != .active || binding.approved else {
            status = "Нет подтверждения режима. Вход заблокирован."
            return
        }
        registered = try device.validated(previous: nil)
        guard device.pinSet, !device.revoked else { return }
        independent.connect(origin: api.origin, id: device.id, seed: api.key.rawRepresentation, control: launchMode == .active)
    }

    @objc public func openServer() {
        guard interaction == nil else { return }
        interaction = Task {
            defer { interaction = nil }
            do {
                guard DeviceMode.read(marker) == launchMode, launchMode != .blocked else {
                    prompt("Вход заблокирован", "Состояние режима недоступно. Проверьте регистрацию или отключите режим через меню.")
                    return
                }
                if !serverMode {
                    guard !managed, try DeviceKey.load() == nil else {
                        prompt("Есть регистрация Tailscale", "Она сохранена без изменений. Для переноса используйте процедуру миграции.")
                        return
                    }
                    guard prompt("Перейти в серверный режим?",
                                 "Удалённые сеансы завершатся. После повторного запуска выберите «Сервер без Tailscale…», чтобы добавить Mac. Вход через LAN и Tailscale будет закрыт.",
                                 buttons: ["Отмена", "Перейти и выйти"]) == 1, authorizeAdmin() else { return }
                    try FileManager.default.createDirectory(at: marker.deletingLastPathComponent(), withIntermediateDirectories: true)
                    try Data(DeviceMode.pending.rawValue.utf8).write(to: marker, options: .withoutOverwriting)
                    await exitForModeChange()
                    return
                }
                if launchMode == .moving { try await resumeMigration(); return }
                if launchMode == .returning { try await restoreLegacy(); return }
                let previous = try ServerBinding.store.load()
                if let previous, let device = previous.device {
                    if registered == nil { try startServer() }
                    try await manageServer(previous, device)
                } else if launchMode == .pending {
                    try await enrollServer(previous)
                } else {
                    prompt("Вход заблокирован", "Ключ утрачен. Для повторной регистрации отключите серверный режим через меню.")
                }
            } catch DeviceError.rejected("device_revoked") {
                independent.stop()
                registered = nil
                status = "Регистрация отозвана"
                prompt(status, "Для новой регистрации отключите серверный режим через меню.")
            } catch {
                if !Task.isCancelled { prompt("Сервер без Tailscale", Self.message(error)) }
            }
        }
    }

    private func exitForModeChange() async {
        independent.stop()
        heartbeat?.cancel()
        await shutdown()
        NSApp.terminate(nil)
    }

    private func enrollServer(_ previous: ServerBinding?) async throws {
        let server = NSTextField(string: previous?.key.origin ?? "")
        server.placeholderString = "https://book.example.org"
        let name = NSTextField(string: Host.current().localizedName ?? "Mac")
        let secret = NSSecureTextField()
        guard prompt("Добавить Mac по ID", "После регистрации специалист назначит PIN клиента.",
                     buttons: ["Добавить", "Отмена"],
                     fields: [("Адрес сервера", server), ("Имя компьютера", name), ("Пароль сервера", secret)]) == 0 else { return }
        let origin = try DeviceAPI.origin(server.stringValue)
        let title = name.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        let password = secret.stringValue
        secret.stringValue = ""
        guard !title.isEmpty, !password.isEmpty else { throw DeviceError.rejected("invalid_body") }
        var binding = previous.flatMap { $0.key.origin == origin ? $0 : nil } ?? ServerBinding(key: DeviceKey(origin: origin))
        let api = try binding.key.client()
        try await api.verifyServer(secret: password)
        try ServerBinding.store.save(binding)
        let device = try await api.sendServer(api.serverEnrollment(name: title, secret: password))
        binding.device = device
        try ServerBinding.store.save(binding)
        try Task.checkCancellation()
        try startServer()
        if device.pinSet { try await manageServer(binding, device) }
        else { try await serverPIN(binding, device) }
    }

    private func serverPIN(_ binding: ServerBinding, _ device: ServerDevice) async throws {
        let api = try binding.key.client()
        func save(current: Bool) async throws -> ServerDevice? {
            guard let body = try promptPIN(pinSet: current) else { return nil }
            let request = try api.request("/\(device.id)/pin", body: body, server: true)
            return try await api.sendServer(request, previous: device)
        }
        // A first assignment may have committed even if the response was lost.
        let result: ServerDevice?
        do { result = try await save(current: device.pinSet) }
        catch DeviceError.rejected("pin_already_set") where !device.pinSet {
            result = try await save(current: true)
        } catch DeviceError.rejected("pin_not_set") where device.pinSet {
            result = try await save(current: false)
        }
        guard let saved = result else { return }
        guard saved.pinSet, !saved.revoked else { throw DeviceError.invalidResponse }
        independent.stop()
        try ServerBinding.store.save(ServerBinding(key: binding.key, device: saved, approved: binding.approved, migration: binding.migration))
        try startServer()
        prompt("PIN сохранён", launchMode == .pending
               ? "ID \(saved.formattedID). Откройте «Сервер без Tailscale…» для проверки перед включением контроля."
               : "Прежние разрешения отозваны. Войдите заново с новым PIN.")
    }

    private func manageServer(_ binding: ServerBinding, _ device: ServerDevice) async throws {
        let screen = CGPreflightScreenCaptureAccess()
        let input = AXIsProcessTrusted()
        let detail = """
        \(binding.key.origin)
        \(serverStatus)
        Запись экрана — \(screen ? "разрешена" : "нет доступа")
        Управление — \(input ? "разрешено" : "нет доступа")
        """
        if device.revoked || independent.revoked {
            prompt(device.name, detail + "\nОтключите серверный режим через меню перед повторной регистрацией.")
            return
        }
        var buttons = ["Закрыть", device.pinSet ? "Сменить PIN" : "Назначить PIN", "Открыть книгу"]
        if !screen || !input { buttons.append("Запросить разрешения") }
        else if launchMode == .pending && device.pinSet {
            buttons.append(independent.probed ? "Включить контроль…" : "Проверить вход…")
        }
        switch prompt(device.name, detail, buttons: buttons) {
        case 1: try await serverPIN(binding, device)
        case 2:
            if let url = URL(string: binding.key.origin) { NSWorkspace.shared.open(url) }
        case 3 where !screen || !input:
            if !screen { CGRequestScreenCaptureAccess() }
            if !input { AXIsProcessTrustedWithOptions([kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary) }
        case 3 where launchMode == .pending && device.pinSet:
            if !independent.probed {
                guard independent.online else { throw DeviceError.rejected("offline") }
                guard let url = URL(string: binding.key.origin + "/#probe=" + device.publicId),
                      NSWorkspace.shared.open(url) else { throw DeviceError.invalidOrigin }
                prompt("Проверьте вход по ID \(device.formattedID)",
                       "В браузере войдите в книгу и подтвердите проверку с помощью PIN. Затем снова откройте «Сервер без Tailscale…».")
                return
            }
            guard prompt("Включить контроль?", "После перезапуска доступ к этому Mac будет возможен по ID и PIN через сервер \(binding.key.origin).",
                         buttons: ["Отмена", "Включить и выйти"]) == 1, authorizeAdmin() else { return }
            guard independent.online, independent.probed, DeviceMode.read(marker) == .pending else {
                throw DeviceError.rejected("access_denied")
            }
            try ServerBinding.store.save(ServerBinding(key: binding.key, device: device, approved: true, migration: binding.migration))
            try Data(DeviceMode.active.rawValue.utf8).write(to: marker, options: .atomic)
            await exitForModeChange()
        default: break
        }
    }
}

extension DeviceRegistration {
    @objc private func migrate() {
        guard interaction == nil else { return }
        interaction = Task {
            defer { interaction = nil }
            do {
                guard DeviceMode.read(marker) == .legacy, let old = try DeviceKey.load(), let id = old.id else {
                    throw DeviceError.rejected("migration_unavailable")
                }
                let destination = NSTextField()
                let secret = NSSecureTextField()
                guard prompt("Перенос регистрации", "Сначала сохраните резервную копию, остановите прежний сервер и восстановите книгу на новом сервере. Прежний адрес — \(old.origin).",
                             buttons: ["Отмена", "Проверить"], fields: [("Новый HTTPS-адрес", destination), ("Пароль нового сервера", secret)]) == 1 else { return }
                let key = try old.relocated(to: destination.stringValue)
                let password = secret.stringValue
                secret.stringValue = ""
                guard !password.isEmpty, let publicID = try await key.client().verifyServer(secret: password, migrationID: id) else {
                    throw DeviceError.rejected("migration_unavailable")
                }
                guard prompt("Перенести этот Mac?", "\(old.origin) → \(key.origin)\nID \(publicID). Сверьте адрес и ID с восстановленной книгой. Сеансы завершатся. После выхода запустите TailRemote снова и подтвердите перенос прежним ключом.",
                             buttons: ["Отмена", "Продолжить и выйти"]) == 1, authorizeAdmin() else { return }
                try Task.checkCancellation()
                guard DeviceMode.read(marker) == .legacy, try DeviceKey.load()?.id == id else { throw DeviceError.keychain }
                let transfer = Migration(source: old.origin, publicID: publicID)
                if let stale = try ServerBinding.store.load() {
                    guard stale.migration?.source == old.origin, stale.key.id == id, !stale.approved,
                          try stale.key.client().key.rawRepresentation == old.client().key.rawRepresentation
                    else { throw DeviceError.keychain }
                }
                try ServerBinding.store.save(ServerBinding(key: key, migration: transfer))
                try Data(DeviceMode.moving.rawValue.utf8).write(to: marker, options: .atomic)
                try? DeviceKey.remove() // Re-checked on restart before the signed request.
                await exitForModeChange()
            } catch { prompt("Перенос не начат", Self.message(error)) }
        }
    }

    private func resumeMigration() async throws {
        guard var binding = try ServerBinding.store.load(), let transfer = binding.migration,
              let id = binding.key.id, !binding.approved else { throw DeviceError.keychain }
        let secret = NSSecureTextField()
        guard prompt("Продолжить перенос?", "\(transfer.source) → \(binding.key.origin)\nID \(transfer.publicID). Старый сервер должен оставаться выключенным. Для возврата используйте меню TailRemote.",
                     buttons: ["Отмена", "Перенести"], fields: [("Пароль нового сервера", secret)]) == 1,
              authorizeAdmin() else { return }
        let request = try transfer.request(binding.key, secret: secret.stringValue)
        secret.stringValue = ""
        if let legacy = try DeviceKey.load() {
            guard legacy.id == id, legacy.origin == transfer.source,
                  try legacy.client().key.rawRepresentation == binding.key.client().key.rawRepresentation else { throw DeviceError.keychain }
            try DeviceKey.remove()
        }
        let api = try binding.key.client()
        let result = try await api.sendServer(request)
        try transfer.verify(result, key: binding.key)
        try Task.checkCancellation()
        guard DeviceMode.read(marker) == .moving else { throw DeviceError.invalidResponse }
        binding.device = result
        try ServerBinding.store.save(binding)
        try Data(DeviceMode.pending.rawValue.utf8).write(to: marker, options: .atomic)
        prompt("ID и PIN сохранены", "Запустите приложение снова и проверьте вход по PIN. До местного подтверждения управление заблокировано.")
        await exitForModeChange()
    }

    @objc private func rollbackMigration() {
        guard interaction == nil else { return }
        interaction = Task {
            defer { interaction = nil }
            do { try await restoreLegacy() }
            catch { prompt("Возврат не завершён", Self.message(error) + " Для повтора перезапустите приложение.") }
        }
    }

    private func restoreLegacy() async throws {
        guard var binding = try ServerBinding.store.load(), let transfer = binding.migration,
              let id = binding.key.id, LeaseClient.validID(id), DeviceMode.read(marker) == launchMode else {
            throw DeviceError.rejected("migration_unavailable")
        }
        let secret = NSSecureTextField()
        guard prompt("Вернуть регистрацию Tailscale?", "Выключите новый сервер. Восстановите прежнюю книгу на \(transfer.source), сверьте изменения PIN и отзывы после снимка. Обязательный контроль сохранится.",
                     buttons: ["Отмена", "Проверить и вернуть"], fields: [("Пароль прежнего сервера", secret)]) == 1,
              authorizeAdmin() else { return }
        let legacy = try binding.key.relocated(to: transfer.source)
        let password = secret.stringValue
        secret.stringValue = ""
        let endpoint = try await BookAPI(origin: legacy.origin).legacyEndpoint(id: id, secret: password)
        try Task.checkCancellation()
        let api = try legacy.client()
        let request = try api.request("/\(id)/heartbeat", body: DeviceAPI.address(endpoint))
        independent.stop()
        try Data(DeviceMode.returning.rawValue.utf8).write(to: marker, options: .atomic)
        let result = try await api.send(request)
        try transfer.verifyRollback(result, key: legacy, endpoint: endpoint)
        try Task.checkCancellation()
        guard DeviceMode.read(marker) == .returning else { throw DeviceError.invalidResponse }
        if let existing = try DeviceKey.load() {
            guard existing.id == id, existing.origin == legacy.origin,
                  try existing.client().key.rawRepresentation == api.key.rawRepresentation
            else { throw DeviceError.keychain }
        }
        // A crash between publishing the legacy marker and deleting this
        // binding must leave only an unapproved, retryable migration record.
        binding.approved = false
        binding.device = nil
        try ServerBinding.store.save(binding)
        try legacy.save()
        try Data(DeviceMode.legacy.rawValue.utf8).write(to: marker, options: .atomic)
        try ServerBinding.store.remove()
        await exitForModeChange()
    }
}

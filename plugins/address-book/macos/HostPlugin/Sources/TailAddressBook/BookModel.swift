import Foundation
import Combine

@MainActor
final class BookModel: ObservableObject {
    @Published var secret = ""
    @Published var query = ""
    @Published var starred = false
    @Published var folder = ""

    @Published var server: String
    @Published private(set) var session: BookSession?
    @Published private(set) var snapshot = DirectorySnapshot() {
        didSet {
            if oldValue.cursor != snapshot.cursor || !online {
                byName = snapshot.sortedEntries
            }
        }
    }
    private var byName: [BookEntry] = []

    var filteredFolders: [BookFolder] {
        guard query.isEmpty, !starred else { return [] }
        return snapshot.folders.values.filter { ($0.parentId ?? "") == folder }
            .sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }

    var filteredEntries: [BookEntry] {
        let local = query.isEmpty && !starred
        return byName.filter { item in
            if starred && !stars.contains(item.id) { return false }
            if local { return (item.folderId ?? "") == folder }
            if !folder.isEmpty && !snapshot.path(item.folderId).contains(where: { $0.id == folder }) { return false }
            return query.isEmpty || ([item.name, item.host] + item.tags).contains { $0.localizedCaseInsensitiveContains(query) }
        }
    }
    @Published private(set) var online = false
    @Published private(set) var busy = false
    @Published private(set) var message = ""
    @Published private(set) var stars: Set<String> = []
    @Published var pending: (String, URL)?
    @Published var cacheEnabled: Bool {
        didSet {
            UserDefaults.standard.set(!cacheEnabled, forKey: profile + ".disableCache")
            if !cacheEnabled {
                cache?.remove()
                if !online { snapshot = DirectorySnapshot() }
            }
        }
    }

    private let profile: String
    private var cache: BookCache?
    private var generation = UUID()
    private var expiry: Task<Void, Never>?

    init(profile: URL) {
        let id = "book." + BookCache.identifier(profile.standardizedFileURL.path)
        self.profile = id
        server = UserDefaults.standard.string(forKey: id) ?? ""
        cacheEnabled = !UserDefaults.standard.bool(forKey: id + ".disableCache")
    }

    private func use(_ value: BookSession, cache: BookCache) {
        self.cache = cache
        session = value
        stars = cache.favorites
        expiry?.cancel()
        expiry = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(max(0, min(86400, value.expires.timeIntervalSinceNow)))) }
            catch { return }
            self?.clear("Срок сеанса истёк. Войдите снова.")
        }
    }

    private func clear(_ reason: String) {
        generation = UUID()
        expiry?.cancel()
        cache?.remove()
        message = reason
        do { try cache?.credentials.remove() }
        catch { message = "Не удалось удалить сеанс из связки ключей." }
        cache = nil
        pending = nil
        query = ""
        folder = ""
        starred = false
        online = false
        busy = false
        session = nil
        snapshot = DirectorySnapshot()
        stars = []
    }

    func logout() {
        guard let session else { return }
        let api = BookAPI(origin: server)
        clear("")
        let token = generation
        Task {
            do { try await api.logout(session.cookie) }
            catch BookAPI.Failure.status(401) {}
            catch {
                if token == generation { message = "Локальный выход выполнен. Сервер не подтвердил отзыв." }
            }
        }
    }

    func restore() {
        guard session == nil, !busy, let origin = try? DeviceAPI.origin(server),
              origin == UserDefaults.standard.string(forKey: profile) else { return }
        let vault = BookCache(profile: profile, origin: origin)
        do {
            guard let saved = try vault.credentials.load() else { return }
            server = origin
            use(saved, cache: vault)
            if saved.expires <= Date() { clear("Срок сеанса истёк."); return }
            if cacheEnabled, let savedBook = vault.read(saved) { snapshot = savedBook }
            else { vault.remove() }
        } catch { message = "Связка ключей недоступна." }
    }

    func login(secret: String) async {
        guard !busy, session == nil else { return }
        guard let origin = try? DeviceAPI.origin(server) else {
            message = "Укажите адрес HTTPS без пути, пароля и параметров."
            return
        }
        generation = UUID()
        busy = true
        message = ""
        do {
            let api = BookAPI(origin: origin)
            let saved = try await api.login(secret)
            let vault = BookCache(profile: profile, origin: origin)
            do { try vault.credentials.save(saved) }
            catch {
                try? await api.logout(saved.cookie)
                throw DeviceError.keychain
            }
            server = origin
            UserDefaults.standard.set(origin, forKey: profile)
            use(saved, cache: vault)
        } catch BookAPI.Failure.status(401) { message = "Проверьте пароль сервера." }
        catch BookAPI.Failure.status(429) { message = "Слишком много попыток. Повторите через минуту." }
        catch DeviceError.keychain { message = "Не удалось сохранить сеанс в связке ключей." }
        catch { message = "Сервер недоступен. Проверьте адрес и подключение." }
        busy = false
        await refresh()
    }

    func favorite(_ id: String) {
        if stars.contains(id) { stars.remove(id) } else { stars.insert(id) }
        cache?.favorites = stars
    }

    func refresh(add: Bool = false) async {
        guard let session, let cache, !busy else { return }
        let token = generation
        let api = BookAPI(origin: server)
        busy = true
        defer { if token == generation { busy = false } }
        do {
            if add, let (name, url) = pending {
                guard online else { return }
                try await api.add(name: name, url: url, cookie: session.cookie)
                guard token == generation else { return }
                pending = nil
            }
            let previous = online ? snapshot : DirectorySnapshot()
            let result = try await api.refresh(previous, session: session)
            guard token == generation, session.expires > Date() else { return }
            message = ""
            if !folder.isEmpty && result.folders[folder] == nil { folder = "" }
            snapshot = result
            online = true
            if !cacheEnabled || result.cacheUntil <= Date() { cache.remove() }
            else if previous.cursor != result.cursor || previous.devices != result.devices ||
                        previous.cacheUntil > result.cacheUntil || !FileManager.default.fileExists(atPath: cache.file.path) {
                do { try cache.write(result, session: session) }
                catch { cache.remove(); message = "Не удалось сохранить копию." }
            }
        } catch {
            guard token == generation, !Task.isCancelled else { return }
            if case BookAPI.Failure.status(401) = error { clear("Сеанс отозван. Войдите снова."); return }
            if case BookAPI.Failure.status(400) = error { message = "Проверьте имя и адрес компьютера."; return }
            online = false
            if !cacheEnabled || snapshot.cacheUntil <= Date() {
                cache.remove()
                snapshot = DirectorySnapshot()
            }
            message = add ? "Проверьте добавление в портале." : "Нет связи с сервером"
        }
    }
}

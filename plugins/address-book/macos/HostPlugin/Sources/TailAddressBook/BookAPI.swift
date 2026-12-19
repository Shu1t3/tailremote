import Foundation

struct BookEntry: Codable, Identifiable {
    let id, name, scheme, host: String
    let port: Int
    let tags: [String]
    let folderId, deviceId: String?

    var url: URL? {
        guard ["http", "https"].contains(scheme), (1...65535).contains(port), !host.isEmpty,
              host.utf8.count <= 253,
              host.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber || "-.:".contains($0)) })
        else { return nil }
        let authority = host.contains(":") ? "[\(host)]" : host
        guard let url = URL(string: "\(scheme)://\(authority):\(port)"), url.host == authority,
              url.port == port else { return nil }
        return url
    }
}

struct BookFolder: Codable, Identifiable {
    let id, name: String
    let parentId: String?
}

struct BookDevice: Codable, Equatable {
    let id, host: String
    let port: Int
    let pinSet, revoked, online: Bool
    let pendingHost: String?
}

struct BookPage: Decodable {
    let entries: [BookEntry]
    let folders: [BookFolder]
    let deletedFolders, deletedEntries: [String]?
    let cursor: Int64
    let more: Bool?
}

struct DirectorySnapshot: Codable {
    var entries: [String: BookEntry] = [:]
    var folders: [String: BookFolder] = [:]
    var devices: [String: BookDevice] = [:]
    var cursor: Int64?
    var updated = Date.distantPast
    var cacheUntil = Date.distantPast

    mutating func apply(_ page: BookPage) {
        for entry in page.entries { entries[entry.id] = entry }
        for folder in page.folders { folders[folder.id] = folder }
        for id in page.deletedEntries ?? [] { entries[id] = nil }
        for id in page.deletedFolders ?? [] { folders[id] = nil }
        cursor = page.cursor
    }

    var sortedEntries: [BookEntry] {
        entries.values.sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }

    func path(_ id: String?) -> [BookFolder] {
        var seen = Set<String>(), parts: [BookFolder] = []
        var current = id
        while let key = current, let folder = folders[key], seen.insert(key).inserted {
            parts.append(folder)
            current = folder.parentId
        }
        return parts.reversed()
    }

    func destination(_ entry: BookEntry) -> URL? {
        guard let id = entry.deviceId else { return entry.url }
        guard let device = devices[id], device.pinSet, !device.revoked, device.pendingHost == nil,
              entry.host == device.host, entry.port == device.port, entry.scheme == "https",
              entry.host.hasSuffix(".ts.net") else { return nil }
        return entry.url
    }
}

struct BookSession: Codable {
    let cookie: String
    let expires: Date
}

struct BookAPI {
    enum Failure: Error { case status(Int), invalidResponse }

    let origin: String
    var send: (URLRequest) async throws -> (Data, URLResponse) = { try await DeviceAPI.session.data(for: $0) }

    private func request(_ path: String, _ method: String = "GET", cookie: String? = nil,
                         fields: [String: Any]? = nil) async throws -> (Data, HTTPURLResponse) {
        guard let url = URL(string: origin + "/api/v1/" + path) else { throw Failure.invalidResponse }
        var req = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 12)
        req.httpMethod = method
        req.setValue(origin, forHTTPHeaderField: "Origin")
        if let cookie { req.setValue(cookie, forHTTPHeaderField: "Cookie") }
        if let fields {
            req.httpBody = try JSONSerialization.data(withJSONObject: fields)
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            if path == "entries" { req.setValue(UUID().uuidString, forHTTPHeaderField: "Idempotency-Key") }
        }
        let (data, response) = try await send(req)
        guard let http = response as? HTTPURLResponse, http.url == url else { throw Failure.invalidResponse }
        guard (200...204).contains(http.statusCode) else { throw Failure.status(http.statusCode) }
        return (data, http)
    }

    func login(_ secret: String) async throws -> BookSession {
        struct Auth: Decodable { let expiresAt: TimeInterval }
        let (data, response) = try await request("auth", "POST", fields: ["secret": secret])
        let expiry = try JSONDecoder().decode(Auth.self, from: data).expiresAt
        guard let header = response.value(forHTTPHeaderField: "Set-Cookie"),
              let cookie = header.split(separator: ";").first, cookie.hasPrefix("__Host-tr-session=")
        else { throw Failure.invalidResponse }
        return BookSession(cookie: String(cookie), expires: Date(timeIntervalSince1970: expiry))
    }

    func logout(_ cookie: String) async throws {
        _ = try await request("sessions/current", "DELETE", cookie: cookie)
    }

    func add(name: String, url: URL, cookie: String) async throws {
        guard let host = url.host, url.scheme == "https", host.hasSuffix(".ts.net"),
              url.user == nil, url.password == nil, url.query == nil, url.fragment == nil,
              url.path.isEmpty || url.path == "/" else { throw Failure.invalidResponse }
        _ = try await request("entries", "POST", cookie: cookie, fields: [
            "name": name, "host": host, "scheme": "https", "port": url.port ?? 443
        ])
    }

    func legacyEndpoint(id: String, secret: String) async throws -> URL {
        let session = try await login(secret)
        let endpoint: URL
        do {
            struct Registry: Decodable { let devices: [BookDevice] }
            let (data, _) = try await request("devices", cookie: session.cookie)
            let devices = try JSONDecoder().decode(Registry.self, from: data).devices.filter { $0.id == id }
            guard devices.count == 1, let device = devices.first, !device.revoked, device.pinSet,
                  device.pendingHost == nil, device.host.hasSuffix(".ts.net"), (1...65535).contains(device.port),
                  let url = URL(string: "https://\(device.host):\(device.port)"), url.host == device.host, url.port == device.port
            else { throw DeviceError.rejected("migration_unavailable") }
            endpoint = url
        } catch {
            try? await logout(session.cookie)
            throw error
        }
        try await logout(session.cookie)
        return endpoint
    }

    func refresh(_ previous: DirectorySnapshot, session: BookSession) async throws -> DirectorySnapshot {
        var result = previous
        var ttl = 86400
        func policy(_ response: HTTPURLResponse) {
            ttl = min(ttl, Int(response.value(forHTTPHeaderField: "X-Book-Cache-Seconds") ?? "") ?? 0)
        }
        while true {
            try Task.checkCancellation()
            let path = result.cursor.map { "changes?after=\($0)" } ?? "snapshot"
            do {
                let (data, response) = try await request(path, cookie: session.cookie)
                policy(response)
                let page = try JSONDecoder().decode(BookPage.self, from: data)
                if page.more == true && page.cursor <= (result.cursor ?? -1) { throw Failure.invalidResponse }
                result.apply(page)
                if page.more != true { break }
            } catch Failure.status(410) where result.cursor != nil {
                result = DirectorySnapshot()
            }
        }
        struct Registry: Decodable { let devices: [BookDevice] }
        result.devices.removeAll(keepingCapacity: true)
        do {
            let (data, response) = try await request("devices", cookie: session.cookie)
            policy(response)
            for device in try JSONDecoder().decode(Registry.self, from: data).devices {
                result.devices[device.id] = device
            }
        } catch Failure.status(404) {
            // Legacy servers can still supply manual bookmarks.
        }
        result.updated = Date()
        result.cacheUntil = min(session.expires, result.updated.addingTimeInterval(TimeInterval(ttl)))
        return result
    }
}

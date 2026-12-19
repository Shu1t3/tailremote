import Foundation

func checkBook(origin: String, id: String) async throws -> String {
    let client = BookAPI(origin: origin) { req in
        let frame = try JSONSerialization.data(withJSONObject: [
            "URL": req.url!.absoluteString, "Headers": req.allHTTPHeaderFields!,
            "Method": req.httpMethod!, "Body": (req.httpBody ?? Data()).base64EncodedString()
        ])
        FileHandle.standardOutput.write(frame + Data([10]))
        struct Reply: Decodable {
            let status: Int
            let headers: [String: String]
            let body: Data?
        }
        guard let line = readLine() else { throw BookAPI.Failure.invalidResponse }
        let reply = try JSONDecoder().decode(Reply.self, from: Data(line.utf8))
        return (reply.body ?? Data(), HTTPURLResponse(url: req.url!, statusCode: reply.status,
                                             httpVersion: nil, headerFields: reply.headers)!)
    }
    let endpoint = try await client.legacyEndpoint(id: id, secret: "001234")
    precondition(endpoint.absoluteString == "https://mac.example.ts.net:7443")
    let session = try await client.login("001234")
    let snapshot = try await client.refresh(DirectorySnapshot(), session: session)
    precondition(snapshot.entries.count == 1)
    let device = snapshot.entries.values.first!
    precondition(snapshot.destination(device)?.host == "mac.example.ts.net")
    try await client.add(name: "Студия", url: URL(string: "https://studio.example.ts.net:7443")!, cookie: session.cookie)
    var next = try await client.refresh(snapshot, session: session)
    precondition(next.entries.count == 2 && next.cursor! > snapshot.cursor!)
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let cache = BookCache(profile: "a", origin: origin, directory: dir)
    try cache.write(next, session: session)
    precondition(cache.read(session)?.entries.count == 2)
    precondition(BookCache(profile: "b", origin: origin, directory: dir).read(session) == nil)
    precondition(BookCache(profile: "a", origin: "https://other.example.test", directory: dir).read(session) == nil)
    precondition(cache.read(BookSession(cookie: "wrong", expires: session.expires)) == nil)
    try cache.write(next, session: session)
    next.cacheUntil = .distantPast
    try cache.write(next, session: session)
    precondition(cache.read(session) == nil)
    let invalid = BookEntry(id: "e", name: "", scheme: "https", host: "trusted@other.test", port: 443,
                            tags: [], folderId: nil, deviceId: nil)
    precondition(invalid.url == nil)
    var request = URLRequest(url: URL(string: origin + "/api/v2/devices")!)
    request.setValue(session.cookie, forHTTPHeaderField: "Cookie")
    request.setValue(origin, forHTTPHeaderField: "Origin")
    let (registry, _) = try await client.send(request)
    let publicID = try Migration.lookup(id, registry: registry)
    precondition((try? Migration.lookup("unknown", registry: registry)) == nil)
    try await client.logout(session.cookie)
    do {
        _ = try await client.refresh(next, session: session)
        preconditionFailure("logged-out cookie accepted")
    } catch BookAPI.Failure.status(401) {}
    return publicID
}

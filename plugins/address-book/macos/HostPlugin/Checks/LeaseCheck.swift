import Foundation

private actor Authority {
    var closed: [String] = []
    var status = 200
    var reports = 0

    func deny(_ code: Int) { status = code }
    func close(_ session: String) { closed.append(session) }

    func post(_ action: String, _ fields: [String: String]) throws -> (Int, Data) {
        let expiry = Int(Date().timeIntervalSince1970) + 120
        switch action {
        case "access-requests":
            return (200, try JSONSerialization.data(withJSONObject: ["id": UUID().uuidString, "expiresAt": expiry]))
        case "redeem", "renew":
            let lease = fields["leaseId"] ?? fields["requestId"]!
            return (status, try JSONSerialization.data(withJSONObject: ["leaseId": lease, "expiresAt": expiry]))
        case "started":
            reports += 1
            if reports == 1 { throw URLError(.timedOut) }
            return (200, Data("{}".utf8))
        default: return (200, Data("{}".utf8))
        }
    }
}

func checkLeases() async throws {
    try await checkRaces()
    let origin = "https://mac.example.ts.net:7443"
    func check(_ result: Bool, line: UInt = #line) { precondition(result, line: line) }
    for failure in [403, 503] {
        let authority = Authority()
        let access = ManagedAccess(testPortal: "https://book.example.test", lifetime: .milliseconds(500),
                                   renewAfter: .milliseconds(50),
                                   post: { try await authority.post($0, $1) },
                                   close: { await authority.close($0) })
        let first = try await access.begin(origin: origin)
        let second = try await access.begin(origin: origin)
        check(first.cookie != second.cookie)
        check(first.portal.absoluteString.hasPrefix("https://book.example.test/#access="))
        check(try await access.poll(cookie: first.cookie))
        check(try await access.poll(cookie: first.cookie))
        check(await !access.authorize(cookie: second.cookie, method: "GET", path: "/api/status", origin: origin))
        check(await !access.authorize(cookie: first.cookie, method: "GET", path: "/api/status", origin: origin + "1"))
        check(try await access.poll(cookie: second.cookie))
        let grant = await access.reserve(cookie: first.cookie, origin: origin)!
        check(await access.reserve(cookie: first.cookie, origin: origin) == nil)
        check(await access.bind("A", to: grant))
        await access.connected("A")
        check(await access.authorize(cookie: first.cookie, method: "DELETE", path: "/api/sessions/A", origin: origin))
        check(await !access.authorize(cookie: second.cookie, method: "DELETE", path: "/api/sessions/A", origin: origin))
        await authority.deny(failure)
        check(await access.reserve(cookie: second.cookie, origin: origin) == nil)
        try await Task.sleep(for: .milliseconds(200))
        check(await authority.closed == (failure == 403 ? ["A"] : []))
        try await Task.sleep(for: .milliseconds(400))
        check(await authority.closed == ["A"])
        check(await !access.authorize(cookie: first.cookie, method: "GET", path: "/api/status", origin: origin))
    }
}

func checkRaces() async throws {
    let origin = "https://mac.example.ts.net"
    let authority = Authority()
    let access = ManagedAccess(testPortal: "https://book.example.test", renewAfter: .milliseconds(50),
                               post: { try await authority.post($0, $1) },
                               close: { await authority.close($0) })
    let first = try await access.begin(origin: origin)
    _ = try await access.poll(cookie: first.cookie)
    let reservation = await access.reserve(cookie: first.cookie, origin: origin)!
    await access.revokeAll()
    let accepted = await access.bind("late", to: reservation)
    let closed = await authority.closed
    precondition(!accepted && closed == ["late"])

    let next = try await access.begin(origin: origin)
    _ = try await access.poll(cookie: next.cookie)
    let grant = await access.reserve(cookie: next.cookie, origin: origin)!
    _ = await access.bind("valid", to: grant)
    await access.connected("valid")
    try await Task.sleep(for: .milliseconds(180))
    let reports = await authority.reports
    precondition(reports == 2)
    await access.ended("valid")
    await access.revokeAll()
    try await Task.sleep(for: .milliseconds(100))
    let final = await authority.closed
    precondition(final == ["late"])
}

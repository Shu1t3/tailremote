import Foundation
import Darwin
#if ADDRESS_BOOK_PROTOTYPE
import TailAddressBook
#endif

private func check<T: Equatable>(_ actual: T, _ expected: T, line: UInt = #line) {
    precondition(actual == expected, "Expected \(expected), got \(actual)", line: line)
}
private func require(_ value: Bool, line: UInt = #line) { check(value, true, line: line) }

private actor Closed {
    var count = 0
    func record() { count += 1 }
}

@main
struct Boundary {
    private static func reservePort() throws -> (Int32, UInt16) {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        var address = sockaddr_in()
        address.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        address.sin_family = sa_family_t(AF_INET)
        address.sin_addr.s_addr = inet_addr("0.0.0.0")
        let result = withUnsafePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        guard result == 0, listen(fd, 16) == 0 else { Darwin.close(fd); throw SocketFailure("reserve port") }
        var length = socklen_t(MemoryLayout<sockaddr_in>.size)
        _ = withUnsafeMutablePointer(to: &address) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { getsockname(fd, $0, &length) }
        }
        return (fd, UInt16(bigEndian: address.sin_port))
    }

    private static func unusedPort() throws -> UInt16 {
        let (fd, port) = try reservePort()
        Darwin.close(fd)
        return port
    }

    static func main() async throws {
        #if ADDRESS_BOOK_PROTOTYPE
        check(CommandLine.arguments.last, "1")
        var opened: URL?
        ManagedAddress.openFromArguments(["app", "--open-managed", "https://host.example.ts.net:7443"]) { url, name in
            check(name, "host.example.ts.net")
            opened = url
        }
        check(opened?.absoluteString, "https://host.example.ts.net:7443")
        for url in ["http://host.example.ts.net", "https://host.example.ts.net/?token=x",
                    "https://host.example.ts.net/t/x", "https://host.example.ts.net.invalid"] {
            require(ManagedAddress(url) == nil)
        }
        let expired = Closed()
        let access = PrototypeAccess { _ in await expired.record() }
        let cookie = await access.approve(for: .milliseconds(100))
        let grant = await access.reserve(cookie: cookie)!
        require(await access.reserve(cookie: cookie) == nil)
        require(await access.bind("timeout", to: grant))
        try await Task.sleep(for: .milliseconds(250))
        check(await expired.count, 1)
        require(await access.authorize(cookie: cookie, method: "GET", path: "/api/status") == false)
        let next = await access.approve()
        let pending = await access.reserve(cookie: next)!
        await access.revoke()
        require(await access.bind("late", to: pending) == false)
        check(await expired.count, 2)
        #else
        check(CommandLine.arguments.last, "0")
        #endif
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root.appendingPathComponent("Web"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let marker = root.appendingPathComponent("settings.json.managed")
        let ticket = marker.appendingPathExtension("ticket")
        try Data().write(to: marker)
        let code = UUID().uuidString
        try Data(code.utf8).write(to: ticket)
        try Data("<script>viewer()</script>".utf8).write(to: root.appendingPathComponent("Web/index.html"))
        let closed = Closed()
        var server: HostHTTPServer!
        var task: Task<Void, Error>!
        var port: UInt16 = 0

        func request(_ path: String = "/", method: String = "GET", headers: [String: String] = [:],
                     body: Data = Data(), on target: UInt16? = nil) throws -> WireResponse {
            let client = try TCPClient(port: target ?? port)
            defer { client.close() }
            var fields = headers
            if fields["host"] == nil { fields["host"] = "127.0.0.1:\(target ?? port)" }
            fields["content-length"] = String(body.count)
            try client.write("\(method) \(path) HTTP/1.1\r\n" + fields.map { "\($0.key): \($0.value)\r\n" }.joined() + "\r\n")
            try client.write(body)
            return try client.response()
        }

        func restart() async throws {
            await server?.stop()
            _ = await task?.result
            let instance = HostHTTPServer(webRoot: root.appendingPathComponent("Web"), port: 0,
                handler: { request in
                    try .json(["path": request.path, "sessionID": "mine"])
                }, createUpload: { _, _, _, _, _, _ in
                    throw PlatformError("Unexpected upload", status: 500)
                }, downloadLookup: { _ in nil }, managementMarker: marker,
                closeManagedSession: { id in
                    check(id, "mine")
                    await closed.record()
                })
            server = instance
            task = Task { try await instance.run() }
            try await instance.waitUntilListening()
            let bound = await instance.listeningPort
            port = bound!
            await instance.setRemoteURL(URL(string: "https://host.example.ts.net:7443"))
        }

        try await restart()
        let remote = ["host": "host.example.ts.net:7443", "x-forwarded-for": "100.64.0.9",
                      "origin": "https://host.example.ts.net:7443"]
        check(try request("/api/status").status, 200)
        for path in ["/", "/display/1"] {
            let page = try request(path, headers: remote)
            require(false == String(decoding: page.body, as: UTF8.self).contains("__trInitialStatus"))
        }
        for path in ["/api/status", "/api/files/download", "/api/device"] {
            check(try request(path, headers: remote).status, 403)
        }
        for path in ["/api/offer", "/api/files/upload"] {
            check(try request(path, method: "POST", headers: remote).status, 403)
        }
        let secret = UUID().uuidString
        let directPort = try unusedPort()
        try await server.configureDirect(DirectNetworkConfig(enabled: true, port: directPort, token: secret))
        for path in ["/t/\(secret)", "/?token=\(secret)", "/api/status"] {
            let response = try request(path, headers: ["cookie": "tr_direct=\(secret)"], on: directPort)
            check(response.status, 403)
            check(response.headers["set-cookie"], nil)
        }

        let approval = "/api/prototype/approve"
        let body = Data("ticket=\(code)".utf8)
        var invalidOrigin = remote
        invalidOrigin["origin"] = "https://another.example.ts.net"
        check(try request(approval, method: "POST", headers: invalidOrigin, body: body).status, 403)
        check(try request(approval, method: "POST", headers: remote, body: Data("ticket=invalid".utf8)).status, 403)
        require(FileManager.default.fileExists(atPath: ticket.path))
        let login = try request(approval, method: "POST", headers: remote, body: body)
        #if ADDRESS_BOOK_PROTOTYPE
        check(login.status, 302)
        let browserCookie = login.headers["set-cookie"]!.components(separatedBy: ";")[0]
        var browser = remote
        browser["cookie"] = browserCookie
        require(false == FileManager.default.fileExists(atPath: ticket.path))
        check(try request(approval, method: "POST", headers: remote, body: body).status, 403)
        require(String(decoding: try request(headers: browser).body, as: UTF8.self).contains("__trInitialStatus"))
        check(try request("/api/status", headers: browser).status, 200)
        check(try request("/api/status", headers: remote).status, 403)
        check(try request("/api/update/install", method: "POST", headers: browser).status, 403)
        check(try request("/api/offer", method: "POST", headers: browser).status, 200)
        check(try request("/api/offer", method: "POST", headers: browser).status, 403)
        check(try request("/api/sessions/other/stats", headers: browser).status, 403)
        check(try request("/api/sessions/mine/stats", headers: browser).status, 200)
        #else
        check(login.status, 403)
        #endif

        try FileManager.default.removeItem(at: marker)
        try await restart()
        #if ADDRESS_BOOK_PROTOTYPE
        check(await closed.count, 1)
        #else
        check(await closed.count, 0)
        #endif
        check(try request("/api/status", headers: remote).status, 200)
        try await server.configureDirect(DirectNetworkConfig(enabled: true, port: directPort, token: secret))
        check(try request("/t/\(secret)", on: directPort).status, 302)
        await server.stop()
        try await task.value
        print("HTTP boundary OK (plugin=\(CommandLine.arguments.last!))")
    }
}

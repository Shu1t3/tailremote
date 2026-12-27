import Foundation
import Darwin
#if ADDRESS_BOOK
import TailAddressBook
#endif

private func check<T: Equatable>(_ actual: T, _ expected: T, line: UInt = #line) {
    precondition(actual == expected, "Expected \(expected), got \(actual)", line: line)
}
private func require(_ value: Bool, line: UInt = #line) { check(value, true, line: line) }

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
        #if ADDRESS_BOOK
        check(CommandLine.arguments.last, "1")
        try await ServerCaptureCheck.run()
        #else
        check(CommandLine.arguments.last, "0")
        #endif
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root.appendingPathComponent("Web"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let settings = root.appendingPathComponent("settings.json")
        check(SettingsStore.loadDirectNetwork(from: settings).enabled, false)
        try Data(#"{"directNetwork":{"enabled":true,"port":8444,"token":"A3K9M7"}}"#.utf8).write(to: settings)
        var lan = SettingsStore.loadDirectNetwork(from: settings)
        check(lan, DirectNetworkConfig(enabled: false, port: 8444, token: "A3K9M7"))
        lan.enabled = true
        try SettingsStore.saveDirectNetwork(lan, to: settings)
        check(SettingsStore.loadDirectNetwork(from: settings), lan)
        let interfaces = [LANInterface(mac: "00:11:22:33:44:55", ip: "192.168.10.2", broadcast: "192.168.10.255", subnet: "192.168.10.0/24")]
        for ip in ["127.0.0.1", "192.168.10.22", "::ffff:192.168.10.22"] {
            require(DirectNetwork.allowsLANPeer(ip, interfaces: interfaces))
        }
        for ip in ["192.168.11.22", "100.64.0.99", "203.0.113.15", "invalid", "127.bad"] {
            require(!DirectNetwork.allowsLANPeer(ip, interfaces: interfaces))
        }
        let marker = root.appendingPathComponent("settings.json.managed")
        let ticket = marker.appendingPathExtension("ticket")
        try Data().write(to: marker)
        let code = UUID().uuidString
        try Data(code.utf8).write(to: ticket)
        try Data("<script>viewer()</script>".utf8).write(to: root.appendingPathComponent("Web/index.html"))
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

        func restart(statusOnly: Bool = false) async throws {
            await server?.stop()
            _ = await task?.result
            let instance = HostHTTPServer(webRoot: root.appendingPathComponent("Web"), port: 0,
                handler: { request in
                    try .json(["name":"Test", "sessions":[["id":"others"]], "lan":["private"], "sessionID":"mine"])
                }, createUpload: { _, _, _, _, _, _ in
                    throw PlatformError("Unexpected upload", status: 500)
                }, downloadLookup: { _ in nil }, managementMarker: marker)
            server = instance
            task = Task {
                #if ADDRESS_BOOK
                if statusOnly { return try await instance.runStatusOnly { ("Test", 1) } }
                #endif
                try await instance.run()
            }
            try await instance.waitUntilListening()
            let bound = await instance.listeningPort
            port = bound!
        }

        try await restart()
        let remote = ["host": "host.example.ts.net:7443", "x-forwarded-for": "100.64.0.9",
                      "origin": "https://host.example.ts.net:7443"]
        check(try request("/api/status").status, 403)
        check(try request("/api/status", headers: ["x-tailremote-local":server.localKey]).status, 200)
        for path in ["/", "/display/1"] {
            check(try request(path, headers: remote).status, 403)
        }
        for path in ["/api/status", "/api/files/download", "/api/device"] {
            check(try request(path, headers: remote).status, 403)
        }
        for path in ["/api/offer", "/api/files/upload"] {
            check(try request(path, method: "POST", headers: remote).status, 403)
        }
        let secret = UUID().uuidString
        let directPort = try unusedPort()
        do {
            try await server.configureDirect(DirectNetworkConfig(enabled: true, port: directPort, token: secret))
            preconditionFailure("LAN opened on managed host")
        } catch let error as PlatformError { check(error.status, 403) }

        let begin = "/api/managed/begin"
        var invalidOrigin = remote
        invalidOrigin["origin"] = "https://another.example.ts.net"
        check(try request(begin, method: "POST", headers: invalidOrigin).status, 403)
        check(try request("/api/prototype/approve", method: "POST", headers: remote, body: Data("ticket=\(code)".utf8)).status, 403)
        require(FileManager.default.fileExists(atPath: ticket.path))
        let login = try request(begin, method: "POST", headers: remote)
        check(login.status, 403)

        #if ADDRESS_BOOK
        try Data("server-v2-active".utf8).write(to: marker, options: .atomic)
        try await restart(statusOnly: true)
        let local = ["x-tailremote-local":server.localKey]
        let reply = try request("/api/status", headers: local)
        check(reply.status, 200)
        let payload = try JSONObject.decode(reply.body)
        check(payload["serverStatus"] as? String, "Test")
        check(JSONObject.int(payload, "connections"), 1)
        check(try request("/api/status", headers: remote).status, 403)
        check(try request("/api/status").status, 403)
        check(try request("/", headers: local).status, 403)
        for path in ["/api/offer", "/api/managed/begin", "/api/files/upload", "/api/direct"] {
            check(try request(path, method: "POST", headers: local).status, 403)
        }
        #endif
        try FileManager.default.removeItem(at: marker)
        try await restart()
        check(try request("/api/status", headers: remote).status, 403)
        try await server.configureDirect(DirectNetworkConfig(enabled: true, port: directPort, token: secret))
        check(try request("/t/\(secret)", on: directPort).status, 302)
        await server.stop()
        try await task.value
        print("HTTP boundary OK (plugin=\(CommandLine.arguments.last!))")
    }
}

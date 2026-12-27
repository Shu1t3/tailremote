import Darwin
import Foundation
import XCTest
@testable import TailRemote

final class PeersAuthTests: XCTestCase {
    private var root: URL!
    private var server: HostHTTPServer?
    private var runTask: Task<Void, Error>?

    override func tearDown() async throws {
        if let server { await server.stop() }
        runTask?.cancel()
        server = nil
        runTask = nil
        if let root { try? FileManager.default.removeItem(at: root) }
        root = nil
        try await super.tearDown()
    }

    private func unusedPort() throws -> UInt16 {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        XCTAssertGreaterThanOrEqual(fd, 0)
        defer { Darwin.close(fd) }
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_addr.s_addr = inet_addr("127.0.0.1")
        addr.sin_port = 0
        let bound = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        XCTAssertEqual(bound, 0)
        var len = socklen_t(MemoryLayout<sockaddr_in>.size)
        let got = withUnsafeMutablePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                getsockname(fd, $0, &len)
            }
        }
        XCTAssertEqual(got, 0)
        return UInt16(bigEndian: addr.sin_port)
    }

    private func request(
        _ path: String,
        method: String = "GET",
        hostHeader: String,
        headers: [String: String] = [:],
        body: Data = Data(),
        on port: UInt16
    ) throws -> WireResponse {
        let client = try TCPClient(host: "127.0.0.1", port: port)
        var lines = ["\(method) \(path) HTTP/1.1", "Host: \(hostHeader)", "Connection: close"]
        for (k, v) in headers { lines.append("\(k): \(v)") }
        if !body.isEmpty { lines.append("Content-Length: \(body.count)") }
        try client.write(lines.joined(separator: "\r\n") + "\r\n\r\n")
        if !body.isEmpty { try client.write(body) }
        return try client.response()
    }

    func testPeersEndpointAuthBoundaries() async throws {
        root = FileManager.default.temporaryDirectory.appendingPathComponent("TailRemote-peers-auth-\(UUID())")
        let webRoot = root.appendingPathComponent("web")
        try FileManager.default.createDirectory(at: webRoot, withIntermediateDirectories: true)
        try Data("<html></html>".utf8).write(to: webRoot.appendingPathComponent("index.html"))

        let directPort = try unusedPort()
        let directToken = "A3K9M7"
        let host = await MainActor.run { () -> HostController in
            let controller = HostController()
            controller.directConfig = DirectNetworkConfig(enabled: true, port: directPort, token: directToken)
            return controller
        }

        let srv = HostHTTPServer(
            webRoot: webRoot,
            port: 0,
            handler: { req in await host.handle(req) },
            createUpload: { _, _, _, _, _, _ in throw PlatformError("unused", status: 500) },
            downloadLookup: { _ in nil }
        )
        server = srv
        runTask = Task { try await srv.run() }
        try await srv.waitUntilListening()
        let listeningPort = await srv.listeningPort
        let mainPort = try XCTUnwrap(listeningPort)
        try await srv.configureDirect(DirectNetworkConfig(enabled: true, port: directPort, token: directToken))

        // 1. Local panel request -> 200
        let localResp = try request(
            "/api/peers",
            hostHeader: "127.0.0.1:\(mainPort)",
            headers: ["X-TailRemote-Local": srv.localKey],
            on: mainPort
        )
        XCTAssertEqual(localResp.status, 200)
        XCTAssertEqual(try JSONDecoder().decode([String].self, from: localResp.body), [])

        // 2. Former remote proxy -> 403
        let tsResp = try request(
            "/api/peers",
            hostHeader: "mac.ts.net:7443",
            headers: ["X-Forwarded-For": "100.64.0.99"],
            on: mainPort
        )
        XCTAssertEqual(tsResp.status, 403)

        // 3. Direct Network authenticated remote request -> 403
        let directAuthResp = try request(
            "/api/peers",
            hostHeader: "127.0.0.1:\(directPort)",
            headers: ["Cookie": "tr_direct=\(directToken)"],
            on: directPort
        )
        XCTAssertEqual(directAuthResp.status, 403)

        // 4. Direct Network unauthenticated remote request -> 401
        let directUnauthResp = try request(
            "/api/peers",
            hostHeader: "127.0.0.1:\(directPort)",
            on: directPort
        )
        XCTAssertEqual(directUnauthResp.status, 401)

        // 5. Unauthenticated / untrusted remote requests on main listener -> 403
        let noXFF = try request("/api/peers", hostHeader: "mac.ts.net:7443", on: mainPort)
        XCTAssertEqual(noXFF.status, 403)

        let wrongHost = try request(
            "/api/peers",
            hostHeader: "other.ts.net:7443",
            headers: ["X-Forwarded-For": "100.64.0.99"],
            on: mainPort
        )
        XCTAssertEqual(wrongHost.status, 403)

        let funnel = try request(
            "/api/peers",
            hostHeader: "mac.ts.net:7443",
            headers: ["X-Forwarded-For": "100.64.0.99", "Tailscale-Funnel-Request": "?1"],
            on: mainPort
        )
        XCTAssertEqual(funnel.status, 403)

        // 6. Local-only admin route remains rejected (403) for Tailscale remote viewers
        let remoteDirectPost = try request(
            "/api/direct",
            method: "POST",
            hostHeader: "mac.ts.net:7443",
            headers: [
                "X-Forwarded-For": "100.64.0.99",
                "Origin": "https://mac.ts.net:7443",
                "Content-Type": "application/json",
            ],
            body: Data("{\"enabled\":false}".utf8),
            on: mainPort
        )
        XCTAssertEqual(remoteDirectPost.status, 403)
    }
}

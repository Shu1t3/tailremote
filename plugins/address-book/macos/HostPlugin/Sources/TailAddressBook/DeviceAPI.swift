import CryptoKit
import Foundation

struct RegisteredDevice: Decodable, Sendable {
    let id: String
    let name: String
    let host: String
    let port: Int
    let pinSet: Bool
    let revoked: Bool
    let pendingHost: String?
    let pendingPort: Int?
}

enum DeviceError: Error, Equatable {
    case invalidOrigin, invalidHost, invalidPIN, keychain, invalidResponse, rejected(String)
}

private final class NoRedirect: NSObject, URLSessionTaskDelegate {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest,
                    completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

struct DeviceAPI {
    static let session: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.httpShouldSetCookies = false
        config.httpCookieStorage = nil
        config.urlCredentialStorage = nil
        config.urlCache = nil
        config.timeoutIntervalForResource = 15
        return URLSession(configuration: config, delegate: NoRedirect(), delegateQueue: nil)
    }()

    static func origin(_ input: String) throws -> String {
        guard var url = URLComponents(string: input.trimmingCharacters(in: .whitespacesAndNewlines)),
              url.scheme?.lowercased() == "https", let host = url.host, !host.isEmpty,
              url.user == nil, url.password == nil, url.fragment == nil, url.query == nil,
              url.path.isEmpty || url.path == "/", (1...65535).contains(url.port ?? 443)
        else { throw DeviceError.invalidOrigin }
        url.path = ""
        url.scheme = "https"
        url.host = host.lowercased()
        if url.port == 443 { url.port = nil }
        guard let origin = url.url?.absoluteString else { throw DeviceError.invalidOrigin }
        return origin
    }

    static func invitation(_ input: String) throws -> (origin: String, token: String) {
        let link = input.trimmingCharacters(in: .whitespacesAndNewlines)
        let parts = link.components(separatedBy: "/#enroll=")
        guard parts.count == 2, !parts[0].contains("\\"),
              parts[1].range(of: #"^tr1_[A-Za-z0-9_-]{43}$"#, options: .regularExpression) != nil
        else { throw DeviceError.rejected("invalid_invitation") }
        return (try origin(parts[0]), parts[1])
    }

    static func address(_ url: URL?) throws -> [String: Any] {
        guard let url, url.scheme == "https", let host = url.host, host.hasSuffix(".ts.net") else {
            throw DeviceError.invalidHost
        }
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
        return ["host": host, "port": url.port ?? 443, "version": version]
    }

    static func pin(_ new: String, _ confirmation: String, current: String?) throws -> [String: Any] {
        func valid(_ value: String) -> Bool {
            value.utf8.count == 6 && value.utf8.allSatisfy { (48...57).contains($0) }
        }
        guard valid(new), new == confirmation, current.map(valid) ?? true else { throw DeviceError.invalidPIN }
        var body = ["pin": new, "confirmation": confirmation]
        body["currentPin"] = current
        return body
    }

    let origin: String
    let key: Curve25519.Signing.PrivateKey

    func enrollment(_ endpoint: [String: Any], name: String, secret: String) throws -> URLRequest {
        try request("", body: endpoint.merging([
            "name": name, "platform": "macos", "secret": secret,
            "publicKey": key.publicKey.rawRepresentation.base64EncodedString()
        ]) { old, _ in old })
    }

    func request(_ suffix: String, body: [String: Any], server: Bool = false) throws -> URLRequest {
        let path = (server ? "/api/v2/devices" : "/api/v1/devices") + suffix
        guard let url = URL(string: origin + path), url.path == path else { throw DeviceError.invalidOrigin }
        let time = String(Int(Date().timeIntervalSince1970))
        let nonce = UUID().uuidString
        let payload = try JSONSerialization.data(withJSONObject: body)
        let message = Data("POST\n\(path)\n\(time)\n\(nonce)\n".utf8) + payload
        let signature = try key.signature(for: message)
        var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 12)
        request.httpMethod = "POST"
        request.httpBody = payload
        request.setValue(origin, forHTTPHeaderField: "Origin")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.setValue(time, forHTTPHeaderField: "X-Device-Time")
        request.setValue(nonce, forHTTPHeaderField: "X-Device-Nonce")
        request.setValue(signature.base64EncodedString(), forHTTPHeaderField: "X-Device-Signature")
        return request
    }

    private func perform(_ request: URLRequest) async throws -> Data {
        let (data, response) = try await Self.session.data(for: request)
        guard let response = response as? HTTPURLResponse else { throw DeviceError.invalidResponse }
        if response.statusCode == 429 { throw DeviceError.rejected("rate_limited") }
        guard response.statusCode == 201 || response.statusCode == 200 else {
            struct Failure: Decodable { let code: String }
            let failure = try? JSONDecoder().decode(Failure.self, from: data)
            throw DeviceError.rejected(failure?.code ?? "")
        }
        return data
    }

    func send(_ request: URLRequest) async throws -> RegisteredDevice {
        let data = try await perform(request)
        let device = try JSONDecoder().decode(RegisteredDevice.self, from: data)
        guard !device.id.isEmpty, device.id.utf8.count <= 128,
              device.id.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber || "-_".contains($0)) })
        else { throw DeviceError.invalidResponse }
        return device
    }
}

struct ServerDevice: Codable {
    let id, publicId, mode, name: String
    let pinSet, revoked: Bool

    var formattedID: String {
        [publicId.prefix(4), publicId.dropFirst(4).prefix(4), publicId.suffix(4)].joined(separator: " ")
    }

    func validated(previous: ServerDevice?) throws -> ServerDevice {
        guard mode == "server", LeaseClient.validID(id),
              publicId.utf8.count == 12, publicId.utf8.allSatisfy({ (48...57).contains($0) }),
              previous.map({ $0.id == id && $0.publicId == publicId }) ?? true
        else { throw DeviceError.invalidResponse }
        return self
    }
}

extension DeviceAPI {
    static func checkCapabilities(_ data: Data) throws {
        struct Capabilities: Decodable {
            struct Mode: Decodable {
                let apiVersion, signalingVersion: Int
                let connectById, registrationById: Bool
                let platforms, commands: [String]
            }
            let serverMode: Mode
        }
        guard let mode = try? JSONDecoder().decode(Capabilities.self, from: data).serverMode,
              mode.apiVersion == 2, mode.signalingVersion == 1, mode.registrationById,
              mode.connectById, mode.platforms.contains("macos"),
              Set(["status", "start", "offer", "answer", "end"]).isSubset(of: mode.commands)
        else { throw DeviceError.rejected("unsupported_version") }
    }

    @discardableResult
    func verifyServer(secret: String, migrationID: String? = nil) async throws -> String? {
        var publicID: String?
        let book = BookAPI(origin: origin)
        let session = try await book.login(secret)
        do {
            guard let url = URL(string: origin + "/api/v1/capabilities") else { throw DeviceError.invalidOrigin }
            var req = URLRequest(url: url)
            req.setValue(session.cookie, forHTTPHeaderField: "Cookie")
            req.setValue(origin, forHTTPHeaderField: "Origin")
            let (data, response) = try await Self.session.data(for: req)
            guard (response as? HTTPURLResponse)?.statusCode == 200 else { throw DeviceError.invalidResponse }
            try Self.checkCapabilities(data)
            if let migrationID {
                req.url = URL(string: origin + "/api/v2/devices")
                let (registry, response) = try await Self.session.data(for: req)
                guard (response as? HTTPURLResponse)?.statusCode == 200 else { throw DeviceError.invalidResponse }
                publicID = try Migration.lookup(migrationID, registry: registry)
            }
        } catch {
            try? await book.logout(session.cookie)
            throw error
        }
        try await book.logout(session.cookie)
        return publicID
    }

    func serverEnrollment(name: String, secret: String) throws -> URLRequest {
        try request("", body: [
            "mode": "server", "signalingVersion": 1, "platform": "macos",
            "version": Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev",
            "name": name, "secret": secret, "publicKey": key.publicKey.rawRepresentation.base64EncodedString()
        ], server: true)
    }

    func sendServer(_ request: URLRequest, previous: ServerDevice? = nil) async throws -> ServerDevice {
        let data = try await perform(request)
        return try JSONDecoder().decode(ServerDevice.self, from: data).validated(previous: previous)
    }
}

import Foundation

/// A pending request stays bound to the server and signing key that created it.
struct LeaseClient: Sendable {
    let portal: String
    let post: @Sendable (String, [String: String]) async throws -> (Int, Data)

    static func registered() throws -> Self {
        guard let binding = try DeviceKey.load(), let id = binding.id else { throw DeviceError.keychain }
        return try signed(api: binding.client(), id: id)
    }

    static func signed(api: DeviceAPI, id: String,
                       send: @escaping @Sendable (URLRequest) async throws -> (Int, Data) = { request in
        let (data, response) = try await DeviceAPI.session.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw DeviceError.invalidResponse }
        return (http.statusCode, data)
    }) throws -> Self {
        guard validID(id) else { throw DeviceError.invalidResponse }
        return Self(portal: api.origin) { action, fields in
            var body: [String: Any] = fields
            if let port = fields["port"] { body["port"] = Int(port) }
            return try await send(api.request("/\(id)/\(action)", body: body))
        }
    }

    static func validID(_ value: String) -> Bool {
        !value.isEmpty && value.utf8.count <= 128 &&
            value.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || "-_".contains($0)) }
    }

    struct Reply: Decodable {
        let id, leaseId: String?
        let expiresAt: Int64?
        let pending: Bool?
    }

    func call(_ action: String, _ fields: [String: String]) async throws -> Reply {
        let (status, data) = try await post(action, fields)
        if status >= 500 { throw URLError(.badServerResponse) }
        guard status == 200 || (action == "redeem" && status == 202) else {
            struct Failure: Decodable { let code: String }
            let failure = try? JSONDecoder().decode(Failure.self, from: data)
            throw DeviceError.rejected(failure?.code ?? "")
        }
        let reply = try JSONDecoder().decode(Reply.self, from: data)
        guard (status == 202) == (reply.pending == true) else { throw DeviceError.invalidResponse }
        return reply
    }
}

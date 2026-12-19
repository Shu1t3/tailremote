import Foundation

// The previous origin and pinned public ID travel with the original key in
// Keychain. There is no plaintext recovery file or second generated identity.
struct Migration: Codable {
    let source: String
    let publicID: String

    static func lookup(_ id: String, registry: Data) throws -> String {
        struct Item: Decodable {
            let id, platform, mode, publicId: String
            let revoked, pinSet: Bool
        }
        struct Registry: Decodable { let devices: [Item] }
        let matches = try JSONDecoder().decode(Registry.self, from: registry).devices.filter { $0.id == id }
        guard LeaseClient.validID(id), matches.count == 1, let item = matches.first,
              item.platform == "macos", item.mode == "tailscale", !item.revoked, item.pinSet,
              item.publicId.utf8.count == 12, item.publicId.utf8.allSatisfy({ (48...57).contains($0) })
        else { throw DeviceError.rejected("migration_unavailable") }
        return item.publicId
    }

    func request(_ binding: DeviceKey, secret: String) throws -> URLRequest {
        guard let id = binding.id, LeaseClient.validID(id), !secret.isEmpty else { throw DeviceError.invalidResponse }
        return try binding.client().request("/\(id)/mode", body: [
            "mode": "server", "signalingVersion": 1, "publicId": publicID, "secret": secret
        ], server: true)
    }

    func verify(_ result: ServerDevice, key: DeviceKey) throws {
        guard result.id == key.id, result.publicId == publicID, result.pinSet, !result.revoked else {
            throw DeviceError.rejected("migration_unavailable")
        }
        _ = try result.validated(previous: nil)
    }

    func verifyRollback(_ result: RegisteredDevice, key: DeviceKey, endpoint: URL) throws {
        guard result.id == key.id, result.pinSet, !result.revoked, result.pendingHost == nil,
              result.host == endpoint.host, result.port == (endpoint.port ?? 443) else {
            throw DeviceError.rejected("migration_unavailable")
        }
    }
}

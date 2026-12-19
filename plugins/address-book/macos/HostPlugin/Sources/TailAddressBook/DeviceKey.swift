import CryptoKit
import Foundation
import Security

// Store the binding and private key together. A lost enrollment response can be
// retried with the same key even after a restart. No password or PIN is persisted.
struct DeviceKey: Codable {
    private(set) var origin: String
    var id: String?
    private let rawKey: Data

    init(origin: String) {
        self.origin = origin
        rawKey = Curve25519.Signing.PrivateKey().rawRepresentation
    }

    func relocated(to origin: String) throws -> DeviceKey {
        var copy = self
        copy.origin = try DeviceAPI.origin(origin)
        return copy
    }

    func client() throws -> DeviceAPI {
        try DeviceAPI(origin: DeviceAPI.origin(origin), key: .init(rawRepresentation: rawKey))
    }

    private static let storage = CredentialStore<DeviceKey>(service: "device", account: "primary")
    static func load() throws -> DeviceKey? { try storage.load() }
    func save() throws { try Self.storage.save(self) }
    static func remove() throws { try storage.remove() }
}

struct CredentialStore<Value: Codable> {
    let service: String
    let account: String
    private var query: [String: Any] { [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: "com.reddawn.tailremote.address-book." + service,
        kSecAttrAccount as String: account
    ] }

    func load() throws -> Value? {
        var request = query
        request[kSecReturnData as String] = true
        var item: CFTypeRef?
        let status = SecItemCopyMatching(request as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = item as? Data,
              let value = try? JSONDecoder().decode(Value.self, from: data)
        else { throw DeviceError.keychain }
        return value
    }

    func save(_ value: Value) throws {
        let attributes: [String: Any] = [kSecValueData as String: try JSONEncoder().encode(value)]
        var status = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if status == errSecItemNotFound {
            var insert = query
            insert[kSecValueData as String] = attributes[kSecValueData as String]
            insert[kSecAttrAccessible as String] = kSecAttrAccessibleWhenUnlockedThisDeviceOnly
            status = SecItemAdd(insert as CFDictionary, nil)
        }
        guard status == errSecSuccess else { throw DeviceError.keychain }
    }

    func remove() throws {
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw DeviceError.keychain }
    }
}

// A legacy build must never find a v2 signing key in its v1 account.
struct ServerBinding: Codable {
    static let store = CredentialStore<ServerBinding>(service: "device", account: "server-v2")
    let key: DeviceKey
    var device: ServerDevice?
    var approved = false
    var migration: Migration?
}

enum DeviceMode: String {
    case moving = "server-v2-moving", returning = "server-v2-returning"
    case standalone, legacy = "managed-v1", pending = "server-v2-pending", active = "server-v2-active", blocked

    var requiresServerMode: Bool { self != .standalone && self != .legacy }

    static func read(_ marker: URL) -> Self {
        var info = stat()
        guard lstat(marker.path, &info) == 0 else { return errno == ENOENT ? .standalone : .blocked }
        guard info.st_mode & S_IFMT == S_IFREG, info.st_size < 64,
              let text = try? String(contentsOf: marker, encoding: .utf8),
              let mode = DeviceMode(rawValue: text), mode != .standalone else { return .blocked }
        return mode
    }
}

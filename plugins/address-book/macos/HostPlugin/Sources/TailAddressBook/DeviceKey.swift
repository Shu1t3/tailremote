import CryptoKit
import Foundation
import Security

// Store the binding and private key together. A lost enrollment response can be
// retried with the same key even after a restart. No password or PIN is persisted.
struct DeviceKey: Codable {
    let origin: String
    var id: String?
    private let rawKey: Data

    init(origin: String) {
        self.origin = origin
        rawKey = Curve25519.Signing.PrivateKey().rawRepresentation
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

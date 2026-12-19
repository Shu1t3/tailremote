import Foundation
import CryptoKit

/// The bearer cookie stays in the Keychain. Logout also makes any stale disk
/// copy unreadable, even if an interrupted write left a temporary file.
struct BookCache {
    let id: String
    let file: URL

    init(profile: String, origin: String, directory: URL = .cachesDirectory) {
        id = Self.identifier(profile + "\n" + origin)
        file = directory.appendingPathComponent("TailRemote/AddressBook/" + id)
    }

    static func identifier(_ input: String) -> String {
        SHA256.hash(data: Data(input.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    var credentials: CredentialStore<BookSession> { CredentialStore(service: "session", account: id) }

    var favorites: Set<String> {
        get { Set(UserDefaults.standard.stringArray(forKey: "book.stars." + id) ?? []) }
        nonmutating set { UserDefaults.standard.set(Array(newValue), forKey: "book.stars." + id) }
    }

    private func key(_ session: BookSession) -> SymmetricKey {
        SymmetricKey(data: SHA256.hash(data: Data((id + session.cookie).utf8)))
    }

    func read(_ session: BookSession) -> DirectorySnapshot? {
        guard session.expires > Date(), let bytes = try? Data(contentsOf: file),
              let box = try? AES.GCM.SealedBox(combined: bytes),
              let data = try? AES.GCM.open(box, using: key(session)),
              let result = try? JSONDecoder().decode(DirectorySnapshot.self, from: data),
              result.cacheUntil > Date() else {
            remove()
            return nil
        }
        return result
    }

    func write(_ snapshot: DirectorySnapshot, session: BookSession) throws {
        guard snapshot.cacheUntil > Date(), session.expires > Date() else { return remove() }
        let bytes = try JSONEncoder().encode(snapshot)
        let box = try AES.GCM.seal(bytes, using: key(session))
        guard let data = box.combined else { throw BookAPI.Failure.invalidResponse }
        try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true,
                                                attributes: [.posixPermissions: 0o700])
        try data.write(to: file, options: .atomic)
    }

    func remove() { try? FileManager.default.removeItem(at: file) }
}

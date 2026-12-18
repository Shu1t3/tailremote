#if DEBUG
import Foundation

/// A registered Tailscale origin, never a share link containing credentials.
public struct ManagedAddress: Sendable {
    public let url: URL

    public static func openFromArguments(_ arguments: [String], open: (URL, String) -> Void) {
        guard let index = arguments.firstIndex(of: "--open-managed"),
              let value = arguments.dropFirst(index + 1).first,
              let address = ManagedAddress(value), let host = address.url.host else { return }
        open(address.url, host)
    }

    public init?(_ value: String) {
        guard let parts = URLComponents(string: value), parts.scheme == "https",
              let host = parts.host, host.hasSuffix(".ts.net"),
              host.split(separator: ".", omittingEmptySubsequences: false).allSatisfy({
                  !$0.isEmpty && $0.first != "-" && $0.last != "-" &&
                  $0.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-") }
              }),
              parts.user == nil, parts.password == nil, parts.query == nil, parts.fragment == nil,
              parts.path.isEmpty || parts.path == "/", (1...65535).contains(parts.port ?? 443),
              let url = parts.url else { return nil }
        self.url = url
    }
}

/// Stage 0 models one browser and one offer. The authority is injected by the test host.
public actor PrototypeAccess {
    private let close: @Sendable (String) async -> Void
    private var grant: UUID?
    private var deadline = ContinuousClock.now
    private var timer: Task<Void, Never>?
    private var reserved = false
    private var session: String?

    public init(close: @escaping @Sendable (String) async -> Void) {
        self.close = close
    }

    public static let loginPage = """
    <!doctype html><html lang="ru"><meta charset="utf-8"><title>TailRemote · Прототип</title>
    <form method="post" action="/api/prototype/approve">
    <label>Одноразовый код прототипа <input name="ticket" type="password" required autocomplete="off"></label>
    <button>Подключиться</button></form></html>
    """

    /// Debug-only stand-in for the server. Consume a locally provisioned UUID once.
    public func redeem(_ body: Data, ticket: URL) -> String? {
        guard grant == nil, let text = try? String(contentsOf: ticket, encoding: .utf8),
              let code = UUID(uuidString: text.trimmingCharacters(in: .whitespacesAndNewlines)),
              body == Data("ticket=\(code.uuidString)".utf8),
              (try? FileManager.default.removeItem(at: ticket)) != nil else { return nil }
        return approve()
    }

    public func approve(for lifetime: Duration = .seconds(120)) -> String? {
        guard grant == nil, lifetime > .zero else { return nil }
        let id = UUID()
        grant = id
        deadline = .now + min(lifetime, .seconds(120))
        timer = Task { [weak self, deadline] in
            do { try await Task.sleep(until: deadline, clock: .continuous) }
            catch { return }
            await self?.expire(id)
        }
        return "__Host-tr-prototype=" + id.uuidString
    }

    public func expire(_ id: UUID) async {
        if grant == id { await revoke() }
    }

    public func revoke() async {
        timer?.cancel()
        let old = session
        grant = nil
        reserved = false
        session = nil
        if let old { await close(old) }
    }

    public func authorize(cookie: String?, method: String, path: String) -> Bool {
        guard let grant, ContinuousClock.now < deadline,
              cookie?.split(separator: ";").contains(where: {
                  $0.trimmingCharacters(in: .whitespaces) == "__Host-tr-prototype=" + grant.uuidString
              }) == true else { return false }
        if method == "GET" && (!path.hasPrefix("/api/") || path == "/api/status") { return true }
        guard let session else { return method == "POST" && path == "/api/offer" && !reserved }
        let base = "/api/sessions/" + session
        switch method {
        case "DELETE": return path == base
        case "GET": return path == base + "/stats"
        case "POST": return ["/audio", "/display", "/stream"].contains { path == base + $0 }
        default: return false
        }
    }

    // Reserve after reading the request body so racing offers cannot both start media.
    public func reserve(cookie: String?) -> UUID? {
        guard authorize(cookie: cookie, method: "POST", path: "/api/offer") else { return nil }
        reserved = true
        return grant
    }

    public func bind(_ id: String, to reservation: UUID) async -> Bool {
        guard reservation == grant, reserved, session == nil, ContinuousClock.now < deadline else {
            await close(id)
            return false
        }
        session = id
        return true
    }
}
#endif

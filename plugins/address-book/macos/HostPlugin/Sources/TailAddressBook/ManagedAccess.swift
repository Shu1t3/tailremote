import Foundation

/// Host-only browser cookies never contain server request IDs or lease IDs.
public actor ManagedAccess {
    private final class Browser {
        let id = UUID()
        let origin: String
        let client: LeaseClient
        let request: String
        var deadline: ContinuousClock.Instant
        var polling = false
        var lease: String?
        var reserved = false
        var session: String?
        var started = false
        var retryStarted = false
        var expiry, renewal: Task<Void, Never>?

        init(origin: String, client: LeaseClient, request: String, deadline: ContinuousClock.Instant) {
            self.origin = origin
            self.client = client
            self.request = request
            self.deadline = deadline
        }
    }

    private let close: @Sendable (String) async -> Void
    private let client: @Sendable () throws -> LeaseClient
    private let lifetime, renewAfter: Duration
    private var browsers: [UUID: Browser] = [:]
    private var generation = UUID()
    private var creating = 0

    public init(close: @escaping @Sendable (String) async -> Void) {
        self.close = close
        client = { try LeaseClient.registered() }
        lifetime = .seconds(120)
        renewAfter = .seconds(30)
    }

    #if DEBUG
    public init(testPortal: String, lifetime: Duration = .seconds(120), renewAfter: Duration = .seconds(30),
                post: @escaping @Sendable (String, [String: String]) async throws -> (Int, Data),
                close: @escaping @Sendable (String) async -> Void) {
        self.close = close
        client = { LeaseClient(portal: testPortal, post: post) }
        self.lifetime = min(lifetime, .seconds(120))
        self.renewAfter = renewAfter
    }
    #endif

    private func browser(_ cookie: String?) -> Browser? {
        let prefix = "__Host-tr-managed="
        let values = cookie?.split(separator: ";").map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { $0.hasPrefix(prefix) }
        guard let values, values.count == 1, let id = UUID(uuidString: String(values[0].dropFirst(prefix.count))),
              let b = browsers[id], b.deadline > .now else { return nil }
        return b
    }

    // Count request latency against the local time budget. Clock corrections and
    // delayed responses must never extend the grace period past 120 seconds.
    private func deadline(_ reply: LeaseClient.Reply, since start: ContinuousClock.Instant) throws -> ContinuousClock.Instant {
        guard let seconds = reply.expiresAt else { throw DeviceError.invalidResponse }
        let remaining = Double(seconds) - Date().timeIntervalSince1970
        guard remaining > 0 else { throw DeviceError.invalidResponse }
        let until = min(start + lifetime, ContinuousClock.now + .seconds(min(remaining, 120)))
        guard until > .now else { throw DeviceError.invalidResponse }
        return until
    }

    public func begin(origin: String) async throws -> (cookie: String, portal: URL) {
        guard browsers.count + creating < 128, let url = URL(string: try DeviceAPI.origin(origin)),
              let host = url.host, host.hasSuffix(".ts.net") else { throw DeviceError.invalidHost }
        creating += 1
        defer { creating -= 1 }
        let epoch = generation
        // A locked Keychain may block on a system prompt. It must not stall expiry.
        let client = try await Task.detached { [client] in try client() }.value
        guard generation == epoch else { throw DeviceError.rejected("expired") }
        let start = ContinuousClock.now
        let reply = try await client.call("access-requests", ["host": host, "port": String(url.port ?? 443)])
        guard epoch == generation, let request = reply.id, LeaseClient.validID(request),
              let portal = URL(string: client.portal + "/#access=" + request) else { throw DeviceError.invalidResponse }
        let b = Browser(origin: origin, client: client, request: request, deadline: try deadline(reply, since: start))
        browsers[b.id] = b
        armExpiry(b)
        return ("__Host-tr-managed=" + b.id.uuidString, portal)
    }

    public func poll(cookie: String?) async throws -> Bool {
        guard let b = browser(cookie) else { throw DeviceError.rejected("expired") }
        if b.lease != nil { return true }
        if b.polling { return false }
        b.polling = true
        defer { b.polling = false }
        let start = ContinuousClock.now
        do {
            let reply = try await b.client.call("redeem", ["requestId": b.request])
            guard browser(cookie) === b else { throw DeviceError.rejected("expired") }
            if reply.pending == true { return false }
            guard let lease = reply.leaseId, LeaseClient.validID(lease) else { throw DeviceError.invalidResponse }
            b.lease = lease
            b.deadline = try deadline(reply, since: start)
            armExpiry(b)
            return true
        } catch {
            if !(error is URLError) { await finish(b.id, "failed") }
            throw error
        }
    }

    public func authorize(cookie: String?, method: String, path: String, origin: String) -> Bool {
        guard let b = browser(cookie), b.origin == origin, b.lease != nil else { return false }
        if method == "GET" && (!path.hasPrefix("/api/") || path == "/api/status") { return true }
        guard let session = b.session else { return method == "POST" && path == "/api/offer" && !b.reserved }
        let base = "/api/sessions/" + session
        switch method {
        case "DELETE": return path == base
        case "GET": return path == base + "/stats"
        case "POST": return ["/audio", "/display", "/stream"].contains { path == base + $0 }
        default: return false
        }
    }

    public func reserve(cookie: String?, origin: String) async -> UUID? {
        guard let b = browser(cookie), b.origin == origin, b.lease != nil, !b.reserved else { return nil }
        b.reserved = true
        // A redeemed cookie alone must not start a new session during an outage.
        let start = ContinuousClock.now
        guard await renew(b.id, active: false), browser(cookie) === b else { return nil }
        scheduleRenewal(b, from: start)
        return b.id
    }

    public func bind(_ session: String, to reservation: UUID) async -> Bool {
        guard let b = browsers[reservation], b.reserved, b.session == nil, !session.isEmpty,
              b.deadline > .now else {
            await close(session)
            return false
        }
        b.session = session
        return true
    }

    public func connected(_ session: String) async {
        guard let b = browsers.values.first(where: { $0.session == session }),
              !b.started, let lease = b.lease else { return }
        b.started = true
        b.retryStarted = false
        do { _ = try await b.client.call("started", ["leaseId": lease]) }
        catch is URLError {
            b.started = false
            b.retryStarted = true
        } catch { await finish(b.id, "revoked") }
    }

    private func armExpiry(_ b: Browser) {
        b.expiry?.cancel()
        b.expiry = Task { [weak self, until = b.deadline, id = b.id] in
            do { try await Task.sleep(until: until, clock: .continuous) }
            catch { return }
            await self?.timeout(id)
        }
    }

    private func timeout(_ id: UUID) async {
        guard let b = browsers[id], .now >= b.deadline else { return }
        b.expiry = nil
        await finish(id, "expired")
    }

    private func scheduleRenewal(_ b: Browser, from start: ContinuousClock.Instant) {
        let next = start + renewAfter
        b.renewal = Task { [weak self, next, id = b.id] in
            do { try await Task.sleep(until: next, clock: .continuous) }
            catch { return }
            await self?.refresh(id)
        }
    }

    private func refresh(_ id: UUID) async {
        browsers[id]?.renewal = nil
        guard let b = browsers[id] else { return }
        let start = ContinuousClock.now
        if await renew(id, active: true), browsers[id] === b {
            scheduleRenewal(b, from: start)
            if b.retryStarted, let session = b.session { await connected(session) }
        }
    }

    private func renew(_ id: UUID, active: Bool) async -> Bool {
        guard let b = browsers[id], let lease = b.lease else { return false }
        let start = ContinuousClock.now
        do {
            let reply = try await b.client.call("renew", ["leaseId": lease])
            guard browsers[id] === b, b.deadline > .now, reply.leaseId == lease else { throw DeviceError.invalidResponse }
            b.deadline = try deadline(reply, since: start)
            armExpiry(b)
            return true
        } catch is URLError where active {
            // Leave the independent expiry task armed, even during a hung renewal.
            if browsers[id] === b && b.deadline > .now { scheduleRenewal(b, from: start) }
            return false
        } catch {
            await finish(id, "revoked")
            return false
        }
    }

    public func ended(_ session: String) async {
        guard let b = browsers.values.first(where: { $0.session == session }) else { return }
        b.session = nil
        await finish(b.id, "closed")
    }

    public func expire(_ id: UUID) async { await finish(id, "failed") }

    public func cancel(cookie: String?) async {
        if let b = browser(cookie) { await finish(b.id, "test") }
    }

    public func revokeAll() async {
        generation = UUID()
        let old = browsers.values
        browsers.removeAll()
        for b in old { await closeBrowser(b, "revoked") }
    }

    private func finish(_ id: UUID, _ reason: String) async {
        guard let b = browsers.removeValue(forKey: id) else { return }
        await closeBrowser(b, reason)
    }

    private func closeBrowser(_ b: Browser, _ reason: String) async {
        b.expiry?.cancel()
        b.renewal?.cancel()
        if let session = b.session { await close(session) }
        if let lease = b.lease {
            Task { [client = b.client] in
                _ = try? await client.call("end", ["leaseId": lease, "reason": reason])
            }
        }
    }
}

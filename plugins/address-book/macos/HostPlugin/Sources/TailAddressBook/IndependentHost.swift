import AppKit
#if canImport(CBookTransport)
import CBookTransport

@MainActor
public protocol IndependentCapture: AnyObject {
    func start(_ stream: IndependentStream, display: UInt32) async throws
    func input(_ data: Data)
    func quality(fps: Int, kbps: Int) async throws
    func audio(_ enabled: Bool) async throws
    func display(_ id: UInt32) async throws
    func keyframe()
    func close()
}

public final class IndependentStream: @unchecked Sendable {
    fileprivate let id: UInt64
    public let profileID: String
    public let hasAudio: Bool
    public var active: Bool { bookActive(id) != 0 }
    public func fail() { bookFail(id) }

    fileprivate init?(_ id: UInt64) {
        self.id = id
        var profile = [UInt8](repeating: 0, count: 16)
        let audio = bookProfile(id, &profile)
        guard audio >= 0 else { return nil }
        profileID = String(decoding: profile.prefix(while: { $0 != 0 }), as: UTF8.self)
        hasAudio = audio != 0
    }

    private func send(_ data: Data, _ timestamp: UInt32, _ kind: Int32) -> Bool {
        guard let size = Int32(exactly: data.count), size > 0 else { return false }
        return data.withUnsafeBytes { bytes in
            bookSend(id, UnsafeMutablePointer(mutating: bytes.bindMemory(to: UInt8.self).baseAddress),
                     size, timestamp, kind) != 0
        }
    }

    public func video(_ data: Data, timestamp: UInt32, keyframe: Bool) -> Bool {
        send(data, timestamp, keyframe ? 2 : 1)
    }

    public func audio(_ data: Data, timestamp: UInt32) -> Bool {
        send(data, timestamp, 0)
    }
}
#endif

@MainActor
public final class IndependentHost {
    public var sessionCount: Int {
        #if canImport(CBookTransport)
        return stream == nil ? 0 : 1
        #else
        return 0
        #endif
    }

    private(set) var online = false
    private(set) var revoked = false
    private var probeDeadline: ContinuousClock.Instant?
    var probed: Bool {
        guard online, let probeDeadline else { return false }
        #if canImport(CBookTransport)
        return probeDeadline > .now && bookLive(handle) != 0
        #else
        return false
        #endif
    }
    private(set) var route: String?

    #if canImport(CBookTransport)
    public var makeCapture: (() -> IndependentCapture)?
    private var worker: Task<Void, Never>?
    private var handle: UInt64 = 0
    private var capture: IndependentCapture?
    private var stream: IndependentStream?
    private var observers: [NSObjectProtocol] = []
    private var resumeConnection: (() -> Void)?

    private func reset() {
        online = false
        probeDeadline = nil
        route = nil
        bookStopHost(handle)
        handle = 0
        capture?.close()
        capture = nil
        stream = nil
    }

    private func suspend() {
        worker?.cancel()
        worker = nil
        reset()
    }

    private func observePower() {
        let center = NSWorkspace.shared.notificationCenter
        observers = [NSWorkspace.willSleepNotification, NSWorkspace.didWakeNotification].map { name in
            center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated {
                    self?.powerChanged(name)
                }
            }
        }
    }

    func powerChanged(_ name: Notification.Name) {
        suspend()
        if name == NSWorkspace.didWakeNotification { resumeConnection?() }
    }

    // One blocking read off the main thread. The bounded Go queue owns event
    // order and cancels the channel if capture cannot keep up.
    private static func next(_ id: UInt64) async -> BookEvent? {
        await withCheckedContinuation { continuation in
            DispatchQueue.global(qos: .userInitiated).async {
                var event = BookEvent()
                let ok = bookNext(id, &event)
                continuation.resume(returning: ok != 0 ? event : nil)
            }
        }
    }

    private func receive(_ event: BookEvent, display: UInt32, control: Bool) async {
        let kind = Int(event.kind)
        switch kind {
        case BookOnline: online = true
        case BookProbe where !control: probeDeadline = .now + .seconds(60)
        case BookEnd where event.stream == stream?.id:
            capture?.close()
            capture = nil
            stream = nil
            route = nil
        case BookStart where control:
            guard let next = IndependentStream(event.stream) else { return }
            guard capture == nil, let receiver = makeCapture?() else { next.fail(); return }
            stream = next
            capture = receiver
            do { try await receiver.start(next, display: display) }
            catch { next.fail() }
        default:
            guard control, let stream, event.stream == stream.id, stream.active, let capture else { return }
            do {
                switch kind {
                case BookRoute: route = event.first == 1 ? "Через ретранслятор" : "Напрямую"
                case BookInput:
                    let packet = withUnsafeBytes(of: event.bytes) { Data($0.prefix(Int(event.first))) }
                    capture.input(packet)
                case BookQuality: try await capture.quality(fps: Int(event.first), kbps: Int(event.second))
                case BookAudio: try await capture.audio(event.first != 0)
                case BookDisplay: try await capture.display(event.first)
                case BookKeyframe: capture.keyframe()
                default: break
                }
            } catch { stream.fail() }
        }
    }

    private func run(origin: String, id: String, seed: Data, control: Bool) async {
        var delay = 1
        while !Task.isCancelled {
            let main = CGMainDisplayID()
            let ids = NSScreen.screens.compactMap { ($0.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value }
            let displays = ([main] + ids.filter { $0 != main }).map(String.init).joined(separator: ",")
            let current = origin.withCString { url in
                id.withCString { device in
                    displays.withCString { list in
                        seed.withUnsafeBytes { key in
                            bookStartHost(UnsafeMutablePointer(mutating: url), UnsafeMutablePointer(mutating: device),
                                          UnsafeMutablePointer(mutating: key.bindMemory(to: UInt8.self).baseAddress),
                                          Int32(seed.count), control ? 1 : 0, UnsafeMutablePointer(mutating: list))
                        }
                    }
                }
            }
            guard current != 0 else { return }
            handle = current
            let start = ContinuousClock.now
            while !Task.isCancelled, let event = await Self.next(current) {
                guard !Task.isCancelled, current == handle else { return }
                await receive(event, display: main, control: control)
            }
            guard !Task.isCancelled, current == handle else { return }
            if bookRevoked(current) != 0 {
                reset()
                revoked = true
                resumeConnection = nil
                return
            }
            if online && start.duration(to: .now) > .seconds(30) { delay = 1 }
            reset()
            try? await Task.sleep(for: .milliseconds(Int.random(in: 500...1000) * delay))
            delay = min(delay * 2, 60)
        }
    }
    #endif

    func connect(origin: String, id: String, seed: Data, control: Bool) {
        stop()
        revoked = false
        #if canImport(CBookTransport)
        guard seed.count == 32 else { return }
        resumeConnection = { [weak self] in
            self?.worker = Task { [weak self] in
                await self?.run(origin: origin, id: id, seed: seed, control: control)
            }
        }
        observePower()
        resumeConnection?()
        #endif
    }

    func stop() {
        #if canImport(CBookTransport)
        let center = NSWorkspace.shared.notificationCenter
        observers.forEach { center.removeObserver($0) }
        observers.removeAll()
        resumeConnection = nil
        suspend()
        #endif
    }
}

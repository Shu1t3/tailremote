#if ADDRESS_BOOK
import Foundation
import VideoToolbox
import AppKit
import CBookTransport
@testable import TailAddressBook

// Real VideoToolbox and AudioToolbox, synthetic picture and silence. Only the WSS
// fixture uses loopback. Never attach ScreenCaptureKit or issue input events.
private final class FixtureSink: ExternalCaptureSink, @unchecked Sendable {
    let profileID = "42e01f"
    let hasAudio = true
    let lock = NSLock()
    private var videoCount = 0
    private var audioCount = 0
    private var live = true
    var active: Bool { lock.withLock { live } }
    func stop() { lock.withLock { live = false } }
    var counts: [Int] { lock.withLock { [videoCount, audioCount] } }
    func video(_ data: Data, timestamp: UInt32, keyframe: Bool) -> Bool {
        precondition(active && keyframe && timestamp == 90000)
        precondition(data.starts(with: [0, 0, 0, 1]) && data[4] & 31 == 7)
        lock.withLock { videoCount += 1 }
        return true
    }
    func audio(_ data: Data, timestamp: UInt32) -> Bool {
        precondition(active && !data.isEmpty)
        lock.withLock { audioCount += 1 }
        return true
    }
}

enum ServerCaptureCheck {
    @MainActor static func run() async throws {
        let pointer = bookFixture()!
        let host = IndependentHost()
        host.connect(origin: String(cString: pointer), id: "mac", seed: Data(count: 32), control: false)
        free(pointer)
        func wait(_ ready: () -> Bool) async throws {
            for _ in 0..<200 {
                if ready() { return }
                try await Task.sleep(for: .milliseconds(25))
            }
            preconditionFailure("WSS state timeout")
        }
        try await wait { host.probed && host.online }
        host.powerChanged(NSWorkspace.willSleepNotification)
        precondition(!host.online && !host.probed)
        host.powerChanged(NSWorkspace.didWakeNotification)
        try await wait { host.online && bookFixtureCount() == 2 }
        precondition(!host.probed)
        bookFixtureDisconnect()
        try await wait { !host.online }
        try await wait { host.online && bookFixtureCount() == 3 }
        precondition(!host.probed)
        host.powerChanged(NSWorkspace.didWakeNotification)
        try await wait { host.revoked }
        precondition(!host.online && !host.probed)
        host.stop()
        bookFixtureClose()
        print("WSS probe, sleep, wake and reconnect OK")

        var accessUnit = Data([0, 0, 0, 3, 0x65, 1, 2, 0, 0, 0, 2, 0x06, 3])
        precondition(accessUnit.withUnsafeMutableBytes(TailRTCSession.convertAVCCToAnnexB))
        precondition(accessUnit == Data([0, 0, 0, 1, 0x65, 1, 2, 0, 0, 0, 1, 0x06, 3]))
        for bytes: [UInt8] in [[], [0, 0, 0], [0, 0, 0, 0], [255, 255, 255, 255],
                               [0, 0, 0, 2, 0x65], [0, 0, 0, 1, 0x65, 0]] {
            var data = Data(bytes)
            precondition(!data.withUnsafeMutableBytes(TailRTCSession.convertAVCCToAnnexB))
        }
        let session = ServerCapture()
        session.close()
        session.close()
        do {
            try await session.audio(true)
            preconditionFailure("Accepted audio")
        } catch is MediaError {}
        do {
            try await session.quality(fps: 30, kbps: 4000)
            preconditionFailure("Accepted quality")
        } catch is MediaError {}
        do {
            try await session.display(1)
            preconditionFailure("Accepted display")
        } catch is MediaError {}

        let sink = FixtureSink()
        let encoder = TailRTCSession(externalStream: sink, useSystemAudioCapture: false)
        defer { encoder.close() }
        precondition(encoder.rtc == nil)
        encoder.enableAudioPipeline()
        let silence = [Int16](repeating: 0, count: 960 * 2 * 4)
        silence.withUnsafeBufferPointer { encoder.pushAudioPCM($0, hostTime: 0) }
        var image: CVPixelBuffer?
        let attrs = [kCVPixelBufferIOSurfacePropertiesKey: [:] as NSDictionary] as CFDictionary
        let status = CVPixelBufferCreate(nil, 640, 480, kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
                                         attrs, &image)
        guard status == noErr, let image else { throw MediaError("No test buffer.") }
        encoder.pushVideoFrame(image, timestampNs: 1_000_000_000, forceKeyFrame: true)
        guard let vt = encoder.vtEncoder?.session else { throw MediaError("Encoder unavailable.") }
        VTCompressionSessionCompleteFrames(vt, untilPresentationTimeStamp: .invalid)
        let counts = sink.counts
        precondition(counts[0] == 1 && counts[1] > 0)
        sink.stop()
        silence.withUnsafeBufferPointer { encoder.pushAudioPCM($0, hostTime: 0) }
        encoder.pushVideoFrame(image, timestampNs: 2_000_000_000, forceKeyFrame: true)
        VTCompressionSessionCompleteFrames(vt, untilPresentationTimeStamp: .invalid)
        precondition(sink.counts == counts)
        print("Server capture H.264 + Opus OK")
    }
}
#endif

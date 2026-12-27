import Foundation

struct DesktopPeer: Sendable, Equatable {
    let id: String
    let name: String
    let hostName: String?
    let available: Bool
    let latencyMs: Int?
    let networkPath: String?
    let viewing: Bool
    let deviceType: String?
    let url: URL?
    let lan: [LANInterface]
    let lastSeen: Date?

    var primaryLAN: LANInterface? { lan.first }
    var canWake: Bool { !lan.isEmpty }

    init(
        id: String,
        name: String,
        hostName: String? = nil,
        available: Bool,
        latencyMs: Int? = nil,
        networkPath: String? = nil,
        viewing: Bool = false,
        deviceType: String? = nil,
        url: URL? = nil,
        lan: [LANInterface] = [],
        lastSeen: Date? = nil
    ) {
        self.id = id
        self.name = name
        self.hostName = hostName
        self.available = available
        self.latencyMs = latencyMs
        self.networkPath = networkPath
        self.viewing = viewing
        self.deviceType = deviceType
        self.url = url
        self.lan = lan
        self.lastSeen = lastSeen
    }
}

struct ReverseControlActive: Error {}

enum PeerDiscovery {
    private static let directSession: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        config.connectionProxyDictionary = [:]
        return URLSession(configuration: config)
    }()

    static func probeViewing(url: URL, completion: @escaping @Sendable (Bool?) -> Void) {
        let request = URLRequest(url: url.appendingPathComponent("api/device"),
                                 cachePolicy: .reloadIgnoringLocalCacheData,
                                 timeoutInterval: 1.5)
        directSession.dataTask(with: request) { data, response, _ in
            guard let data,
                  (response as? HTTPURLResponse)?.statusCode == 200,
                  let dict = try? JSONObject.decode(data),
                  dict["service"] as? String == "tailremote" else {
                completion(nil)
                return
            }
            completion(JSONObject.bool(dict, "viewing") ?? false)
        }.resume()
    }

    static func parseRFC3339(_ raw: String?) -> Date? {
        guard let raw, !raw.isEmpty else { return nil }
        let b = Array(raw.utf8)
        guard b.count >= 20, b[4] == 45, b[7] == 45, (b[10] == 84 || b[10] == 116 || b[10] == 32),
              b[13] == 58, b[16] == 58 else { return nil }
        func num(_ i: Int, _ len: Int) -> Int? {
            guard i + len <= b.count else { return nil }
            var v = 0
            for k in i..<(i + len) {
                let d = Int(b[k]) - 48
                guard d >= 0 && d <= 9 else { return nil }
                v = v * 10 + d
            }
            return v
        }
        guard let year = num(0, 4), year >= 2000,
              let mon = num(5, 2), (1...12).contains(mon),
              let day = num(8, 2), (1...31).contains(day),
              let hour = num(11, 2), (0...23).contains(hour),
              let min = num(14, 2), (0...59).contains(min),
              let sec = num(17, 2), (0...60).contains(sec) else { return nil }
        var idx = 19
        if idx < b.count && b[idx] == 46 {
            idx += 1
            while idx < b.count && b[idx] >= 48 && b[idx] <= 57 { idx += 1 }
        }
        var tzOffset = 0
        guard idx < b.count else { return nil }
        if b[idx] == 90 || b[idx] == 122 {
            idx += 1
        } else if b[idx] == 43 || b[idx] == 45 {
            let sign = b[idx] == 43 ? 1 : -1
            guard idx + 6 <= b.count, b[idx + 3] == 58,
                  let tzh = num(idx + 1, 2), let tzm = num(idx + 4, 2) else { return nil }
            tzOffset = sign * (tzh * 3600 + tzm * 60)
            idx += 6
        } else {
            return nil
        }
        guard idx == b.count else { return nil }
        var t = tm()
        t.tm_year = Int32(year - 1900)
        t.tm_mon = Int32(mon - 1)
        t.tm_mday = Int32(day)
        t.tm_hour = Int32(hour)
        t.tm_min = Int32(min)
        t.tm_sec = Int32(sec)
        let epoch = timegm(&t)
        guard epoch > 0 else { return nil }
        return Date(timeIntervalSince1970: TimeInterval(epoch - tzOffset))
    }

    static func discoverSync(recent: [String: String]) -> [DesktopPeer] {
        let discovery = LANDiscovery()
        return discovery.scan().sorted {
            if (recent[$0.id] != nil) != (recent[$1.id] != nil) { return recent[$0.id] != nil }
            return $0.name.localizedStandardCompare($1.name) == .orderedAscending
        }
    }

    static func discover(recent: [String: String],
                         completion: @escaping @Sendable (Result<[DesktopPeer], Error>) -> Void) {
        DispatchQueue.global(qos: .utility).async { completion(.success(discoverSync(recent: recent))) }
    }
}

// Never follow a URL supplied in a TXT record. Resolve the advertised service
// and offer only IPv4 endpoints on a directly attached LAN.
private final class LANDiscovery: NSObject, NetServiceBrowserDelegate, NetServiceDelegate {
    private var services: [NetService] = []
    private var peers: [String: DesktopPeer] = [:]
    private let interfaces = WakeOnLAN.activeLANInterfaces()

    func scan() -> [DesktopPeer] {
        let browser = NetServiceBrowser()
        browser.delegate = self
        browser.searchForServices(ofType: DirectNetworkAdvertiser.serviceType, inDomain: DirectNetworkAdvertiser.serviceDomain)
        RunLoop.current.run(until: Date(timeIntervalSinceNow: 1.2))
        browser.stop()
        services.forEach { $0.stop() }
        return Array(peers.values)
    }

    func netServiceBrowser(_ browser: NetServiceBrowser, didFind service: NetService, moreComing: Bool) {
        guard services.count < 128 else { return }
        services.append(service)
        service.delegate = self
        service.resolve(withTimeout: 1)
    }

    func netServiceDidResolveAddress(_ sender: NetService) {
        guard DirectNetworkConfig.isValidPort(sender.port) else { return }
        for data in sender.addresses ?? [] where data.count >= MemoryLayout<sockaddr_in>.size {
            var addr = data.withUnsafeBytes { $0.loadUnaligned(as: sockaddr_in.self) }
            guard addr.sin_family == AF_INET else { continue }
            var buf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
            guard inet_ntop(AF_INET, &addr.sin_addr, &buf, socklen_t(buf.count)) != nil else { continue }
            let ip = String(cString: buf)
            guard !DirectNetwork.isExcludedIPv4(ip), !interfaces.contains(where: { $0.ip == ip }),
                  WakeOnLAN.matchesSubnet(interfaces: interfaces, subnet: nil, ip: ip),
                  let url = URL(string: "http://\(ip):\(sender.port)") else { continue }
            peers[ip] = DesktopPeer(id: ip, name: sender.name, available: true, networkPath: "LAN", url: url)
            return
        }
    }
}

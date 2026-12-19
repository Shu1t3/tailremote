import Foundation
import CryptoKit

@main
struct DeviceCheck {
    static func main() async throws {
        try await checkLeases()
        for bad in ["http://book.example.test", "https://user:secret@book.example.test",
                    "https://book.example.test/t/secret", "https://book.example.test/?token=secret"] {
            precondition((try? DeviceAPI.origin(bad)) == nil)
        }
        precondition((try? DeviceAPI.pin("123456", "123457", current: nil)) == nil)
        precondition((try? DeviceAPI.pin("12345a", "12345a", current: nil)) == nil)
        let origin = try DeviceAPI.origin("https://book.example.test/")
        var source = DeviceKey(origin: "https://old.example.ts.net")
        let api = try source.relocated(to: origin).client()
        let endpoint = try DeviceAPI.address(URL(string: "https://mac.example.ts.net:7443"))

        // Pipe the exact wire fields to the Go API. Only disposable test data crosses the pipe.
        @Sendable func exchange(_ request: URLRequest) throws -> (Int, Data) {
            let frame = try JSONSerialization.data(withJSONObject: [
                "URL": request.url!.absoluteString, "Headers": request.allHTTPHeaderFields!,
                "Body": request.httpBody!.base64EncodedString()
            ])
            FileHandle.standardOutput.write(frame + Data([10]))
            guard let line = readLine(), let code = Int(line.prefix(3)) else { throw DeviceError.invalidResponse }
            return (code, Data(line.dropFirst(3).utf8))
        }

        func submit(_ request: URLRequest) throws -> RegisteredDevice {
            try JSONDecoder().decode(RegisteredDevice.self, from: exchange(request).1)
        }

        let device = try submit(api.enrollment(endpoint, name: "Проверка Mac", secret: "001234"))
        precondition(!device.pinSet && !device.revoked)
        let path = "/\(device.id)"
        let again = try submit(api.enrollment(endpoint, name: device.name, secret: "001234"))
        precondition(again.id == device.id)
        let first = try submit(api.request(path + "/pin", body: DeviceAPI.pin("000123", "000123", current: nil)))
        precondition(first.pinSet)
        let next = try submit(api.request(path + "/pin", body: DeviceAPI.pin("000000", "000000", current: "000123")))
        precondition(next.pinSet)
        let report = try submit(api.request(path + "/heartbeat", body: endpoint))
        precondition(report.id == device.id)
        let lease = try LeaseClient.signed(api: api, id: device.id) { try exchange($0) }
        let request = try await lease.call("access-requests", ["host": "mac.example.ts.net", "port": "7443"])
        let redeem = ["requestId": request.id!]
        let waiting = try await lease.call("redeem", redeem)
        precondition(waiting.pending == true)
        let grant = try await lease.call("redeem", redeem)
        let fields = ["leaseId": grant.leaseId!]
        _ = try await lease.call("started", fields)
        let renewal = try await lease.call("renew", fields)
        precondition(renewal.leaseId == grant.leaseId)
        _ = try await lease.call("end", ["leaseId": grant.leaseId!, "reason": "closed"])
        source.id = device.id
        let publicID = try await checkBook(origin: origin, id: device.id)
        let transfer = Migration(source: source.origin, publicID: publicID)
        try transfer.verifyRollback(report, key: source, endpoint: URL(string: "https://mac.example.ts.net:7443")!)
        precondition((try? transfer.verifyRollback(report, key: source, endpoint: URL(string: "https://wrong.example.ts.net:7443")!)) == nil)
        let staged = ServerBinding(key: try source.relocated(to: origin), migration: transfer)
        let state = try JSONEncoder().encode(staged)
        for _ in 0..<2 {
            // Restart with the same staged binding after a simulated lost response.
            let restored = try JSONDecoder().decode(ServerBinding.self, from: state)
            let request = try restored.migration!.request(restored.key, secret: "001234")
            let result = try JSONDecoder().decode(ServerDevice.self, from: exchange(request).1)
            try transfer.verify(result, key: restored.key)
            let wrong = Migration(source: source.origin, publicID: "bad")
            precondition((try? wrong.verify(result, key: restored.key)) == nil)
        }
        let changed = try api.request(path + "/pin", body: DeviceAPI.pin("000456", "000456", current: "000000"), server: true)
        let saved = try JSONDecoder().decode(ServerDevice.self, from: exchange(changed).1)
        try transfer.verify(saved, key: staged.key)
        let final = try JSONDecoder().decode(ServerDevice.self, from: exchange(api.request(path + "/revoke", body: [:], server: true)).1)
        precondition(final.revoked)
        try checkServer(origin: origin, exchange: exchange)
    }
}

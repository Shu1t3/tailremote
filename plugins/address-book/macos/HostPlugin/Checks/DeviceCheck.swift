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
        let api = DeviceAPI(origin: origin, key: Curve25519.Signing.PrivateKey())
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
        try await checkBook(origin: origin)
        let final = try submit(api.request(path + "/revoke", body: [:]))
        precondition(final.revoked)
        try checkServer(origin: origin, exchange: exchange)
    }
}

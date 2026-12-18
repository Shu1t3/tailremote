import Foundation
import CryptoKit

@main
struct DeviceCheck {
    static func main() throws {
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
        func submit(_ request: URLRequest) throws -> RegisteredDevice {
            let frame = try JSONSerialization.data(withJSONObject: [
                "URL": request.url!.absoluteString, "Headers": request.allHTTPHeaderFields!,
                "Body": request.httpBody!.base64EncodedString()
            ])
            FileHandle.standardOutput.write(frame + Data([10]))
            guard let line = readLine() else { throw DeviceError.invalidResponse }
            return try JSONDecoder().decode(RegisteredDevice.self, from: Data(line.utf8))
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
        let final = try submit(api.request(path + "/revoke", body: [:]))
        precondition(final.revoked)
    }
}

import Foundation

func checkServer(origin: String, exchange: (URLRequest) throws -> (Int, Data)) throws {
    let token = "tr1_" + String(repeating: "A", count: 43)
    let invite = try DeviceAPI.invitation("https://BOOK.example:443/#enroll=" + token)
    precondition(invite.origin == "https://book.example" && invite.token == token)
    for bad in ["http://book.example/", "https://user@book.example/", "https://book.example/a/",
                "https://book.example/?secret=1/", "https://book.example/#x/"] {
        precondition((try? DeviceAPI.invitation(bad + "#enroll=" + token)) == nil)
    }
    for bad in ["password", token + "a", String(token.dropLast()), token + "&x"] {
        precondition((try? DeviceAPI.invitation("https://book.example/#enroll=" + bad)) == nil)
    }
    let tmp = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: tmp) }
    precondition(DeviceMode.read(tmp) == .standalone)
    for mode in [DeviceMode.legacy, .moving, .returning, .pending, .active] {
        try Data(mode.rawValue.utf8).write(to: tmp, options: .atomic)
        precondition(DeviceMode.read(tmp) == mode)
        precondition(DeviceRegistration.requiresServerMode(tmp) == (mode != .legacy))
    }
    for invalid in ["", "standalone", "server-v3-active", "managed-v1\n"] {
        try Data(invalid.utf8).write(to: tmp, options: .atomic)
        precondition(DeviceMode.read(tmp) == .blocked)
        precondition(DeviceRegistration.requiresServerMode(tmp))
    }
    let capabilities = #"{"serverMode":{"apiVersion":2,"signalingVersion":1,"registrationById":true,"connectById":true,"commands":["answer","offer","start","status","end"],"platforms":["macos"]}}"#
    try DeviceAPI.checkCapabilities(Data(capabilities.utf8))
    for bad in ["{}", capabilities.replacingOccurrences(of: "true", with: "false"),
                capabilities.replacingOccurrences(of: "macos", with: "linux")] {
        precondition((try? DeviceAPI.checkCapabilities(Data(bad.utf8))) == nil)
    }

    var binding = ServerBinding(key: DeviceKey(origin: origin))
    let api = try binding.key.client()
    func submit(_ request: URLRequest) throws -> ServerDevice {
        let data = try exchange(request).1
        return try JSONDecoder().decode(ServerDevice.self, from: data).validated(previous: binding.device)
    }
    let first = try submit(api.serverEnrollment(name: "Mac", secret: "001234"))
    precondition(!first.pinSet && !first.revoked && first.formattedID.count == 14)
    binding.device = first
    let restored = try JSONDecoder().decode(ServerBinding.self, from: JSONEncoder().encode(binding))
    let client = try restored.key.client()
    let again = try submit(client.serverEnrollment(name: "Mac", secret: "001234"))
    precondition(first.publicId == again.publicId)
    let path = "/\(again.id)"
    for (pin, old) in [("000123", nil), ("000000", "000123")] {
        let next = try submit(client.request(path + "/pin", body: DeviceAPI.pin(pin, pin, current: old), server: true))
        precondition(next.pinSet && !next.revoked)
    }
    let final = try submit(client.request(path + "/revoke", body: [:], server: true))
    precondition(final.revoked && !final.pinSet)
}

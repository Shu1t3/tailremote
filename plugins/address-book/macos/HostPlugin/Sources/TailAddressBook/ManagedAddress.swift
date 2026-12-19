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
#endif

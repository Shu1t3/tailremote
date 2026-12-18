// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "TailAddressBook",
    platforms: [.macOS(.v13)],
    products: [.library(name: "TailAddressBook", targets: ["TailAddressBook"])],
    targets: [.target(name: "TailAddressBook")]
)

// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "avm",
    platforms: [.macOS(.v14)],
    targets: [.executableTarget(name: "avm-agent")]
)

// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "RDatabase",
    platforms: [
        .iOS(.v15),
        .macOS(.v12),
    ],
    products: [
        .library(name: "RDatabase", targets: ["RDatabase"]),
    ],
    targets: [
        .target(name: "RDatabase"),
        .testTarget(name: "RDatabaseTests", dependencies: ["RDatabase"]),
    ]
)

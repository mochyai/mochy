// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "MochyCore",
    platforms: [
        .iOS(.v26),
        .macOS(.v26),
    ],
    products: [
        .library(
            name: "MochyCore",
            targets: ["MochyCore"]
        ),
    ],
    targets: [
        .target(
            name: "MochyCore",
            path: "Sources/MochyCore",
            swiftSettings: [
                .swiftLanguageMode(.v6),
            ]
        ),
        .testTarget(
            name: "MochyCoreTests",
            dependencies: ["MochyCore"],
            path: "Tests/MochyCoreTests",
            swiftSettings: [
                .swiftLanguageMode(.v6),
            ]
        ),
    ]
)

// swift-tools-version: 5.9
import Foundation
import PackageDescription

private let streamerInfoPlistPath = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent()
    .appendingPathComponent("Support/StreamerInfo.plist")
    .path

let package = Package(
    name: "LdqRemoteStreamerMacOS",
    platforms: [
        .macOS(.v13),
    ],
    products: [
        .library(
            name: "LdqStreamerCore",
            targets: ["LdqStreamerCore"]
        ),
        .executable(
            name: "ldq-remote-streamer",
            targets: ["ldq-remote-streamer"]
        ),
    ],
    targets: [
        .target(
            name: "LdqStreamerCore"
        ),
        .target(
            name: "CLdqMacVDD",
            publicHeadersPath: "include",
            cSettings: [
                .unsafeFlags(["-fobjc-arc"]),
            ],
            linkerSettings: [
                .linkedFramework("Foundation"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("AppKit"),
            ]
        ),
        .executableTarget(
            name: "ldq-remote-streamer",
            dependencies: ["LdqStreamerCore", "CLdqMacVDD"],
            linkerSettings: [
                .linkedFramework("ScreenCaptureKit"),
                .linkedFramework("VideoToolbox"),
                .linkedFramework("CoreMedia"),
                .linkedFramework("CoreVideo"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("ApplicationServices"),
                .linkedFramework("AudioToolbox"),
                .linkedFramework("CoreAudio"),
                .linkedFramework("AppKit"),
                .linkedFramework("IOKit"),
                .linkedFramework("Carbon"),
                .unsafeFlags([
                    "-Xlinker", "-sectcreate",
                    "-Xlinker", "__TEXT",
                    "-Xlinker", "__info_plist",
                    "-Xlinker", streamerInfoPlistPath,
                ]),
            ]
        ),
        .testTarget(
            name: "LdqStreamerCoreTests",
            dependencies: ["LdqStreamerCore"]
        ),
    ]
)

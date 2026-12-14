// swift-tools-version: 5.9
import Foundation
import PackageDescription

private let streamerInfoPlistPath = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent()
    .appendingPathComponent("Support/StreamerInfo.plist")
    .path

private let viewerInfoPlistPath = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent()
    .appendingPathComponent("Support/ViewerInfo.plist")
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
        .executable(
            name: "ldq-remote-viewer",
            targets: ["ldq-remote-viewer"]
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
                .linkedFramework("ApplicationServices"),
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
        .executableTarget(
            name: "ldq-remote-viewer",
            dependencies: ["LdqStreamerCore"],
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("Metal"),
                .linkedFramework("MetalKit"),
                .linkedFramework("QuartzCore"),
                .linkedFramework("VideoToolbox"),
                .linkedFramework("CoreMedia"),
                .linkedFramework("CoreVideo"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("ApplicationServices"),
                .linkedFramework("AudioToolbox"),
                .linkedFramework("CoreAudio"),
                .linkedFramework("Carbon"),
                .linkedFramework("UniformTypeIdentifiers"),
                .linkedFramework("Network"),
                .unsafeFlags([
                    "-Xlinker", "-sectcreate",
                    "-Xlinker", "__TEXT",
                    "-Xlinker", "__info_plist",
                    "-Xlinker", viewerInfoPlistPath,
                ]),
            ]
        ),
        .testTarget(
            name: "LdqStreamerCoreTests",
            dependencies: ["LdqStreamerCore"]
        ),
    ]
)

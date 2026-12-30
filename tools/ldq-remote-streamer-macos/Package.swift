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

private let termViewerInfoPlistPath = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent()
    .appendingPathComponent("Support/TermViewerInfo.plist")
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
        .executable(
            name: "ldq-term-viewer",
            targets: ["ldq-term-viewer"]
        ),
    ],
    dependencies: [
        .package(path: "../third_party/opus"),
    ],
    targets: [
        .target(
            name: "LdqStreamerCore",
            dependencies: [
                .product(name: "CLdqOpus", package: "opus"),
            ]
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
                .linkedFramework("AVFoundation"),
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
        .target(
            name: "CLdqTermCore",
            exclude: [
                "vterm/LICENSE",
            ],
            publicHeadersPath: "include",
            cSettings: [
                .headerSearchPath("vterm/include"),
                .headerSearchPath("vterm/src"),
                .define("_CRT_SECURE_NO_WARNINGS"),
            ],
            cxxSettings: [
                .headerSearchPath("vterm/include"),
                .headerSearchPath("vterm/src"),
                .headerSearchPath("core"),
            ],
            linkerSettings: [
                .linkedLibrary("c++"),
            ]
        ),
        .executableTarget(
            name: "ldq-term-viewer",
            dependencies: ["CLdqTermCore", "LdqStreamerCore"],
            resources: [
                .copy("Resources/fonts"),
            ],
            linkerSettings: [
                .linkedFramework("AppKit"),
                .linkedFramework("CoreText"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("QuartzCore"),
                .linkedFramework("UserNotifications"),
                .linkedLibrary("c++"),
                .unsafeFlags([
                    "-Xlinker", "-sectcreate",
                    "-Xlinker", "__TEXT",
                    "-Xlinker", "__info_plist",
                    "-Xlinker", termViewerInfoPlistPath,
                ]),
            ]
        ),
        .testTarget(
            name: "LdqStreamerCoreTests",
            dependencies: ["LdqStreamerCore"]
        ),
    ],
    cLanguageStandard: .c11,
    cxxLanguageStandard: .cxx17
)

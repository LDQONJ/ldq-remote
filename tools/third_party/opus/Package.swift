// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "CLdqOpus",
    platforms: [
        .macOS(.v13),
    ],
    products: [
        .library(
            name: "CLdqOpus",
            targets: ["CLdqOpus"]
        ),
    ],
    targets: [
        .target(
            name: "CLdqOpus",
            path: ".",
            exclude: [
                "COPYING",
                "opus_sources.cmake",
                "build_win_amd64.bat",
                "build_win_arm64.bat",
                "config.h",
            ],
            sources: [
                "src",
                "celt",
                "silk",
            ],
            publicHeadersPath: "include",
            cSettings: [
                .define("HAVE_CONFIG_H", to: "1"),
                .define("OPUS_BUILD", to: "1"),
                .headerSearchPath("."),
                .headerSearchPath("include"),
                .headerSearchPath("src"),
                .headerSearchPath("celt"),
                .headerSearchPath("silk"),
                .headerSearchPath("silk/float"),
            ]
        ),
    ],
    cLanguageStandard: .c11
)

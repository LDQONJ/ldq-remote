import CoreGraphics
import Foundation
import XCTest
@testable import LdqStreamerCore

final class PrivacyScreensaverConfigTests: XCTestCase {
    func testComputeFitRectModes() {
        let wideDst = CGSize(width: 3440, height: 1440)
        let src = CGSize(width: 1920, height: 1080)

        let contain = PrivacyScreensaverConfig.computeFitRect(destination: wideDst, source: src, fitMode: .contain)
        XCTAssertEqual(contain.height, 1440, accuracy: 0.5)
        XCTAssertEqual(contain.width, 2560, accuracy: 0.5)
        XCTAssertEqual(contain.origin.x, 440, accuracy: 0.5)

        let cover = PrivacyScreensaverConfig.computeFitRect(destination: wideDst, source: src, fitMode: .cover)
        XCTAssertEqual(cover.width, 3440, accuracy: 0.5)
        XCTAssertEqual(cover.height, 1935, accuracy: 0.5)
        XCTAssertLessThan(cover.origin.y, 0)

        let coverTop = PrivacyScreensaverConfig.computeFitRect(destination: wideDst, source: src, fitMode: .cover, coverOffsetX: 0.5, coverOffsetY: -3.0)
        XCTAssertEqual(coverTop.origin.y, 0, accuracy: 0.01)
        let coverBottom = PrivacyScreensaverConfig.computeFitRect(destination: wideDst, source: src, fitMode: .cover, coverOffsetX: 0.5, coverOffsetY: 4.0)
        XCTAssertEqual(coverBottom.origin.y, 1440 - 1935, accuracy: 0.5)

        let center = PrivacyScreensaverConfig.computeFitRect(
            destination: CGSize(width: 3840, height: 2160),
            source: src,
            fitMode: .center
        )
        XCTAssertEqual(center, CGRect(x: 960, y: 540, width: 1920, height: 1080))

        let stretch = PrivacyScreensaverConfig.computeFitRect(
            destination: CGSize(width: 1080, height: 1920),
            source: src,
            fitMode: .stretch
        )
        XCTAssertEqual(stretch, CGRect(x: 0, y: 0, width: 1080, height: 1920))
    }

    func testParseFallsBackOnMissingOrUnsafeImage() throws {
        let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("ldq-priv-\(UUID().uuidString)")
        let imgDir = tmp.appendingPathComponent("privacy_images", isDirectory: true)
        try FileManager.default.createDirectory(at: imgDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: tmp) }

        let goodFile = imgDir.appendingPathComponent("img-1.png")
        try Data([0x89, 0x50, 0x4E, 0x47]).write(to: goodFile)

        let okJSON = """
        {"version":1,"mode":"screensaver","fitMode":"cover","selectedId":"img-1","customImages":[{"id":"img-1","fileName":"img-1.png"}]}
        """.data(using: .utf8)!
        let okCfg = PrivacyScreensaverConfig.parse(jsonData: okJSON, imagesDir: imgDir)
        XCTAssertTrue(okCfg.screensaverEnabled)
        XCTAssertEqual(okCfg.fitMode, .cover)
        XCTAssertEqual(okCfg.selectedID, "img-1")
        XCTAssertEqual(okCfg.customImagePath, goodFile.path)

        let offJSON = """
        {"version":1,"mode":"off","fitMode":"cover","selectedId":"img-1","customImages":[{"id":"img-1","fileName":"img-1.png"}]}
        """.data(using: .utf8)!
        let offCfg = PrivacyScreensaverConfig.parse(jsonData: offJSON, imagesDir: imgDir)
        XCTAssertFalse(offCfg.screensaverEnabled)
        XCTAssertNil(offCfg.customImagePath)

        let badJSON = """
        {"version":1,"mode":"screensaver","fitMode":"center","selectedId":"img-x","customImages":[{"id":"img-x","fileName":"../secret.png"}]}
        """.data(using: .utf8)!
        let badCfg = PrivacyScreensaverConfig.parse(jsonData: badJSON, imagesDir: imgDir)
        XCTAssertTrue(badCfg.screensaverEnabled)
        XCTAssertEqual(badCfg.fitMode, .center)
        XCTAssertEqual(badCfg.selectedID, PrivacyScreensaverConfig.builtinLogoID)
        XCTAssertNil(badCfg.customImagePath)
        XCTAssertFalse(PrivacyScreensaverConfig.defaultBuiltin.screensaverEnabled)

        let perDispJSON = """
        {
          "version": 1,
          "mode": "screensaver",
          "fitMode": "contain",
          "selectedId": "img-1",
          "customImages": [{"id":"img-1","fileName":"img-1.png"}],
          "displayConfigs": {
            "1": {"selectedId":"img-1","fitMode":"cover","coverOffsetX":1.4,"coverOffsetY":0.25},
            "2": {"selectedId":"builtin-logo","fitMode":"stretch"}
          }
        }
        """.data(using: .utf8)!
        let perDispCfg = PrivacyScreensaverConfig.parse(jsonData: perDispJSON, imagesDir: imgDir)
        let d1 = perDispCfg.config(forDisplayID: "1")
        let d2 = perDispCfg.config(forDisplayID: "2")
        let d3 = perDispCfg.config(forDisplayID: "3")
        XCTAssertEqual(d1.fitMode, .cover)
        XCTAssertEqual(d1.selectedID, "img-1")
        XCTAssertEqual(d1.customImagePath, goodFile.path)
        XCTAssertEqual(d1.coverOffsetX, 1.0, accuracy: 0.001)
        XCTAssertEqual(d1.coverOffsetY, 0.25, accuracy: 0.001)
        XCTAssertEqual(d2.fitMode, .stretch)
        XCTAssertEqual(d2.selectedID, PrivacyScreensaverConfig.builtinLogoID)
        XCTAssertNil(d2.customImagePath)
        XCTAssertEqual(d2.coverOffsetX, 0.5, accuracy: 0.001)
        XCTAssertEqual(d3.fitMode, .contain)
        XCTAssertEqual(d3.selectedID, "img-1")
        XCTAssertEqual(d3.customImagePath, goodFile.path)
    }
}

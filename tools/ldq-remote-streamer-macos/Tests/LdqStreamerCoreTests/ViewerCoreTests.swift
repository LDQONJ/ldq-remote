import CoreGraphics
import XCTest
@testable import LdqStreamerCore

final class ViewerCoreTests: XCTestCase {
    func testMacKeymapReverseAndSwapCmdCtrl() {
        // Letters & return/enter/delete disambiguation
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x00),
            WinScancode(code: 0x1E, extended: false)
        )
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x24),
            WinScancode(code: 0x1C, extended: false)
        )
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x4C),
            WinScancode(code: 0x1C, extended: true)
        )
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x33),
            WinScancode(code: 0x0E, extended: false)
        )
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x75),
            WinScancode(code: 0x53, extended: true)
        )

        // Default vs Swap Cmd <-> Ctrl
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x37, swapCmdCtrl: false),
            WinScancode(code: 0x5B, extended: true)
        )
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x37, swapCmdCtrl: true),
            WinScancode(code: 0x1D, extended: false)
        )
        XCTAssertEqual(
            ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x3B, swapCmdCtrl: true),
            WinScancode(code: 0x5B, extended: true)
        )

        // Left/Right modifier flagsChanged state decoding with device bits
        let lShiftOnly = ViewerKeymap.shiftMask | ViewerKeymap.devLeftShiftMask
        XCTAssertEqual(ViewerKeymap.modifierKeyIsDown(keyCode: 0x38, modifierFlagsRawValue: lShiftOnly), true)
        XCTAssertEqual(ViewerKeymap.modifierKeyIsDown(keyCode: 0x3C, modifierFlagsRawValue: lShiftOnly), false)

        // Fallback when synthetic event only sets aggregate shift mask
        XCTAssertEqual(ViewerKeymap.modifierKeyIsDown(keyCode: 0x38, modifierFlagsRawValue: ViewerKeymap.shiftMask), true)
        XCTAssertEqual(ViewerKeymap.modifierKeyIsDown(keyCode: 0x38, modifierFlagsRawValue: 0), false)

        // Numpad digits 0..9 and decimal classify to hardware scancodes and require NumLock=ON on Windows hosts
        let keypadMappings: [(UInt16, String, UInt16)] = [
            (0x52, "0", 0x52), (0x53, "1", 0x4F), (0x54, "2", 0x50), (0x55, "3", 0x51),
            (0x56, "4", 0x4B), (0x57, "5", 0x4C), (0x58, "6", 0x4D), (0x59, "7", 0x47),
            (0x5B, "8", 0x48), (0x5C, "9", 0x49), (0x41, ".", 0x53),
        ]
        for (macCode, ch, winCode) in keypadMappings {
            let routing = ViewerKeymap.classifyKeyDown(
                keyCode: macCode,
                characters: ch,
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            )
            XCTAssertEqual(routing, .hardwareScancode(WinScancode(code: winCode, extended: false)))
            XCTAssertTrue(ViewerKeymap.isNumpadDigitOrDecimalScancode(WinScancode(code: winCode, extended: false)))
            XCTAssertFalse(ViewerKeymap.isNumpadDigitOrDecimalScancode(WinScancode(code: winCode, extended: true)))
        }
        for nonToggleCode: UInt16 in [0x45, 0x37, 0x4A, 0x4E, 0x59, 0x1C, 0x35] {
            XCTAssertFalse(ViewerKeymap.isNumpadDigitOrDecimalScancode(WinScancode(code: nonToggleCode, extended: false)))
            XCTAssertFalse(ViewerKeymap.isNumpadDigitOrDecimalScancode(WinScancode(code: nonToggleCode, extended: true)))
        }
    }

    func testViewerBinaryCodecsRoundTrip() {
        let cfgPayload = ViewerWireCodec.encodeVideoConfig(
            width: 2561,
            height: 1441,
            fps: 120,
            bitrateMbps: 30,
            preferHevc: true,
            useVirtualDisplay: true,
            privacyScreen: true,
            enableCursorCache: true,
            redirectAudio: true,
            lockOnDisconnect: true,
            streamScalePercent: 150,
            blockHostInput: true
        )
        var sess = StreamSessionConfig()
        _ = sess.applyVideoConfigPayload(cfgPayload)
        XCTAssertEqual(sess.requestedWidth, 2560)
        XCTAssertEqual(sess.requestedHeight, 1440)
        XCTAssertEqual(sess.fps, 120)
        XCTAssertEqual(sess.bitrateBps, 30_000_000)
        XCTAssertTrue(sess.preferHEVC)
        XCTAssertTrue(sess.useVirtualDisplay)
        XCTAssertTrue(sess.privacyScreen)
        XCTAssertTrue(sess.enableCursorCache)
        XCTAssertTrue(sess.redirectAudio)
        XCTAssertTrue(sess.lockOnDisconnect)
        XCTAssertEqual(sess.streamScalePercent, 150)
        XCTAssertTrue(sess.blockHostInput)

        // VideoInfo & VideoFrame
        let rawInfo = StreamProtocol.encodeVideoInfo(
            captureW: 3840,
            captureH: 2160,
            streamW: 1920,
            streamH: 1080,
            fps: 60,
            isHEVC: true
        )
        let parsedInfo = ViewerWireCodec.parseVideoInfo(rawInfo)
        XCTAssertEqual(parsedInfo?.captureWidth, 3840)
        XCTAssertEqual(parsedInfo?.streamWidth, 1920)
        XCTAssertEqual(parsedInfo?.fps, 60)
        XCTAssertEqual(parsedInfo?.isHevc, true)

        let rawFrame = StreamProtocol.encodeVideoFrame(
            isIDR: true,
            isHEVC: true,
            ptsUs: 9_876_543,
            seq: 1024,
            annexBData: Data([0x00, 0x00, 0x00, 0x01, 0x26, 0x01])
        )
        let parsedFrame = ViewerWireCodec.parseVideoFrame(rawFrame)
        XCTAssertEqual(parsedFrame?.isIdr, true)
        XCTAssertEqual(parsedFrame?.isHevc, true)
        XCTAssertEqual(parsedFrame?.ptsUs, 9_876_543)
        XCTAssertEqual(parsedFrame?.seq, 1024)
        XCTAssertEqual(parsedFrame?.annexBData, Data([0x00, 0x00, 0x00, 0x01, 0x26, 0x01]))

        // CursorState with shape & hash cache store
        var cur = Data()
        cur.append(CursorFlags.visible | CursorFlags.hasShape | CursorFlags.cacheStore)
        writeUInt16BE(1234, into: &cur)
        writeUInt16BE(5678, into: &cur)
        writeUInt16BE(2, into: &cur)
        writeUInt16BE(2, into: &cur)
        writeUInt16BE(1, into: &cur)
        writeUInt16BE(1, into: &cur)
        writeUInt32BE(0xDEAD_BEEF, into: &cur)
        cur.append(42)
        cur.append(Data(repeating: 0x80, count: 16))
        let parsedCursor = ViewerWireCodec.parseCursorState(cur)
        XCTAssertEqual(parsedCursor?.visible, true)
        XCTAssertEqual(parsedCursor?.hasPosition, true)
        XCTAssertEqual(parsedCursor?.x, 1234)
        XCTAssertEqual(parsedCursor?.y, 5678)
        XCTAssertEqual(parsedCursor?.shapeHash, 0xDEAD_BEEF)
        XCTAssertEqual(parsedCursor?.shapeSeq, 42)
        XCTAssertEqual(parsedCursor?.rgba.count, 16)

        // AudioInfo & AudioFrame
        let rawAudioInfo = StreamProtocol.encodeAudioInfo(
            codec: AudioCodec.aac,
            sampleRate: 48_000,
            channels: 2,
            bitsPerSample: 16,
            codecConfig: Data([0x11, 0x90])
        )
        let audioInfo = ViewerWireCodec.parseAudioInfo(rawAudioInfo)
        XCTAssertEqual(audioInfo?.codec, AudioCodec.aac)
        XCTAssertEqual(audioInfo?.sampleRate, 48_000)
        XCTAssertEqual(audioInfo?.channels, 2)
        XCTAssertEqual(audioInfo?.codecConfig, Data([0x11, 0x90]))

        let rawAudioFrame = StreamProtocol.encodeAudioFrame(
            ptsUs: 55_000,
            seq: 8,
            discontinuity: true,
            data: Data([0x01, 0x02, 0x03])
        )
        let audioFrame = ViewerWireCodec.parseAudioFrame(rawAudioFrame)
        XCTAssertEqual(audioFrame?.ptsUs, 55_000)
        XCTAssertEqual(audioFrame?.seq, 8)
        XCTAssertEqual(audioFrame?.discontinuity, true)
        XCTAssertEqual(audioFrame?.data, Data([0x01, 0x02, 0x03]))

        // Scroll & Button & KeyEvent encoding
        let btn = ViewerWireCodec.encodeMouseButton(button: 2, isDown: true, x: 100, y: 200)
        XCTAssertEqual(btn, Data([2, 1, 0, 100, 0, 200]))
        let scroll = ViewerWireCodec.encodeMouseScroll(dx: -120, dy: 120)
        XCTAssertEqual(readSigned16BE(scroll, offset: 0), -120)
        XCTAssertEqual(readSigned16BE(scroll, offset: 2), 120)

        XCTAssertEqual(ViewerWireCodec.encodeKeyEvent(scancode: 0x50, isDown: true, extended: false), Data([0x00, 0x50, 0x01]))
        XCTAssertEqual(ViewerWireCodec.encodeKeyEvent(scancode: 0x50, isDown: true, extended: true), Data([0x00, 0x50, 0x03]))
        XCTAssertEqual(
            ViewerWireCodec.encodeKeyEvent(scancode: 0x50, isDown: true, extended: false, hasNumLock: true, numLockOn: true),
            Data([0x00, 0x50, 0x0D])
        )
        XCTAssertEqual(
            ViewerWireCodec.encodeKeyEvent(scancode: 0x50, isDown: true, extended: false, hasNumLock: true, numLockOn: false),
            Data([0x00, 0x50, 0x05])
        )
    }

    func testControlBridgeJSONInitAndInboundMessages() throws {
        let initJson = """
        {
          "ctrlAddr": "127.0.0.1:54321",
          "ctrlToken": "tok123",
          "profileId": "p1",
          "profileName": "M4-Studio",
          "hostOs": "darwin",
          "host": "100.64.0.2",
          "port": 34890,
          "width": 2560,
          "height": 1440,
          "scalePercent": 200,
          "streamFps": 90,
          "targetBitrateMbps": 30,
          "preferHevc": true,
          "useVirtualDisplay": true,
          "privacyScreen": true,
          "redirectAudio": true,
          "redirectClipboard": true,
          "dynamicResolution": true,
          "interceptSystemKeys": true,
          "lockOnDisconnect": true,
          "blockHostInput": false,
          "themeMode": "light",
          "lightTheme": true,
          "uiFont": "PingFang SC",
          "portForwards": [
            {"id":"r1","name":"Web","direction":"forward","enabled":true,"localPort":8080,"remotePort":80}
          ]
        }
        """
        let opts = try ViewerCliParser.parse(
            arguments: ["ldq-remote-viewer", "--stdin-init"],
            stdinData: Data(initJson.utf8)
        )
        XCTAssertEqual(opts.config.ctrlAddr, "127.0.0.1:54321")
        XCTAssertEqual(opts.config.profileName, "M4-Studio")
        XCTAssertTrue(opts.config.isHostDarwin)
        XCTAssertEqual(opts.config.scalePercent, 200)
        XCTAssertEqual(opts.config.streamFps, 90)
        XCTAssertEqual(opts.config.uiFont, "PingFang SC")
        XCTAssertEqual(opts.config.portForwards?.count, 1)

        let statsLine = """
        {"cmd":"stats","connected":true,"modeLabel":"UDP P2P","activeRoute":"p2p","activeAddr":"1.2.3.4:5","rttMs":12.5,"minRttMs":10,"jitterMs":1.2,"lossPct":0.1,"rxBytesPerSec":1250000,"txBytesPerSec":64000,"totalRxBytes":10485760,"totalTxBytes":2048,"startedAtMs":1000,"uiFont":"MiSans","routes":[{"kind":"p2p","label":"UDP直连","addr":"1.2.3.4:5","reachable":true,"rttMs":12.5,"lossPct":0,"current":true}],"portForwards":[],"portForwardStatuses":[]}
        """
        let msg = ViewerControlCodec.parseInboundJSONLine(statsLine)
        guard case let .stats(telemetry, _, _) = msg else {
            return XCTFail("Expected stats message")
        }
        XCTAssertTrue(telemetry.connected)
        XCTAssertEqual(telemetry.modeLabel, "UDP P2P")
        XCTAssertEqual(telemetry.uiFont, "MiSans")
        XCTAssertEqual(telemetry.routes.count, 1)
        XCTAssertEqual(
            ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"set_font","uiFont":"  \"HarmonyOS Sans SC\";{} "}"#),
            .setFont(uiFont: "HarmonyOS Sans SC")
        )

        let endedMsg = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"session_ended","reason":"taken_over","by":"MBP"}"#)
        XCTAssertEqual(endedMsg, .sessionEnded(reason: "taken_over", by: "MBP", message: ""))
        XCTAssertEqual(ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"focus"}"#), .focus)
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "taken_over", by: "MBP"),
            "当前远控已被 MBP 接管"
        )
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "consent_rejected", by: "PhoneA"),
            "PhoneA 拒绝了屏幕共享授权"
        )
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "consent_timeout", by: "PhoneA"),
            "等待 PhoneA 确认屏幕共享超时"
        )
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "host_locked", by: "PhoneA"),
            "PhoneA 已锁屏，无法启用屏幕共享"
        )
        let deniedEnded = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"session_ended","reason":"control_denied","by":"Mac-B"}"#)
        XCTAssertEqual(deniedEnded, .sessionEnded(reason: "control_denied", by: "Mac-B", message: ""))
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "control_denied", by: "Mac-B"),
            "Mac-B 未允许你控制此设备"
        )
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "control_denied", by: ""),
            "对方未允许你控制此设备"
        )
        let deniedPres = hudBuildWaitModalPresentation(
            state: .sessionEnded(reason: "control_denied", by: "Mac-B", message: ""),
            profileName: "Mac-B",
            waitSeconds: 0
        )
        XCTAssertEqual(deniedPres.badgeText, "未允许控制")
        XCTAssertEqual(deniedPres.titleText, "对方未允许控制")
        XCTAssertEqual(deniedPres.capsuleText, "对方未允许控制")
        XCTAssertEqual(deniedPres.secondaryButtonTitle, "退出会话")
        XCTAssertEqual(deniedPres.primaryButtonTitle, "")
        let unpairedPres = hudBuildWaitModalPresentation(
            state: .sessionEnded(reason: "peer_unpaired", by: "Mac-B", message: ""),
            profileName: "Mac-B",
            waitSeconds: 0
        )
        XCTAssertEqual(unpairedPres.secondaryButtonTitle, "退出会话")
        XCTAssertEqual(unpairedPres.primaryButtonTitle, "")
        let awaitConsent = ViewerWireCodec.parseHostAwaitingConsent(Data(#"{"host":"PhoneA","timeoutSec":45}"#.utf8))
        XCTAssertEqual(awaitConsent.hostName, "PhoneA")
        XCTAssertEqual(awaitConsent.timeoutSec, 45)
    }

    func testMouseCoalescingCursorCacheAndDockingMath() {
        var coalescer = MouseMoveCoalescer()
        XCTAssertEqual(coalescer.submit(x: 10, y: 20, nowMs: 100, rttMs: 10)?.x, 10)
        XCTAssertNil(coalescer.submit(x: 30, y: 40, nowMs: 101, rttMs: 10))
        XCTAssertNil(coalescer.submit(x: 50, y: 60, nowMs: 102, rttMs: 10))
        let flushed = coalescer.flushIfDue(nowMs: 104, rttMs: 10)
        XCTAssertEqual(flushed?.x, 50)
        XCTAssertEqual(flushed?.y, 60)

        // Aspect fit coordinate mapping on letterboxed container (1920x1200 displaying 1920x1080 -> fit y=60..1140)
        let mapped = mapClientToStreamCoords(
            clientX: 960,
            clientY: 600,
            clientWidth: 1920,
            clientHeight: 1200,
            streamWidth: 1920,
            streamHeight: 1080
        )
        XCTAssertLessThanOrEqual(abs(Int(mapped.x) - 960), 1)
        XCTAssertLessThanOrEqual(abs(Int(mapped.y) - 540), 1)

        let topLeft = mapClientToStreamCoords(
            clientX: 0,
            clientY: 60,
            clientWidth: 1920,
            clientHeight: 1200,
            streamWidth: 1920,
            streamHeight: 1080
        )
        XCTAssertEqual(topLeft.x, 0)
        XCTAssertEqual(topLeft.y, 0)

        let bottomRight = mapClientToStreamCoords(
            clientX: 1919,
            clientY: 1139,
            clientWidth: 1920,
            clientHeight: 1200,
            streamWidth: 1920,
            streamHeight: 1080
        )
        XCTAssertEqual(bottomRight.x, 1919)
        XCTAssertEqual(bottomRight.y, 1079)

        let caretPt = mapStreamToClientPoint(
            streamX: 1919,
            streamY: 1079,
            containerWidth: 1920,
            containerHeight: 1200,
            streamWidth: 1920,
            streamHeight: 1080
        )
        XCTAssertLessThanOrEqual(abs(caretPt.x - 1919), 1.0)
        XCTAssertLessThanOrEqual(abs(caretPt.y - 1139), 1.0)

        // LRU cache capacity & eviction
        var cache = CursorSpriteLRUCache(capacity: 4)
        for i in UInt32(1)...UInt32(5) {
            cache.store(CachedCursorSprite(
                shapeHash: i,
                shapeSeq: UInt8(i),
                width: 16,
                height: 16,
                hotX: 0,
                hotY: 0,
                rgba: Data(repeating: UInt8(i), count: 16 * 16 * 4)
            ))
        }
        XCTAssertEqual(cache.count, 4)
        XCTAssertNil(cache.lookup(hash: 1, seq: 1))
        XCTAssertNotNil(cache.lookup(hash: 5, seq: 5))
        // Repeated SHAPE_REF hits arrive with incremented shapeSeq values; lookup must match by shapeHash alone.
        let hitWithNewerSeq = cache.lookup(hash: 2, seq: 99)
        XCTAssertEqual(hitWithNewerSeq?.shapeHash, 2)
        cache.store(CachedCursorSprite(
            shapeHash: 2,
            shapeSeq: 120,
            width: 24,
            height: 24,
            hotX: 1,
            hotY: 1,
            rgba: Data(repeating: 0xAA, count: 24 * 24 * 4)
        ))
        XCTAssertEqual(cache.count, 4)
        XCTAssertEqual(cache.lookup(hash: 2, seq: 121)?.width, 24)
        XCTAssertGreaterThan(cursorSeqDiffU8(1, 254), 0)
        XCTAssertLessThan(cursorSeqDiffU8(254, 1), 0)

        // Normalized macOS cursor sizing: standard 48x48@150% stays 32pt, padded 64x64@150% with 18x27 arrow
        // preserves visible arrow proportions, and oversized 105x103@150% / 72x72@150% sprites never blow up to 64pt.
        let std150 = computeNormalizedCursorLayout(
            srcWidth: 48,
            srcHeight: 48,
            hotX: 1,
            hotY: 0,
            localBackingScale: 2.0,
            remoteScalePercent: 150,
            visibleWidth: 18,
            visibleHeight: 27,
            localCursorScale: 1.0
        )
        XCTAssertEqual(std150.width, 32)
        XCTAssertEqual(std150.height, 32)

        var paddedRgba = Data(count: 64 * 64 * 4)
        for y in 0..<27 {
            for x in 0..<18 {
                let off = (y * 64 + x) * 4
                paddedRgba[off + 0] = 255
                paddedRgba[off + 1] = 255
                paddedRgba[off + 2] = 255
                paddedRgba[off + 3] = 255
            }
        }
        let padVis = measureCursorVisibleBounds(rgba: paddedRgba, width: 64, height: 64)
        XCTAssertEqual(padVis, CursorVisibleBounds(width: 18, height: 27))
        let padded150 = computeNormalizedCursorLayout(
            srcWidth: 64,
            srcHeight: 64,
            hotX: 1,
            hotY: 0,
            localBackingScale: 2.0,
            remoteScalePercent: 150,
            visibleWidth: padVis.width,
            visibleHeight: padVis.height,
            localCursorScale: 1.0
        )
        XCTAssertEqual(padded150.width, 43)
        XCTAssertEqual(padded150.height, 43)

        let hugeHk150 = computeNormalizedCursorLayout(
            srcWidth: 105,
            srcHeight: 103,
            hotX: 5,
            hotY: 3,
            localBackingScale: 2.0,
            remoteScalePercent: 150,
            visibleWidth: 70,
            visibleHeight: 69,
            localCursorScale: 1.0
        )
        XCTAssertEqual(hugeHk150.width, 39)
        XCTAssertEqual(hugeHk150.height, 38)

        let auto150 = computeNormalizedCursorLayout(
            srcWidth: 48,
            srcHeight: 48,
            hotX: 1,
            hotY: 0,
            localBackingScale: 2.0,
            remoteScalePercent: 0,
            visibleWidth: 18,
            visibleHeight: 27,
            localCursorScale: 1.0
        )
        XCTAssertEqual(auto150.width, 32)
        XCTAssertEqual(auto150.height, 32)

        // Exact reference-height invariance across DPIs, Windows Ease-of-Access, and macOS <-> Windows:
        // 1) Win 150% + CursorBaseSize=48 (72x72 canvas, 42px arrow) -> Mac native (18.5pt): scales 72 -> 32pt so arrow stays 18.5pt.
        let winEoaToMac = computeNormalizedCursorLayout(
            srcWidth: 72,
            srcHeight: 72,
            hotX: 1,
            hotY: 0,
            localBackingScale: 2.0,
            remoteScalePercent: 150,
            visibleWidth: 29,
            visibleHeight: 42,
            localCursorScale: 1.0,
            remoteCursorRefHeightPx: 42,
            localCursorRefHeightPt: 18.5
        )
        XCTAssertEqual(winEoaToMac.width, 32)
        XCTAssertEqual(winEoaToMac.height, 32)

        // 2) Mac Retina 2x (56x80, 37px arrow) -> Mac 18.5pt: exact 28x40pt native arrow.
        let macToMac = computeNormalizedCursorLayout(
            srcWidth: 56,
            srcHeight: 80,
            hotX: 10,
            hotY: 6,
            localBackingScale: 2.0,
            remoteScalePercent: 200,
            visibleWidth: 22,
            visibleHeight: 37,
            localCursorScale: 1.0,
            remoteCursorRefHeightPx: 37,
            localCursorRefHeightPt: 18.5
        )
        XCTAssertEqual(macToMac.width, 28)
        XCTAssertEqual(macToMac.height, 40)
        XCTAssertEqual(macToMac.hotX, 5)
        XCTAssertEqual(macToMac.hotY, 3)

        // 3) Oversized custom app brush (120x120 on 150% Win with 29px arrow) -> Mac 18.5pt: stays 77pt (proportional, not squashed).
        let brushToMac = computeNormalizedCursorLayout(
            srcWidth: 120,
            srcHeight: 120,
            hotX: 60,
            hotY: 60,
            localBackingScale: 2.0,
            remoteScalePercent: 150,
            visibleWidth: 110,
            visibleHeight: 110,
            localCursorScale: 1.0,
            remoteCursorRefHeightPx: 29,
            localCursorRefHeightPt: 18.5
        )
        XCTAssertEqual(brushToMac.width, 77)
        XCTAssertEqual(brushToMac.height, 77)

        // 4) 14-byte VideoInfo & 4-byte CursorMetrics codecs round-trip cleanly.
        let viPayload = StreamProtocol.encodeVideoInfo(
            captureW: 2560,
            captureH: 1440,
            streamW: 1920,
            streamH: 1080,
            fps: 60,
            isHEVC: true,
            cursorRefHeightPx: 42,
            hostScalePercent: 150
        )
        XCTAssertEqual(viPayload.count, 14)
        let viParsed = ViewerWireCodec.parseVideoInfo(viPayload)
        XCTAssertEqual(viParsed?.cursorRefHeightPx, 42)
        XCTAssertEqual(viParsed?.hostScalePercent, 150)

        let cmPayload = StreamProtocol.encodeCursorMetrics(refHeightPx: 29, hostScalePercent: 125)
        let cmParsed = ViewerWireCodec.parseCursorMetrics(cmPayload)
        XCTAssertEqual(cmParsed?.cursorRefHeightPx, 29)
        XCTAssertEqual(cmParsed?.hostScalePercent, 125)

        // Floating window near-edge magnetic inner snap (does NOT swallow off-screen accidentally)
        let innerSnap = decideFloatingReleaseTarget(
            currentX: 5,
            currentY: 500,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080
        )
        XCTAssertEqual(innerSnap.dockEdge, .none)
        XCTAssertEqual(innerSnap.targetX, 12)

        // Deliberate >= 20% overhang docks left leaving 26pt peek sliver exposed
        let leftDock = decideFloatingReleaseTarget(
            currentX: -80,
            currentY: 500,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080
        )
        XCTAssertEqual(leftDock.dockEdge, .left)
        XCTAssertEqual(leftDock.targetX, -334)

        // High-velocity flick or bezel push docks cleanly
        let flickLeft = decideFloatingReleaseTarget(
            currentX: 10,
            currentY: 500,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080,
            velocityX: -700
        )
        XCTAssertEqual(flickLeft.dockEdge, .left)
        XCTAssertEqual(flickLeft.targetX, -334)

        let bezelRight = decideFloatingReleaseTarget(
            currentX: 1550,
            currentY: 500,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080,
            bezelPushedEdge: .right
        )
        XCTAssertEqual(bezelRight.dockEdge, .right)
        XCTAssertEqual(bezelRight.targetX, 1894)

        // Docked window vertical slide stays docked until pulled >= popThreshold or flicked inward
        let stayDocked = decideFloatingReleaseTarget(
            currentX: -320,
            currentY: 200,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080,
            wasDocked: .left,
            velocityX: 40
        )
        XCTAssertEqual(stayDocked.dockEdge, .left)
        XCTAssertEqual(stayDocked.targetX, -334)

        let popOutFromPull = decideFloatingReleaseTarget(
            currentX: -260,
            currentY: 200,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080,
            wasDocked: .left
        )
        XCTAssertEqual(popOutFromPull.dockEdge, .none)
        XCTAssertEqual(popOutFromPull.targetX, 12)

        let popOutFromFlick = decideFloatingReleaseTarget(
            currentX: -334,
            currentY: 200,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080,
            wasDocked: .left,
            velocityX: 520
        )
        XCTAssertEqual(popOutFromFlick.dockEdge, .none)
        XCTAssertEqual(popOutFromFlick.targetX, 12)

        // Drag clamping never allows full off-screen escape horizontally or vertically
        let extremeDrag = clampFloatingDragPosition(
            x: -900,
            y: 2500,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 25,
            workW: 1920,
            workH: 1055
        )
        XCTAssertEqual(extremeDrag.x, -334)
        XCTAssertEqual(extremeDrag.y, 25 + 1055 - 202)

        // Multi-monitor seam disables interior docking while preserving outer perimeter dock
        let screens = [
            FloatingScreenFrame(frameX: 0, frameY: 0, frameW: 1920, frameH: 1080, workX: 0, workY: 25, workW: 1920, workH: 1055),
            FloatingScreenFrame(frameX: 1920, frameY: 0, frameW: 1920, frameH: 1080, workX: 1920, workY: 25, workW: 1920, workH: 1055),
        ]
        let leftAllowance = computeFloatingDockAllowance(for: 0, in: screens)
        XCTAssertTrue(leftAllowance.allowLeft)
        XCTAssertFalse(leftAllowance.allowRight)
        let rightAllowance = computeFloatingDockAllowance(for: 1, in: screens)
        XCTAssertFalse(rightAllowance.allowLeft)
        XCTAssertTrue(rightAllowance.allowRight)

        // Docked window with >85% offscreen overhang still resolves to its owning display
        let resolvedLeftDockScreen = resolveFloatingTargetScreen(
            windowX: -334,
            windowY: 300,
            winW: 360,
            winH: 202,
            screens: screens
        )
        XCTAssertEqual(resolvedLeftDockScreen, 0)

        let seamDenied = decideFloatingReleaseTarget(
            currentX: 1700,
            currentY: 300,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 25,
            workW: 1920,
            workH: 1055,
            allowLeftDock: leftAllowance.allowLeft,
            allowRightDock: leftAllowance.allowRight
        )
        XCTAssertEqual(seamDenied.dockEdge, .none)
        XCTAssertEqual(seamDenied.targetX, 1920 - 360 - 12)

        // 8-way border resize preserves 16:9 aspect ratio and stays inside screen work area
        let baseRect = FloatingRect(x: 400, y: 300, width: 320, height: 180)
        let resizedRight = adjustFloatingFrameForAspectResize(
            initial: baseRect,
            edge: .right,
            dx: 160,
            dy: 0,
            streamAspectRatio: 16.0 / 9.0,
            workMinX: 0,
            workMinY: 25,
            workW: 1920,
            workH: 1055
        )
        XCTAssertEqual(resizedRight.x, 400)
        XCTAssertEqual(resizedRight.width, 480)
        XCTAssertEqual(resizedRight.height, 270)

        let resizedTopLeft = adjustFloatingFrameForAspectResize(
            initial: baseRect,
            edge: .topLeft,
            dx: -80,
            dy: 45,
            streamAspectRatio: 16.0 / 9.0,
            workMinX: 0,
            workMinY: 25,
            workW: 1920,
            workH: 1055
        )
        XCTAssertEqual(resizedTopLeft.maxX, baseRect.maxX, accuracy: 2.0)
        XCTAssertEqual(resizedTopLeft.y, baseRect.y, accuracy: 2.0)
        XCTAssertEqual(resizedTopLeft.width / resizedTopLeft.height, 16.0 / 9.0, accuracy: 0.03)

        // Staggered dual-monitor downward fling stays locked to cursor display instead of jumping to taller neighbor
        let staggeredScreens = [
            FloatingScreenFrame(frameX: 0, frameY: 0, frameW: 1706, frameH: 960, workX: 0, workY: 90, workW: 1706, workH: 840),
            FloatingScreenFrame(frameX: 1706, frameY: -120, frameW: 1920, frameH: 1080, workX: 1706, workY: -120, workW: 1920, workH: 1080),
        ]
        let dragIdx = resolveFloatingTargetScreenForDrag(
            mouseX: 1450,
            mouseY: 5,
            windowX: 1400,
            windowY: -220,
            winW: 560,
            winH: 315,
            screens: staggeredScreens
        )
        XCTAssertEqual(dragIdx, 0)

        // Wide display above narrow display only enables bottom transition where narrow display actually lies beneath window
        let stackedScreens = [
            FloatingScreenFrame(frameX: 0, frameY: 900, frameW: 2560, frameH: 1440, workX: 0, workY: 900, workW: 2560, workH: 1415),
            FloatingScreenFrame(frameX: 600, frameY: 0, frameW: 1440, frameH: 900, workX: 600, workY: 70, workW: 1440, workH: 830),
        ]
        let outerBottom = computeFloatingDockAllowance(
            for: 0,
            in: stackedScreens,
            windowX: 50,
            windowY: 910,
            winW: 360,
            winH: 202
        )
        XCTAssertFalse(outerBottom.allowBottom)
        let centeredBottom = computeFloatingDockAllowance(
            for: 0,
            in: stackedScreens,
            windowX: 1000,
            windowY: 910,
            winW: 360,
            winH: 202
        )
        XCTAssertTrue(centeredBottom.allowBottom)

        // Single-screen LDQ virtual display isolates floating PiP from adjacent unstreamed physical screens,
        // while extended wireless display ("LDQ 无线副屏") and regular physical setups keep all screens active.
        XCTAssertEqual(
            resolveActiveFloatingScreenIndices(displayNames: ["LDQ 虚拟显示器", "AOC28E850.HDR"]),
            [0]
        )
        XCTAssertEqual(
            resolveActiveFloatingScreenIndices(displayNames: ["Built-in Retina Display", "LDQ 无线副屏"]),
            [0, 1]
        )
        XCTAssertEqual(
            resolveActiveFloatingScreenIndices(displayNames: ["Built-in Retina Display", "AOC28E850.HDR"]),
            [0, 1]
        )

        let clip = normalizeClipboardLf("hello\r\nworld\r!")
        XCTAssertEqual(clip, "hello\nworld\n!")
        XCTAssertEqual(normalizeClipboardCrLf(clip), "hello\r\nworld\r\n!")
    }

    func testHudFormattingParityWithWindowsAndAndroid() {
        var cfg = ViewerConfig()
        cfg.sessionProtocol = "DIRECT_STREAM"
        cfg.transportMode = "P2P_FIRST"
        cfg.preferHevc = true
        cfg.streamFps = 60
        cfg.targetBitrateMbps = 0
        cfg.applyInitDefaultsIfNeeded()
        XCTAssertEqual(cfg.targetBitrateMbps, 0)
        XCTAssertEqual(hudEffectiveBitrateMbps(0), 15)

        // Ensure encodeVideoConfig uses effective 15 Mbps when targetBitrateMbps is 0 ("自动").
        let autoCfgBytes = ViewerWireCodec.encodeVideoConfig(
            width: 1920,
            height: 1080,
            fps: 60,
            bitrateMbps: 0,
            preferHevc: true,
            useVirtualDisplay: true,
            privacyScreen: false,
            enableCursorCache: true,
            redirectAudio: true,
            lockOnDisconnect: false,
            streamScalePercent: 0
        )
        var sess = StreamSessionConfig()
        _ = sess.applyVideoConfigPayload(autoCfgBytes)
        XCTAssertEqual(sess.bitrateBps, 15_000_000)

        var tm = ViewerTelemetry()
        tm.connected = true
        tm.modeLabel = "P2P 直连"
        tm.activeRoute = "lan-v4"
        tm.activeAddr = "192.168.1.25:34890"
        tm.rttMs = 128.4
        tm.minRttMs = 8.2
        tm.jitterMs = 2.4
        tm.lossPct = 12.3
        tm.rxBytesPerSec = 0
        tm.streamBitrateMbps = 12.0
        tm.decodeFps = 119.8
        tm.streamWidth = 2560
        tm.streamHeight = 1440
        tm.isHevc = true
        tm.routes = [
            ViewerRouteItem(kind: "relay-v4", label: "中继", nodeName: "上海节点", addr: "1.2.3.4:443", reachable: true, rttMs: 42, current: false),
            ViewerRouteItem(kind: "p2p-v4", label: "公网", addr: "8.8.8.8:34890", reachable: true, rttMs: 18, current: false),
            ViewerRouteItem(kind: "lan-v4", label: "局域网", addr: "192.168.1.25:34890", reachable: true, rttMs: 2, current: true),
        ]

        let lines = hudBuildNetworkLines(
            cfg: cfg,
            telemetry: tm,
            actualW: 2560,
            actualH: 1440,
            elapsedSeconds: 3661,
            networkLabel: "Wi-Fi",
            isTempSuspended: true,
            isAdaptingResolution: true
        )
        XCTAssertEqual(lines.map(\.text), [
            "01:01:01",
            "LAN",
            "串流 HEVC",
            "120 fps",
            "12.0 Mbps",
            "128 ms",
            "2.4 ms jit.",
            "12.3% loss",
            "2560x1440",
            "Wi-Fi",
        ])
        XCTAssertTrue(lines[5].isAlert)
        XCTAssertTrue(lines[7].isAlert)

        // Relay mode detection & quick transport switch
        tm.activeRoute = "relay-v4"
        tm.modeLabel = "中继 (自动)"
        tm.routes[0].current = true
        tm.routes[2].current = false
        XCTAssertEqual(hudResolveTransportModeLabel(cfg: cfg, telemetry: tm), "Relay (Auto)")
        var tmVlan = tm
        tmVlan.activeRoute = "overlay-v4"
        tmVlan.modeLabel = "vLAN v4"
        XCTAssertEqual(hudResolveTransportModeLabel(cfg: cfg, telemetry: tmVlan), "vLAN")
        var tmVlanLabelOnly = tm
        tmVlanLabelOnly.activeRoute = ""
        tmVlanLabelOnly.modeLabel = "vLAN v6"
        XCTAssertEqual(hudResolveTransportModeLabel(cfg: cfg, telemetry: tmVlanLabelOnly), "vLAN")
        var tmLan = tm
        tmLan.activeRoute = "lan-v4"
        tmLan.modeLabel = "LAN v4"
        XCTAssertEqual(hudResolveTransportModeLabel(cfg: cfg, telemetry: tmLan), "LAN")
        let quick = hudResolveQuickTransportSwitch(cfg: cfg, telemetry: tm)
        XCTAssertTrue(quick.available)
        XCTAssertEqual(quick.label, "切回 P2P")
        XCTAssertEqual(quick.targetKind, "lan-v4")

        let sorted = hudSortRoutesForDisplay(tm.routes)
        XCTAssertEqual(sorted.map(\.kind), ["lan-v4", "p2p-v4", "relay-v4"])

        // Same-IP P2P duplicates collapse to at most 1 entry each (preferring current > reachable), keeping relays distinct
        let dupRoutes: [ViewerRouteItem] = [
            ViewerRouteItem(kind: "p2p-v4", label: "P2P v4", nodeName: nil, addr: "198.51.100.40:41001", reachable: false, relayDisabled: false, rttMs: 0, lossPct: 100, current: false),
            ViewerRouteItem(kind: "p2p-v4", label: "P2P v4", nodeName: nil, addr: "198.51.100.40:41002", reachable: false, relayDisabled: false, rttMs: 0, lossPct: 100, current: false),
            ViewerRouteItem(kind: "p2p-v4", label: "P2P v4", nodeName: nil, addr: "203.0.113.143:51001", reachable: false, relayDisabled: false, rttMs: 0, lossPct: 100, current: false),
            ViewerRouteItem(kind: "p2p-v4", label: "P2P v4", nodeName: nil, addr: "203.0.113.143:51002", reachable: true, relayDisabled: false, rttMs: 35, lossPct: 0, current: false),
            ViewerRouteItem(kind: "p2p-v4", label: "P2P v4", nodeName: nil, addr: "203.0.113.143:51003", reachable: true, relayDisabled: false, rttMs: 60, lossPct: 0.2, current: true),
            ViewerRouteItem(kind: "relay-v4", label: "Relay v4", nodeName: "节点A", addr: "203.0.113.10:34880", reachable: true, relayDisabled: false, rttMs: 25, lossPct: 0, current: false),
            ViewerRouteItem(kind: "relay-v4", label: "Relay v4", nodeName: "节点B", addr: "203.0.113.10:34881", reachable: true, relayDisabled: false, rttMs: 30, lossPct: 0, current: false),
        ]
        let dedupSorted = hudSortRoutesForDisplay(dupRoutes)
        XCTAssertEqual(dedupSorted.map(\.addr), [
            "198.51.100.40:41001",
            "203.0.113.143:51003",
            "203.0.113.10:34880",
            "203.0.113.10:34881",
        ])

        let monitorFiltered = hudFilterMonitorRoutesForDisplay(dupRoutes + [
            ViewerRouteItem(kind: "relay-v4", label: "Relay v4", nodeName: "LDQ免费P2P节点-1", addr: "203.0.113.99:34880", reachable: false, relayDisabled: true, rttMs: -1, lossPct: 100, current: false),
        ])
        XCTAssertEqual(monitorFiltered.count, 4)
        XCTAssertTrue(monitorFiltered.allSatisfy { $0.relayDisabled != true })
        XCTAssertEqual(hudFormatRouteAddrForDisplay("[2409:8a::1]:34890"), "2409:8a::1")
        XCTAssertEqual(hudFormatRouteNodeDisplay(tm.routes[0]), "上海节点")
        XCTAssertEqual(hudFormatBitrateSpaced(100), "100 B/s")
        XCTAssertEqual(hudFormatBitrateSpaced(125), "1.0 Kbps")

        // Anchored right panel top clamping & spring dock animation curve
        let topMid = hudComputeAnchoredPanelTopOffset(containerHeight: 900, panelHeight: 500, capsuleHeight: 40, yFraction: 0.5)
        XCTAssertEqual(topMid, 200, accuracy: 1.0)
        let topBot = hudComputeAnchoredPanelTopOffset(containerHeight: 900, panelHeight: 500, capsuleHeight: 40, yFraction: 1.0)
        XCTAssertEqual(topBot, 390, accuracy: 1.0)

        let openStart = hudEvaluatePanelDockAnimation(closing: false, rawProgress: 0.0)
        XCTAssertEqual(openStart.scaleX, 0.16, accuracy: 0.001)
        XCTAssertEqual(openStart.scaleY, 0.10, accuracy: 0.001)
        XCTAssertLessThan(openStart.alpha, 0.3)

        let openPeak = hudEvaluatePanelDockAnimation(closing: false, rawProgress: 0.70)
        XCTAssertGreaterThan(openPeak.scaleX, 1.0)
        XCTAssertGreaterThan(openPeak.scaleY, 1.0)
        XCTAssertEqual(openPeak.alpha, 1.0, accuracy: 0.001)

        let openEnd = hudEvaluatePanelDockAnimation(closing: false, rawProgress: 1.0)
        XCTAssertEqual(openEnd, HudPanelDockAnimFrame(scaleX: 1.0, scaleY: 1.0, alpha: 1.0))

        let closeStart = hudEvaluatePanelDockAnimation(closing: true, rawProgress: 0.0)
        XCTAssertEqual(closeStart, HudPanelDockAnimFrame(scaleX: 1.0, scaleY: 1.0, alpha: 1.0))
        let closeMid = hudEvaluatePanelDockAnimation(closing: true, rawProgress: 0.5)
        XCTAssertLessThan(closeMid.scaleX, 0.5)
        XCTAssertLessThan(closeMid.alpha, 0.75)
        let closeEnd = hudEvaluatePanelDockAnimation(closing: true, rawProgress: 1.0)
        XCTAssertEqual(closeEnd, HudPanelDockAnimFrame(scaleX: 0.16, scaleY: 0.10, alpha: 0.0))

        // Android / narrow-window external right-docked control panel sizing & placement
        XCTAssertTrue(hudShouldDockControlPanelOutsideRight(isAndroidHost: true, isFullscreen: false, isFloating: false, containerWidth: 360))
        XCTAssertTrue(hudShouldDockControlPanelOutsideRight(isAndroidHost: true, isFullscreen: false, isFloating: false, containerWidth: 1080))
        XCTAssertFalse(hudShouldDockControlPanelOutsideRight(isAndroidHost: true, isFullscreen: true, isFloating: false, containerWidth: 1920))
        XCTAssertFalse(hudShouldDockControlPanelOutsideRight(isAndroidHost: true, isFullscreen: false, isFloating: true, containerWidth: 360))
        XCTAssertFalse(hudShouldDockControlPanelOutsideRight(isAndroidHost: false, isFullscreen: false, isFloating: false, containerWidth: 1280))
        XCTAssertTrue(hudShouldDockControlPanelOutsideRight(isAndroidHost: false, isFullscreen: false, isFloating: false, containerWidth: 360))

        XCTAssertEqual(hudComputeControlPanelWidth(dockOutsideRight: true, containerWidth: 320, availableWorkWidth: 1920), 380)
        XCTAssertEqual(hudComputeControlPanelWidth(dockOutsideRight: true, containerWidth: 320, availableWorkWidth: 360), 340)
        XCTAssertEqual(hudComputeControlPanelWidth(dockOutsideRight: false, containerWidth: 1280, availableWorkWidth: 1920), 380)

        XCTAssertEqual(hudComputePanelQuickTileWidth(availableWidth: 356, tileCount: 4, spacing: 6, minTileWidth: 74), 84.5, accuracy: 0.1)
        XCTAssertEqual(hudComputePanelQuickTileWidth(availableWidth: 356, tileCount: 5, spacing: 6, minTileWidth: 74), 74.0, accuracy: 0.1)
        XCTAssertEqual(hudComputePanelQuickTileWidth(availableWidth: 356, tileCount: 6, spacing: 6, minTileWidth: 74), 74.0, accuracy: 0.1)

        let dockMid = hudComputeRightDockedPanelFrame(
            anchorMaxX: 500,
            clientMinY: 100,
            clientMaxY: 900,
            visibleMinX: 0,
            visibleMinY: 0,
            visibleW: 1920,
            visibleH: 1080,
            panelW: 380,
            panelH: 500,
            capsuleH: 40,
            yFraction: 0.5
        )
        XCTAssertEqual(dockMid.x, 508, accuracy: 0.5)
        XCTAssertEqual(dockMid.width, 380, accuracy: 0.5)
        XCTAssertEqual(dockMid.height, 500, accuracy: 0.5)
        XCTAssertEqual(dockMid.y, 250, accuracy: 1.0)

        let dockTop = hudComputeRightDockedPanelFrame(
            anchorMaxX: 500,
            clientMinY: 100,
            clientMaxY: 900,
            visibleMinX: 0,
            visibleMinY: 0,
            visibleW: 1920,
            visibleH: 1080,
            panelW: 380,
            panelH: 500,
            capsuleH: 40,
            yFraction: 0.0
        )
        let dockBot = hudComputeRightDockedPanelFrame(
            anchorMaxX: 500,
            clientMinY: 100,
            clientMaxY: 900,
            visibleMinX: 0,
            visibleMinY: 0,
            visibleW: 1920,
            visibleH: 1080,
            panelW: 380,
            panelH: 500,
            capsuleH: 40,
            yFraction: 1.0
        )
        XCTAssertGreaterThan(dockTop.y, dockBot.y)

        let dockClamped = hudComputeRightDockedPanelFrame(
            anchorMaxX: 1880,
            clientMinY: 100,
            clientMaxY: 900,
            visibleMinX: 0,
            visibleMinY: 0,
            visibleW: 1920,
            visibleH: 1080,
            panelW: 380,
            panelH: 500,
            capsuleH: 40,
            yFraction: 0.5
        )
        XCTAssertEqual(dockClamped.x, 1920 - 380 - 10, accuracy: 0.5)
        XCTAssertEqual(dockClamped.width, 380, accuracy: 0.5)

        XCTAssertEqual(hudComputePanelAnchorLocalX(panelMinX: 508, panelW: 380, capsuleMinX: 452, capsuleW: 40), 16, accuracy: 0.5)
        XCTAssertEqual(hudComputePanelAnchorLocalX(panelMinX: 1920 - 380 - 10, panelW: 380, capsuleMinX: 1920 - 40 - 8, capsuleW: 40), 380 - 18, accuracy: 0.5)
    }

    func testAllSharedSvgIconsParseToValidPaths() {
        for icon in HudIconId.allCases {
            switch icon {
            case .chevronLeft, .chevronRight, .chevronDown, .floatingClose, .floatingRestore:
                // Procedural cross-platform icons (rendered identically on Android Canvas, Windows D2D, macOS CGContext)
                var rgba = [UInt8](repeating: 0, count: 32 * 32 * 4)
                let ctx = CGContext(
                    data: &rgba,
                    width: 32,
                    height: 32,
                    bitsPerComponent: 8,
                    bytesPerRow: 32 * 4,
                    space: CGColorSpaceCreateDeviceRGB(),
                    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
                )
                XCTAssertNotNil(ctx)
                if let ctx {
                    HudVectorIcons.draw(
                        icon,
                        in: ctx,
                        rect: CGRect(x: 4, y: 4, width: 24, height: 24),
                        color: CGColor(red: 1, green: 1, blue: 1, alpha: 1),
                        isFlipped: true
                    )
                    let litPixels = stride(from: 3, to: rgba.count, by: 4).filter { rgba[$0] > 0 }.count
                    XCTAssertGreaterThan(litPixels, 20, "Procedural icon \(icon) rendered empty")
                }
            default:
                let resolved = HudVectorIcons.resolvedPath(for: icon)
                XCTAssertNotNil(resolved, "Icon \(icon) failed SVG parse")
                if let bbox = resolved?.path.boundingBoxOfPath {
                    XCTAssertGreaterThan(bbox.width, 100, "Icon \(icon) bbox width too small")
                    XCTAssertGreaterThan(bbox.height, 100, "Icon \(icon) bbox height too small")
                }
            }
        }
    }

    func testClassifyKeyDownHandlesSyntheticUnicodeAndHardwareScancodes() {
        // 1. Explicitly tagged synthetic Unicode always forwards as UTF-8 text regardless of layout/IME.
        for layout in ["com.apple.keylayout.ABC", "com.apple.keylayout.Russian", nil] as [String?] {
            XCTAssertEqual(
                ViewerKeymap.classifyKeyDown(
                    keyCode: 0x00,
                    characters: "a",
                    hasHotkeyModifier: false,
                    hasShiftModifier: false,
                    hasCapsLockModifier: false,
                    isNonTextControlKey: false,
                    hasMarkedText: false,
                    isPlainAsciiSource: layout != nil,
                    keyboardLayoutID: layout,
                    isTaggedSyntheticUnicode: true
                ),
                .directTextInput("a")
            )
        }
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x0B,
                characters: "B",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: true
            ),
            .directTextInput("B")
        )

        // 2. Untagged synthetic Unicode on keyCode 0 under ABC/US (e.g. legacy streamer, Dictation, Emoji)
        // must not fall into hardware scancode 0x1E ('A').
        for txt in ["你", "b", "A", "你好", "😀"] {
            XCTAssertEqual(
                ViewerKeymap.classifyKeyDown(
                    keyCode: 0x00,
                    characters: txt,
                    hasHotkeyModifier: false,
                    hasShiftModifier: false,
                    hasCapsLockModifier: false,
                    isNonTextControlKey: false,
                    hasMarkedText: false,
                    isPlainAsciiSource: true,
                    keyboardLayoutID: "com.apple.keylayout.ABC",
                    isTaggedSyntheticUnicode: false
                ),
                .directTextInput(txt),
                "Expected directTextInput for synthetic '\(txt)'"
            )
        }

        // 3. Normal physical hardware keys under ABC remain hardware scancodes.
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x00,
                characters: "a",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x1E, extended: false))
        )
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x00,
                characters: "A",
                hasHotkeyModifier: false,
                hasShiftModifier: true,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x1E, extended: false))
        )
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x00,
                characters: "A",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: true,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x1E, extended: false))
        )
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x12,
                characters: "!",
                hasHotkeyModifier: false,
                hasShiftModifier: true,
                hasCapsLockModifier: true,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x02, extended: false))
        )
        // Numpad & PUA function keys stay hardware scancodes.
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x53,
                characters: "1",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x4F, extended: false))
        )
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x76,
                characters: "\u{F707}",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.ABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x3E, extended: false))
        )
        // Russian layout physical keyCode 0 stays hardware scancode.
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x00,
                characters: "ф",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: true,
                keyboardLayoutID: "com.apple.keylayout.Russian",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x1E, extended: false))
        )
        // Local Chinese IME routes regular untagged physical key presses to NSTextInputClient.
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x00,
                characters: "a",
                hasHotkeyModifier: false,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: false,
                keyboardLayoutID: "com.apple.inputmethod.SCIM.ITABC",
                isTaggedSyntheticUnicode: false
            ),
            .macInputMethod
        )
        // Hotkeys always win.
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x00,
                characters: "a",
                hasHotkeyModifier: true,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: false,
                isPlainAsciiSource: false,
                keyboardLayoutID: "com.apple.inputmethod.SCIM.ITABC",
                isTaggedSyntheticUnicode: true
            ),
            .hardwareScancode(WinScancode(code: 0x1E, extended: false))
        )
    }

    func testFullscreenAndWindowedFrameAdaptationForScreenChanges() {
        // Virtual display grows from 1405x843 to 1866x1096: borderless fullscreen expands to full new bounds.
        let fs = resolveBorderlessFullscreenRect(
            screenX: 0,
            screenY: 0,
            screenW: 1866,
            screenH: 1096
        )
        XCTAssertEqual(fs, ViewerWindowRect(x: 0, y: 0, width: 1866, height: 1096))

        // Exiting borderless fullscreen when previous windowed frame was fullscreen-sized shrinks inside visibleFrame so titlebar stays accessible.
        let restored = clampWindowedFrameToVisibleScreen(
            currentX: 0,
            currentY: 0,
            currentW: 1866,
            currentH: 1096,
            visibleMinX: 0,
            visibleMinY: 90,
            visibleW: 1866,
            visibleH: 976,
            fullScreenW: 1866,
            fullScreenH: 1096,
            shrinkIfCoversScreen: true
        )
        XCTAssertLessThan(restored.width, 1866)
        XCTAssertLessThan(restored.height, 976)
        XCTAssertGreaterThanOrEqual(restored.y, 90)
        XCTAssertLessThanOrEqual(restored.y + restored.height, 90 + 976)

        // When virtual display shrinks in windowed mode, oversized frame and offscreen top edge are clamped into visibleFrame.
        let shrunk = clampWindowedFrameToVisibleScreen(
            currentX: 200,
            currentY: 500,
            currentW: 1440,
            currentH: 900,
            visibleMinX: 0,
            visibleMinY: 70,
            visibleW: 1280,
            visibleH: 720,
            shrinkIfCoversScreen: false
        )
        XCTAssertEqual(shrunk.width, 1280)
        XCTAssertEqual(shrunk.height, 720)
        XCTAssertEqual(shrunk.x, 0)
        XCTAssertEqual(shrunk.y, 70)
    }

    func testFixedResolutionAspectResolveAndImmediateWindowSnap() {
        // Dynamic mode returns nil.
        XCTAssertNil(resolveLockedWindowAspectSize(
            configWidth: 0, configHeight: 0,
            streamWidth: 1920, streamHeight: 1080,
            hasVideoInfo: true, isAdaptingResolution: false
        ))

        // While adapting resolution (user just picked 1920x1200 in HUD while stream still emits 1080p),
        // locked aspect immediately tracks requested config dimensions (1920x1200).
        let adaptingAspect = resolveLockedWindowAspectSize(
            configWidth: 1920, configHeight: 1200,
            streamWidth: 1920, streamHeight: 1080,
            hasVideoInfo: true, isAdaptingResolution: true
        )
        XCTAssertEqual(adaptingAspect?.width, 1920)
        XCTAssertEqual(adaptingAspect?.height, 1200)

        // Once stream updates (isAdaptingResolution=false), locked aspect follows real stream size.
        let liveAspect = resolveLockedWindowAspectSize(
            configWidth: 1920, configHeight: 1200,
            streamWidth: 1920, streamHeight: 1200,
            hasVideoInfo: true, isAdaptingResolution: false
        )
        XCTAssertEqual(liveAspect?.width, 1920)
        XCTAssertEqual(liveAspect?.height, 1200)

        // Switching 16:9 (1280x720 content + 28pt titlebar) -> 16:10 snaps immediately without manual drag.
        let snapped16x10 = snapWindowedFrameToFixedAspect(
            currentX: 100, currentY: 120, currentW: 1280, currentH: 748,
            chromeW: 0, chromeH: 28,
            aspectW: 1920, aspectH: 1200,
            visibleMinX: 0, visibleMinY: 90, visibleW: 1706, visibleH: 840
        )
        XCTAssertNotNil(snapped16x10)
        if let r = snapped16x10 {
            let contentRatio = r.width / (r.height - 28.0)
            XCTAssertEqual(contentRatio, 1.6, accuracy: 0.01)
            // Calling again once already snapped is a clean no-op (no jitter).
            let second = snapWindowedFrameToFixedAspect(
                currentX: r.x, currentY: r.y, currentW: r.width, currentH: r.height,
                chromeW: 0, chromeH: 28,
                aspectW: 1920, aspectH: 1200,
                visibleMinX: 0, visibleMinY: 90, visibleW: 1706, visibleH: 840
            )
            XCTAssertNil(second)
        }

        // Switching landscape 16:9 -> portrait 9:16 fits within visible height with no min-width lockout.
        let portrait = snapWindowedFrameToFixedAspect(
            currentX: 200, currentY: 150, currentW: 1280, currentH: 748,
            chromeW: 0, chromeH: 28,
            aspectW: 1080, aspectH: 1920,
            visibleMinX: 0, visibleMinY: 90, visibleW: 1706, visibleH: 840
        )
        XCTAssertNotNil(portrait)
        if let p = portrait {
            XCTAssertLessThanOrEqual(p.height, 840)
            XCTAssertGreaterThanOrEqual(p.y, 90)
            XCTAssertEqual(p.width / (p.height - 28.0), 1080.0 / 1920.0, accuracy: 0.01)
        }
    }

    func testPortForwardValidationAndNetworkPanelRebuildFiltering() {
        let validForward = ViewerPortForwardRule(id: "f1", name: "Web", direction: "forward", enabled: true, localPort: 18080, remotePort: 8080)
        let validReverse = ViewerPortForwardRule(id: "r1", name: "API", direction: "reverse", enabled: true, localPort: 9000, remotePort: 19000)
        XCTAssertNil(hudValidatePortForwardRules([validForward, validReverse]))

        let badRange = ViewerPortForwardRule(id: "b1", direction: "forward", enabled: true, localPort: 0, remotePort: 80)
        XCTAssertNotNil(hudValidatePortForwardRules([badRange]))

        let badReserved = ViewerPortForwardRule(id: "b2", direction: "reverse", enabled: true, localPort: 13389, remotePort: 3389)
        XCTAssertNotNil(hudValidatePortForwardRules([badReserved]))

        let dup1 = ViewerPortForwardRule(id: "d1", direction: "forward", enabled: true, localPort: 18080, remotePort: 80)
        let dup2 = ViewerPortForwardRule(id: "d2", direction: "forward", enabled: true, localPort: 18080, remotePort: 81)
        XCTAssertNotNil(hudValidatePortForwardRules([dup1, dup2]))
        var dup2Disabled = dup2
        dup2Disabled.enabled = false
        XCTAssertNil(hudValidatePortForwardRules([dup1, dup2Disabled]))

        let normalized = hudNormalizePortForwardRules([
            ViewerPortForwardRule(id: "", name: "  ", direction: "invalid", enabled: true, localPort: 8080, remotePort: 80, remoteHost: "", localHost: "")
        ])
        XCTAssertEqual(normalized[0].id, "pf-1")
        XCTAssertEqual(normalized[0].direction, "forward")
        XCTAssertNil(normalized[0].name)
        XCTAssertEqual(normalized[0].remoteHost, "127.0.0.1")
        XCTAssertEqual(normalized[0].localHost, "127.0.0.1")

        // Route RTT / loss changes & portForwardStatuses traffic updates should NOT trigger full panel rebuilds.
        var tmA = ViewerTelemetry()
        tmA.routes = [
            ViewerRouteItem(kind: "p2p-v4", label: "P2P", nodeName: nil, addr: "198.51.100.2:50000", reachable: true, relayDisabled: false, rttMs: 12.0, lossPct: 0.0, current: true),
            ViewerRouteItem(kind: "relay-v4", label: "Relay", nodeName: "Tokyo", addr: "203.0.113.10:34880", reachable: true, relayDisabled: false, rttMs: 42.0, lossPct: 0.0, current: false),
        ]
        tmA.portForwards = [validForward]
        tmA.portForwardStatuses = [ViewerPortForwardStatus(ruleId: "f1", direction: "forward", enabled: true, active: true, localPort: 18080, remotePort: 8080, activeConns: 1, bytesTx: 100, bytesRx: 200)]

        var tmB = tmA
        tmB.routes[0].rttMs = 15.8
        tmB.routes[0].lossPct = 0.2
        tmB.routes[1].rttMs = 39.4
        tmB.portForwardStatuses[0].bytesTx = 9000
        tmB.portForwardStatuses[0].activeConns = 3
        XCTAssertFalse(hudNetworkPanelRequiresRebuild(prev: tmA, next: tmB))

        // Route selection / reachability / rules count change DOES require rebuild.
        var tmC = tmB
        tmC.routes[0].current = false
        tmC.routes[1].current = true
        XCTAssertTrue(hudNetworkPanelRequiresRebuild(prev: tmB, next: tmC))
    }

    func testWaitModalPresentationAndNoticeAlignmentWithWindows() {
        XCTAssertEqual(hudFormatWaitElapsed(-3), "已等待 00:00")
        XCTAssertEqual(hudFormatWaitElapsed(65), "已等待 01:05")
        XCTAssertEqual(hudComputeWaitModalWidth(containerWidth: 1280), 380)
        XCTAssertEqual(hudComputeWaitModalWidth(containerWidth: 360), 328)
        XCTAssertEqual(hudComputeWaitModalWidth(containerWidth: 260), 280)

        XCTAssertTrue(hudShouldIgnoreTelemetryLaunchNotice("已启动视频串流远控"))
        XCTAssertTrue(hudShouldIgnoreTelemetryLaunchNotice("已启动 RDP 远控"))
        XCTAssertFalse(hudShouldIgnoreTelemetryLaunchNotice("已切换至直连线路"))

        // 1) Connecting with profileName & default fallback
        let conn = hudBuildWaitModalPresentation(
            state: .connecting(message: ""),
            profileName: "Work-Win",
            waitSeconds: 5
        )
        XCTAssertEqual(conn.tone, .connecting)
        XCTAssertEqual(conn.badgeText, "连接中")
        XCTAssertEqual(conn.titleText, "正在连接 Work-Win")
        XCTAssertEqual(conn.subtitleText, "正在建立安全连接")
        XCTAssertEqual(conn.statusPillText, "已等待 00:05")
        XCTAssertEqual(conn.secondaryButtonTitle, "取消")
        XCTAssertFalse(conn.secondaryButtonIsDanger)
        XCTAssertEqual(conn.primaryButtonTitle, "立即重试")
        XCTAssertEqual(conn.capsuleText, "正在连接...")

        // 2) Connecting without profileName falls back to host title
        let connNoProfile = hudBuildWaitModalPresentation(
            state: .connecting(message: "正在连接远程画面..."),
            profileName: "",
            waitSeconds: 0
        )
        XCTAssertEqual(connNoProfile.titleText, "正在连接主机")
        XCTAssertEqual(connNoProfile.subtitleText, "正在连接远程画面...")

        // 3) Reconnecting
        let recon = hudBuildWaitModalPresentation(
            state: .reconnecting(message: ""),
            profileName: "Work-Win",
            waitSeconds: 72,
            retryFeedback: "正在重新连接"
        )
        XCTAssertEqual(recon.tone, .warning)
        XCTAssertEqual(recon.badgeText, "自动重连中")
        XCTAssertEqual(recon.titleText, "连接中断，正在重连")
        XCTAssertEqual(recon.subtitleText, "正在重新连接")
        XCTAssertEqual(recon.statusPillText, "已等待 01:12")
        XCTAssertEqual(recon.secondaryButtonTitle, "退出")
        XCTAssertTrue(recon.secondaryButtonIsDanger)
        XCTAssertEqual(recon.primaryButtonTitle, "立即重试")
        XCTAssertEqual(recon.capsuleText, "正在自动重连...")

        // 4) Host updating
        let upd = hudBuildWaitModalPresentation(
            state: .hostUpdating(waitSec: 25, message: ""),
            profileName: "Work-Win",
            waitSeconds: 25
        )
        XCTAssertEqual(upd.tone, .warning)
        XCTAssertEqual(upd.badgeText, "更新维护中")
        XCTAssertEqual(upd.titleText, "被控端更新中")
        XCTAssertEqual(upd.subtitleText, "更新完成后将自动重连")
        XCTAssertEqual(upd.statusPillText, "已等待 00:25")
        XCTAssertEqual(upd.secondaryButtonTitle, "退出")
        XCTAssertTrue(upd.secondaryButtonIsDanger)
        XCTAssertEqual(upd.primaryButtonTitle, "立即重试")
        XCTAssertEqual(upd.capsuleText, "被控端更新中...")

        // 5) Session ended: taken over & kicked
        let taken = hudBuildWaitModalPresentation(
            state: .sessionEnded(reason: "taken_over", by: "iMac-Office", message: ""),
            profileName: "Work-Win",
            waitSeconds: 99
        )
        XCTAssertEqual(taken.tone, .danger)
        XCTAssertEqual(taken.badgeText, "已被接管")
        XCTAssertEqual(taken.titleText, "当前远控已被接管")
        XCTAssertEqual(taken.subtitleText, "当前远控已被 iMac-Office 接管")
        XCTAssertEqual(taken.statusPillText, "自动重连已暂停，可手动重新接管")
        XCTAssertEqual(taken.secondaryButtonTitle, "退出会话")
        XCTAssertTrue(taken.secondaryButtonIsDanger)
        XCTAssertEqual(taken.primaryButtonTitle, "重新接管")
        XCTAssertEqual(taken.capsuleText, "连接已被接管")

        let kickedFeedback = hudBuildWaitModalPresentation(
            state: .sessionEnded(reason: "kicked", by: "", message: ""),
            profileName: "Work-Win",
            waitSeconds: 0,
            retryFeedback: "正在重新接管..."
        )
        XCTAssertEqual(kickedFeedback.badgeText, "已被断开")
        XCTAssertEqual(kickedFeedback.titleText, "远控连接已断开")
        XCTAssertEqual(kickedFeedback.subtitleText, "正在重新接管...")
        XCTAssertEqual(kickedFeedback.capsuleText, "连接已被断开")

        // 6) Hidden state capsule text
        let hiddenSuspended = hudBuildWaitModalPresentation(
            state: .hidden,
            profileName: "Work-Win",
            waitSeconds: 0,
            isAdaptingResolution: false,
            isTempSuspended: true
        )
        XCTAssertEqual(hiddenSuspended.capsuleText, "控制 · 已暂停")

        // 7) Status notice tone classification
        XCTAssertEqual(
            hudClassifyStatusNoticeTone("未授予系统“辅助功能”权限", isAdaptingResolution: false, isTempSuspended: false),
            .warning
        )
        XCTAssertEqual(
            hudClassifyStatusNoticeTone("端口映射设置失败", isAdaptingResolution: false, isTempSuspended: false),
            .danger
        )
    }

    func testNetworkProtocolConfigAndQuickSwitchFallback() throws {
        // 1. Decode ViewerConfig with relayPool & network settings
        let initJSON = """
        {
          "ctrlAddr":"127.0.0.1:5000",
          "ctrlToken":"tok",
          "profileId":"p1",
          "sessionProtocol":"DIRECT_STREAM",
          "transportMode":"P2P_FIRST",
          "autoSwitchRelay":false,
          "aggressivePunch":true,
          "idlePrewarmMode":"full",
          "punchStrength":"gentle",
          "tunnelRoom":"room-mac",
          "hasTunnelToken":true,
          "relayPoolIds":["rp-1"],
          "relayPool":[
            {"id":"rp-1","name":"Relay HK","addr":"203.0.113.10:11010","p2pOnly":false},
            {"id":"rp-2","name":"Relay SG","addr":"203.0.113.11:11010","p2pOnly":true}
          ]
        }
        """
        let cfg = try JSONDecoder().decode(ViewerConfig.self, from: Data(initJSON.utf8))
        XCTAssertFalse(cfg.autoSwitchRelay)
        XCTAssertTrue(cfg.aggressivePunch)
        XCTAssertEqual(cfg.idlePrewarmMode, "full")
        XCTAssertEqual(cfg.punchStrength, "gentle")
        XCTAssertEqual(cfg.tunnelRoom, "room-mac")
        XCTAssertTrue(cfg.hasTunnelToken)
        XCTAssertEqual(cfg.relayPoolIds, ["rp-1"])
        XCTAssertEqual(cfg.relayPool.count, 2)
        XCTAssertEqual(cfg.relayPool[1].p2pOnly, true)

        // 2. Parse inbound stats message syncing network fields
        let statsJSON = #"{"cmd":"stats","connected":true,"sessionProtocol":"DIRECT_STREAM","transportMode":"RELAY_ONLY","autoSwitchRelay":true,"aggressivePunch":false,"idlePrewarmMode":"off","punchStrength":"gentle","tunnelRoom":"room-next","hasTunnelToken":false,"relayPoolIds":["rp-2"]}"#
        let msg = ViewerControlCodec.parseInboundJSONLine(statsJSON)
        guard case let .stats(tm, _, _) = msg else {
            return XCTFail("expected .stats")
        }
        XCTAssertEqual(tm.transportMode, "RELAY_ONLY")
        XCTAssertEqual(tm.autoSwitchRelay, true)
        XCTAssertEqual(tm.aggressivePunch, false)
        XCTAssertEqual(tm.idlePrewarmMode, "off")
        XCTAssertEqual(tm.punchStrength, "gentle")
        XCTAssertEqual(tm.tunnelRoom, "room-next")
        XCTAssertEqual(tm.hasTunnelToken, false)
        XCTAssertEqual(tm.relayPoolIds, ["rp-2"])

        // 3. Always-available quick transport switch even when routes are empty
        var emptyTel = ViewerTelemetry()
        emptyTel.connected = true
        let qToRelay = hudResolveQuickTransportSwitch(cfg: cfg, telemetry: emptyTel)
        XCTAssertTrue(qToRelay.available)
        XCTAssertEqual(qToRelay.label, "切至中继")
        XCTAssertEqual(qToRelay.targetKind, "relay-v4")

        var relayActiveTel = emptyTel
        relayActiveTel.activeRoute = "relay-v4"
        let qBackP2P = hudResolveQuickTransportSwitch(cfg: cfg, telemetry: relayActiveTel)
        XCTAssertTrue(qBackP2P.available)
        XCTAssertEqual(qBackP2P.label, "切回 P2P")
        XCTAssertEqual(qBackP2P.targetKind, "p2p-v4")

        var relayOnlyCfg = cfg
        relayOnlyCfg.transportMode = "RELAY_ONLY"
        let qToP2P = hudResolveQuickTransportSwitch(cfg: relayOnlyCfg, telemetry: relayActiveTel)
        XCTAssertTrue(qToP2P.available)
        XCTAssertEqual(qToP2P.label, "切至 P2P")
        XCTAssertEqual(qToP2P.targetKind, "p2p-v4")

        // 4. Protocol/transport labels, blocker validation & outbound IPC dict
        XCTAssertEqual(hudFormatProtocolShortLabel("DIRECT_STREAM"), "串流模式")
        XCTAssertEqual(hudFormatTransportShortLabel("RELAY_ONLY"), "服务器中继")
        XCTAssertEqual(hudFormatTransportShortLabel("P2P_FIRST"), "UDP P2P")

        XCTAssertNotNil(hudValidateNetworkChannelDraft(
            transportMode: "RELAY_ONLY",
            selectedRelayCount: 0,
            hasLegacyFallbackRelay: false,
            hasTunnelToken: true
        ))
        XCTAssertNil(hudValidateNetworkChannelDraft(
            transportMode: "P2P_FIRST",
            selectedRelayCount: 0,
            hasLegacyFallbackRelay: false,
            hasTunnelToken: true
        ))
        XCTAssertNotNil(hudValidateNetworkChannelDraft(
            transportMode: "P2P_FIRST",
            selectedRelayCount: 0,
            hasLegacyFallbackRelay: false,
            hasTunnelToken: false
        ))

        var tmNext = tm
        tmNext.tunnelRoom = "room-changed"
        XCTAssertTrue(hudNetworkPanelRequiresRebuild(prev: tm, next: tmNext))

        let upd = ViewerNetworkConfigUpdate(
            reconnectNow: true,
            sessionProtocol: "DIRECT_STREAM",
            transportMode: "RELAY_ONLY",
            autoSwitchRelay: false,
            aggressivePunch: false,
            idlePrewarmMode: "off",
            punchStrength: "auto",
            relayPoolIds: ["rp-1", "rp-2"],
            tunnelRoom: "room-new"
        )
        let jsonObj = upd.toJSONObject()
        XCTAssertEqual(jsonObj["cmd"] as? String, "apply_network_config")
        XCTAssertEqual(jsonObj["reconnectNow"] as? Bool, true)
        XCTAssertEqual(jsonObj["transportMode"] as? String, "RELAY_ONLY")
        XCTAssertEqual(jsonObj["idlePrewarmMode"] as? String, "off")
        XCTAssertEqual(jsonObj["punchStrength"] as? String, "auto")
        XCTAssertEqual(jsonObj["relayPoolIds"] as? [String], ["rp-1", "rp-2"])
        XCTAssertEqual(jsonObj["tunnelRoom"] as? String, "room-new")

        // 5. Auto-retry stream recovery policy gate
        XCTAssertTrue(hudShouldAutoRetryStreamRecovery(
            shuttingDown: false,
            isSessionEnded: false,
            isHostUpdating: false,
            hasReceivedFirstFrame: false
        ))
        XCTAssertFalse(hudShouldAutoRetryStreamRecovery(
            shuttingDown: true,
            isSessionEnded: false,
            isHostUpdating: false,
            hasReceivedFirstFrame: false
        ))
        XCTAssertFalse(hudShouldAutoRetryStreamRecovery(
            shuttingDown: false,
            isSessionEnded: true,
            isHostUpdating: false,
            hasReceivedFirstFrame: false
        ))
        XCTAssertFalse(hudShouldAutoRetryStreamRecovery(
            shuttingDown: false,
            isSessionEnded: false,
            isHostUpdating: true,
            hasReceivedFirstFrame: false
        ))
        XCTAssertFalse(hudShouldAutoRetryStreamRecovery(
            shuttingDown: false,
            isSessionEnded: false,
            isHostUpdating: false,
            hasReceivedFirstFrame: true
        ))
    }

    func testMacViewerCompatibilityFixes() throws {
        // 1. Proportional downscaling above 3840x2400 prevents Retina aspect distortion.
        let fiveK = resolveStreamDimensions(cfgW: 0, cfgH: 0, fallbackW: 5120, fallbackH: 2880)
        XCTAssertEqual(fiveK.width, 3840)
        XCTAssertEqual(fiveK.height, 2160)

        let ultrawide = resolveStreamDimensions(cfgW: 0, cfgH: 0, fallbackW: 5120, fallbackH: 1440)
        XCTAssertEqual(ultrawide.width, 3840)
        XCTAssertEqual(ultrawide.height, 1080)

        let portrait = resolveStreamDimensions(cfgW: 2400, cfgH: 4800, fallbackW: 1920, fallbackH: 1080)
        XCTAssertEqual(portrait.width, 1920)
        XCTAssertEqual(portrait.height, 3840)

        // 2. CLI overrides after --stdin-init + swapCmdCtrl/enableCursorCache JSON persistence + 200 Mbps clamp + slow-then-fast slider curve.
        let stdinJson = """
        {
          "host": "10.0.0.8",
          "port": 34890,
          "streamFps": 60,
          "preferHevc": true,
          "fullscreen": true,
          "swapCmdCtrl": true,
          "enableCursorCache": false
        }
        """
        let opts = try ViewerCliParser.parse(
            arguments: [
                "ldq-remote-viewer",
                "--stdin-init",
                "--fps", "120",
                "--no-hevc",
                "--windowed",
                "--bitrate", "250",
            ],
            stdinData: Data(stdinJson.utf8)
        )
        XCTAssertEqual(opts.config.streamFps, 120)
        XCTAssertFalse(opts.config.preferHevc)
        XCTAssertFalse(opts.config.fullscreen)
        XCTAssertTrue(opts.config.swapCmdCtrl)
        XCTAssertFalse(opts.config.enableCursorCache)
        XCTAssertEqual(opts.config.targetBitrateMbps, 200)
        XCTAssertEqual(hudSliderFractionToBitrateMbps(0.0), 1)
        XCTAssertEqual(hudSliderFractionToBitrateMbps(1.0), 200)
        let midMbps = hudSliderFractionToBitrateMbps(0.5)
        XCTAssertTrue((45...55).contains(midMbps))
        for mbps in 1...200 {
            XCTAssertEqual(hudSliderFractionToBitrateMbps(hudBitrateMbpsToSliderFraction(mbps)), mbps)
        }

        // 3. Video sequence gating with UInt32 wrap-around and trailing P-frame drop until IDR.
        var gate = ViewerVideoSequenceGate()
        XCTAssertEqual(gate.evaluate(seq: 1, isIdr: false), .dropAndRequestIdr)
        XCTAssertEqual(gate.evaluate(seq: 2, isIdr: true), .decode)
        XCTAssertEqual(gate.evaluate(seq: UInt32.max - 1, isIdr: true), .decode)
        XCTAssertEqual(gate.evaluate(seq: UInt32.max, isIdr: false), .decode)
        XCTAssertEqual(gate.evaluate(seq: 0, isIdr: false), .decode)
        XCTAssertEqual(gate.evaluate(seq: 1, isIdr: false), .decode)
        XCTAssertEqual(gate.evaluate(seq: 3, isIdr: false), .dropAndRequestIdr)
        XCTAssertEqual(gate.evaluate(seq: 4, isIdr: false), .dropAndRequestIdr)
        XCTAssertEqual(gate.evaluate(seq: 5, isIdr: true), .decode)

        // 4. Ctrl+Option escape hatch works regardless of which modifier lifts first, unless polluted.
        var esc = ViewerShortcutEscapeState()
        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: ViewerKeymap.controlMask | ViewerKeymap.optionMask, canToggle: true))
        XCTAssertTrue(esc.onFlagsChanged(flagsRaw: ViewerKeymap.optionMask, canToggle: true))
        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: 0, canToggle: true))

        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: ViewerKeymap.controlMask | ViewerKeymap.optionMask, canToggle: true))
        XCTAssertTrue(esc.onFlagsChanged(flagsRaw: ViewerKeymap.controlMask, canToggle: true))
        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: 0, canToggle: true))

        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: ViewerKeymap.controlMask | ViewerKeymap.optionMask, canToggle: true))
        esc.onNonModifierKeyDown()
        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: ViewerKeymap.optionMask, canToggle: true))
        XCTAssertFalse(esc.onFlagsChanged(flagsRaw: 0, canToggle: true))

        // 5. Active IME marked text preserves control keys for candidate bar instead of forwarding raw scancodes.
        for navCode: UInt16 in [0x24, 0x33, 0x35, 0x7B] {
            XCTAssertEqual(
                ViewerKeymap.classifyKeyDown(
                    keyCode: navCode,
                    characters: "",
                    hasHotkeyModifier: false,
                    hasShiftModifier: false,
                    hasCapsLockModifier: false,
                    isNonTextControlKey: true,
                    hasMarkedText: true,
                    isPlainAsciiSource: false,
                    keyboardLayoutID: "com.apple.inputmethod.SCIM.ITABC",
                    isTaggedSyntheticUnicode: false
                ),
                .macInputMethod
            )
        }
        XCTAssertEqual(
            ViewerKeymap.classifyKeyDown(
                keyCode: 0x08,
                characters: "c",
                hasHotkeyModifier: true,
                hasShiftModifier: false,
                hasCapsLockModifier: false,
                isNonTextControlKey: false,
                hasMarkedText: true,
                isPlainAsciiSource: false,
                keyboardLayoutID: "com.apple.inputmethod.SCIM.ITABC",
                isTaggedSyntheticUnicode: false
            ),
            .hardwareScancode(WinScancode(code: 0x2E, extended: false))
        )

        // 6. Symmetrical MacKeymap & ViewerKeymap additions (F13-F20, Keypad '=', ISO/JIS, Context Menu).
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x5D, extended: true), 0x6E)
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x59, extended: false), 0x51)
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x56, extended: false), 0x0A)
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x64, extended: false), 0x69)
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x6B, extended: false), 0x5A)
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x7D, extended: false), 0x5D)
        XCTAssertEqual(ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x0A), WinScancode(code: 0x56, extended: false))
        XCTAssertEqual(ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x69), WinScancode(code: 0x64, extended: false))
        XCTAssertEqual(ViewerKeymap.macKeyCodeToWindowsScancode(keyCode: 0x5D), WinScancode(code: 0x7D, extended: false))

        // 7. Clipboard inbound sanitization (BOM, NUL, CRLF, malformed UTF-8) & bounded deduplication.
        var bomAndCrlf = Data([0xEF, 0xBB, 0xBF])
        bomAndCrlf.append(Data("hello\r\nworld\0\0".utf8))
        XCTAssertEqual(sanitizeInboundClipboardText(bomAndCrlf), "hello\nworld")
        XCTAssertFalse(sanitizeInboundClipboardText(Data([0x61, 0xFF, 0x62])).isEmpty)

        let bounded = boundedClipboardLf("a你你你", maxUtf8Bytes: 5)
        XCTAssertEqual(bounded, "a你")
        XCTAssertEqual(boundedClipboardLf(bounded, maxUtf8Bytes: 5), bounded)
    }

    func testAndroid5TierResolutionPolicyAndWireEncoding() throws {
        XCTAssertEqual(normalizeAndroidResolutionMode("2k"), "2560")
        XCTAssertEqual(normalizeAndroidResolutionMode("1080p"), "1920")
        XCTAssertEqual(normalizeAndroidResolutionMode(nil), "auto")
        XCTAssertEqual(wireCodeForAndroidResolutionMode("auto"), AndroidResolutionWireMode.auto)
        XCTAssertEqual(wireCodeForAndroidResolutionMode("1280"), AndroidResolutionWireMode.tier1280)
        XCTAssertEqual(wireCodeForAndroidResolutionMode("1920"), AndroidResolutionWireMode.tier1920)
        XCTAssertEqual(wireCodeForAndroidResolutionMode("2560"), AndroidResolutionWireMode.tier2560)
        XCTAssertEqual(wireCodeForAndroidResolutionMode("native"), AndroidResolutionWireMode.native)

        let d1280 = computeAndroidTierDimensions(screenWidth: 1440, screenHeight: 3088, mode: "1280")
        XCTAssertEqual(d1280.width, 596)
        XCTAssertEqual(d1280.height, 1280)
        let d1920 = computeAndroidTierDimensions(screenWidth: 1440, screenHeight: 3088, mode: "1920")
        XCTAssertEqual(d1920.width, 896)
        XCTAssertEqual(d1920.height, 1920)
        let d2560 = computeAndroidTierDimensions(screenWidth: 1440, screenHeight: 3088, mode: "2560")
        XCTAssertEqual(d2560.width, 1194)
        XCTAssertEqual(d2560.height, 2560)
        let dNative = computeAndroidTierDimensions(screenWidth: 1440, screenHeight: 3088, mode: "native")
        XCTAssertEqual(dNative.width, 1440)
        XCTAssertEqual(dNative.height, 3088)
        let dLand = computeAndroidTierDimensions(screenWidth: 3088, screenHeight: 1440, mode: "1920")
        XCTAssertEqual(dLand.width, 1920)
        XCTAssertEqual(dLand.height, 896)
        let dFhd = computeAndroidTierDimensions(screenWidth: 1080, screenHeight: 2400, mode: "2560")
        XCTAssertEqual(dFhd.width, 1080)
        XCTAssertEqual(dFhd.height, 2400)

        XCTAssertEqual(resolveEffectiveAndroidOptionMode("2560", screenWidth: 1080, screenHeight: 2400), "native")
        XCTAssertEqual(buildAndroidResolutionOptions(screenWidth: 1080, screenHeight: 2400).count, 4)
        XCTAssertEqual(buildAndroidResolutionOptions(screenWidth: 1440, screenHeight: 3088).count, 5)

        let autoWire = ViewerWireCodec.encodeVideoConfig(
            width: 0,
            height: 0,
            fps: 60,
            bitrateMbps: 15,
            preferHevc: true,
            useVirtualDisplay: false,
            privacyScreen: false,
            enableCursorCache: true,
            redirectAudio: true,
            lockOnDisconnect: false,
            streamScalePercent: 0,
            blockHostInput: false,
            androidResolutionMode: AndroidResolutionWireMode.auto
        )
        XCTAssertEqual(autoWire.count, 10)
        XCTAssertEqual(readUInt16BE(autoWire, offset: 0), 0)
        XCTAssertEqual(readUInt16BE(autoWire, offset: 2), 0)
        XCTAssertEqual(autoWire[9], UInt8(AndroidResolutionWireMode.auto))

        let nativeWire = ViewerWireCodec.encodeVideoConfig(
            width: 1440,
            height: 3088,
            fps: 60,
            bitrateMbps: 15,
            preferHevc: true,
            useVirtualDisplay: false,
            privacyScreen: false,
            enableCursorCache: true,
            redirectAudio: true,
            lockOnDisconnect: false,
            streamScalePercent: 0,
            blockHostInput: false,
            androidResolutionMode: AndroidResolutionWireMode.native
        )
        XCTAssertEqual(nativeWire.count, 10)
        XCTAssertEqual(readUInt16BE(nativeWire, offset: 0), 1440)
        XCTAssertEqual(readUInt16BE(nativeWire, offset: 2), 3088)
        XCTAssertEqual(nativeWire[9], UInt8(AndroidResolutionWireMode.native))

        let cfgData = Data("""
        {
          "hostOs": "android",
          "hostScreenWidth": 1440,
          "hostScreenHeight": 3088,
          "androidResolutionMode": "2k",
          "muteWhenUnfocused": true
        }
        """.utf8)
        let cfg = try JSONDecoder().decode(ViewerConfig.self, from: cfgData)
        XCTAssertTrue(cfg.isHostAndroid)
        XCTAssertTrue(cfg.muteWhenUnfocused)
        XCTAssertEqual(cfg.hostScreenWidth, 1440)
        XCTAssertEqual(cfg.hostScreenHeight, 3088)
        XCTAssertEqual(cfg.androidResolutionMode, "2560")

        let inbound = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"stream_config","width":896,"height":1920,"hostScreenWidth":1440,"hostScreenHeight":3088,"androidResolutionMode":"1920","muteWhenUnfocused":true}"#)
        guard case let .streamConfig(sc)? = inbound else {
            XCTFail("expected streamConfig message")
            return
        }
        XCTAssertEqual(sc.hostScreenWidth, 1440)
        XCTAssertEqual(sc.hostScreenHeight, 3088)
        XCTAssertEqual(sc.androidResolutionMode, "1920")
        XCTAssertEqual(sc.muteWhenUnfocused, true)

        XCTAssertEqual(normalizeLinuxScaleMode(nil), "proportional")
        XCTAssertEqual(normalizeLinuxScaleMode("FRACTIONAL"), "fractional")
        XCTAssertEqual(wireCodeForLinuxScaleMode("proportional"), LinuxScaleWireMode.proportional)
        XCTAssertEqual(wireCodeForLinuxScaleMode("fractional"), LinuxScaleWireMode.fractional)
        let linuxFracWire = ViewerWireCodec.encodeVideoConfig(
            width: 2800,
            height: 1752,
            fps: 30,
            bitrateMbps: 5,
            preferHevc: true,
            useVirtualDisplay: true,
            privacyScreen: false,
            enableCursorCache: true,
            redirectAudio: true,
            lockOnDisconnect: false,
            streamScalePercent: 150,
            blockHostInput: false,
            androidResolutionMode: AndroidResolutionWireMode.none,
            linuxScaleMode: LinuxScaleWireMode.fractional
        )
        XCTAssertEqual(linuxFracWire.count, 10)
        XCTAssertEqual(linuxFracWire[9], UInt8(LinuxScaleWireMode.fractional))

        let linuxCfgData = Data(#"{"hostOs":"linux","linuxScaleMode":"fractional"}"#.utf8)
        let linuxCfg = try JSONDecoder().decode(ViewerConfig.self, from: linuxCfgData)
        XCTAssertTrue(linuxCfg.isHostLinux)
        XCTAssertEqual(linuxCfg.linuxScaleMode, "fractional")

        let linuxInbound = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"stream_config","width":2800,"height":1752,"scalePercent":150,"linuxScaleMode":"fractional"}"#)
        guard case let .streamConfig(lsc)? = linuxInbound else {
            XCTFail("expected linux streamConfig message")
            return
        }
        XCTAssertEqual(lsc.linuxScaleMode, "fractional")

        let androidAuto = resolveInitialWindowedContentSize(
            configWidth: 0,
            configHeight: 0,
            hostScreenWidth: 1440,
            hostScreenHeight: 3088,
            isHostAndroid: true,
            visibleW: 1920,
            visibleH: 1080
        )
        XCTAssertLessThan(androidAuto.width, androidAuto.height)
        XCTAssertEqual(androidAuto.width / androidAuto.height, 1440.0 / 3088.0, accuracy: 0.01)

        let androidFallback = resolveInitialWindowedContentSize(
            configWidth: 0,
            configHeight: 0,
            hostScreenWidth: 0,
            hostScreenHeight: 0,
            isHostAndroid: true,
            visibleW: 1920,
            visibleH: 1080
        )
        XCTAssertLessThan(androidFallback.width, androidFallback.height)
        XCTAssertEqual(androidFallback.width / androidFallback.height, 1080.0 / 2400.0, accuracy: 0.01)

        let desktopDefault = resolveInitialWindowedContentSize(
            configWidth: 0,
            configHeight: 0,
            hostScreenWidth: 0,
            hostScreenHeight: 0,
            isHostAndroid: false,
            visibleW: 2560,
            visibleH: 1400
        )
        XCTAssertGreaterThan(desktopDefault.width, desktopDefault.height)
    }

    func testHudViewOnlyVectorIcon() {
        XCTAssertEqual(HudIconId.viewOnly.rawValue, 17)
        XCTAssertNotNil(HudVectorIcons.resolvedPath(for: .viewOnly))
    }

    func testPortraitAndroidResizeClampingAllowsCompactWidthAndPreventsBlackBars() {
        // Portrait 9:20 target on 1466x812 visible screen must allow shrinking narrower than 320pt
        // and prevent growing past visible height.
        let minMax = resolveWindowContentMinMaxSizes(
            aspectW: 1080,
            aspectH: 2400,
            visibleW: 1466,
            visibleH: 812,
            chromeW: 0,
            chromeH: 28
        )
        XCTAssertEqual(minMax.minW, 180, accuracy: 0.5)
        XCTAssertEqual(minMax.minH, 400, accuracy: 2.0)
        XCTAssertEqual(minMax.maxH, 784, accuracy: 2.0)
        XCTAssertEqual(minMax.maxW / minMax.maxH, 1080.0 / 2400.0, accuracy: 0.01)

        // Dragging width down to 220pt stays exact portrait ratio without snapping to 320px black bars.
        let shrunk = clampWindowResizeFrameSizeForAspect(
            proposedFrameW: 220,
            proposedFrameH: 600,
            currentFrameW: 360,
            currentFrameH: 828,
            chromeW: 0,
            chromeH: 28,
            aspectW: 1080,
            aspectH: 2400,
            visibleW: 1466,
            visibleH: 812
        )
        XCTAssertEqual(shrunk.width, 220, accuracy: 1.0)
        XCTAssertEqual((shrunk.width) / (shrunk.height - 28.0), 1080.0 / 2400.0, accuracy: 0.01)

        // Dragging wider than max screen height fits safely inside visibleFrame without overflow.
        let oversized = clampWindowResizeFrameSizeForAspect(
            proposedFrameW: 600,
            proposedFrameH: 1300,
            currentFrameW: 360,
            currentFrameH: 828,
            chromeW: 0,
            chromeH: 28,
            aspectW: 1080,
            aspectH: 2400,
            visibleW: 1466,
            visibleH: 812
        )
        XCTAssertLessThanOrEqual(oversized.height, 812.0)
        XCTAssertEqual(oversized.width / (oversized.height - 28.0), 1080.0 / 2400.0, accuracy: 0.01)

        // Snapping an already-compact portrait window keeps its compact width instead of expanding to 320px.
        let snappedCompact = snapWindowedFrameToFixedAspect(
            currentX: 100,
            currentY: 120,
            currentW: 230,
            currentH: 500,
            chromeW: 0,
            chromeH: 28,
            aspectW: 1080,
            aspectH: 2400,
            visibleMinX: 0,
            visibleMinY: 90,
            visibleW: 1466,
            visibleH: 812
        )
        XCTAssertNotNil(snappedCompact)
        if let s = snappedCompact {
            XCTAssertLessThan(s.width, 260)
            XCTAssertEqual(s.width / (s.height - 28.0), 1080.0 / 2400.0, accuracy: 0.01)
        }
    }

    func testLockedLiveResizeAxisAndActiveScreenBoundsPreventJitterAndFlyOff() {
        // Start from 280x632 (content 280x600) on 540:1158 portrait screen; sub-4pt nudge keeps axis unlocked.
        var axisState = WindowLiveResizeAxisState(startContentW: 280, startContentH: 600)
        _ = clampWindowResizeFrameSizeLocked(
            proposedFrameW: 282,
            proposedFrameH: 634,
            currentFrameW: 280,
            currentFrameH: 632,
            chromeW: 0,
            chromeH: 32,
            aspectW: 540,
            aspectH: 1158,
            visibleW: 1466,
            visibleH: 812,
            axisState: &axisState
        )
        XCTAssertNil(axisState.widthDrives)

        // Crossing 4pt horizontally locks width-driven axis even if height later moves further on mouse jitter.
        let step1 = clampWindowResizeFrameSizeLocked(
            proposedFrameW: 295,
            proposedFrameH: 636,
            currentFrameW: 282,
            currentFrameH: 634,
            chromeW: 0,
            chromeH: 32,
            aspectW: 540,
            aspectH: 1158,
            visibleW: 1466,
            visibleH: 812,
            axisState: &axisState
        )
        XCTAssertEqual(axisState.widthDrives, true)
        XCTAssertEqual(step1.width, 295, accuracy: 0.5)

        let step2 = clampWindowResizeFrameSizeLocked(
            proposedFrameW: 300,
            proposedFrameH: 760,
            currentFrameW: step1.width,
            currentFrameH: step1.height,
            chromeW: 0,
            chromeH: 32,
            aspectW: 540,
            aspectH: 1158,
            visibleW: 1466,
            visibleH: 812,
            axisState: &axisState
        )
        XCTAssertEqual(axisState.widthDrives, true)
        XCTAssertEqual(step2.width, 300, accuracy: 0.5)
        XCTAssertEqual(step2.width / (step2.height - 32.0), 540.0 / 1158.0, accuracy: 0.01)

        // Strict active-screen clamping prevents escaping past virtual display right seam (1466) or below Dock (90).
        let virtualVisible = [ViewerWindowRect(x: 0, y: 90, width: 1466, height: 812)]
        let rescuedFromSeam = constrainWindowFrameToActiveVisibleScreens(
            proposedX: 1350,
            proposedY: 22,
            proposedW: 363,
            proposedH: 804,
            activeVisibleScreens: virtualVisible,
            strictBounds: true
        )
        XCTAssertEqual(rescuedFromSeam.x, 1103, accuracy: 0.5)
        XCTAssertEqual(rescuedFromSeam.y, 90, accuracy: 0.5)
        XCTAssertLessThanOrEqual(rescuedFromSeam.x + rescuedFromSeam.width, 1466)
        XCTAssertLessThanOrEqual(rescuedFromSeam.y + rescuedFromSeam.height, 902)

        // Non-strict multi-monitor dragging preserves cross-monitor movement while rescuing fully off-screen frames.
        let dualScreens = [
            ViewerWindowRect(x: 0, y: 90, width: 1466, height: 812),
            ViewerWindowRect(x: 1466, y: -148, width: 1920, height: 1080),
        ]
        let crossSeam = constrainWindowFrameToActiveVisibleScreens(
            proposedX: 1350,
            proposedY: 120,
            proposedW: 363,
            proposedH: 700,
            activeVisibleScreens: dualScreens,
            strictBounds: false
        )
        XCTAssertEqual(crossSeam.x, 1350, accuracy: 0.5)

        let offScreen = constrainWindowFrameToActiveVisibleScreens(
            proposedX: 4000,
            proposedY: -2000,
            proposedW: 363,
            proposedH: 700,
            activeVisibleScreens: dualScreens,
            strictBounds: false
        )
        XCTAssertLessThanOrEqual(offScreen.x + offScreen.width, 3386)
        XCTAssertGreaterThanOrEqual(offScreen.y, -148)
    }

    func testAndroidLeftDragBoundsFilterClipsBorderExitAndDropsStallMoves() {
        let phoneFit = AspectFitRect(x: 480, y: 0, width: 320, height: 720)
        XCTAssertTrue(isClientPointInsideFitRect(clientX: 480, clientY: 0, fit: phoneFit))
        XCTAssertTrue(isClientPointInsideFitRect(clientX: 799.5, clientY: 719.5, fit: phoneFit))
        XCTAssertFalse(isClientPointInsideFitRect(clientX: 479.9, clientY: 360, fit: phoneFit))
        XCTAssertFalse(isClientPointInsideFitRect(clientX: 800, clientY: 360, fit: phoneFit))

        var filter = AndroidLeftDragBoundsFilter()
        let startCoords = mapClientPointToStreamCoords(
            clientX: 720,
            clientY: 360,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        filter.onLeftButtonDown(clientX: 720, clientY: 360, fit: phoneFit, mappedX: startCoords.x, mappedY: startCoords.y)
        XCTAssertTrue(filter.isActive)
        XCTAssertFalse(filter.hasExited)

        let resMove = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 780,
            clientY: 380,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resMove.action, .none)

        // Exiting past right edge immediately emits boundary Up and avoids dw-1 stall.
        let resRightExit = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 820,
            clientY: 400,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resRightExit.action, .emitBoundaryUp)
        XCTAssertEqual(resRightExit.streamX, 1079)
        XCTAssertTrue(resRightExit.streamY >= 1298 && resRightExit.streamY <= 1302)
        XCTAssertFalse(filter.isActive)
        XCTAssertTrue(filter.hasExited)

        let resWall = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 920,
            clientY: 440,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resWall.action, .dropAfterExit)

        let resLateUp = filter.onLeftButtonUp()
        XCTAssertEqual(resLateUp.action, .dropAfterExit)
        XCTAssertFalse(filter.isActive)
        XCTAssertFalse(filter.hasExited)

        // Left exit clips cleanly, and hover resets exited state if released externally.
        let leftStart = mapClientPointToStreamCoords(
            clientX: 510,
            clientY: 360,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        filter.onLeftButtonDown(clientX: 510, clientY: 360, fit: phoneFit, mappedX: leftStart.x, mappedY: leftStart.y)
        let resLeftExit = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 450,
            clientY: 360,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resLeftExit.action, .emitBoundaryUp)
        XCTAssertEqual(resLeftExit.streamX, 0)
        let resHoverReset = filter.onMouseMove(
            leftButtonDown: false,
            clientX: 440,
            clientY: 360,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resHoverReset.action, .none)
        XCTAssertFalse(filter.hasExited)
        XCTAssertFalse(filter.isActive)

        // Top and bottom exits clip cleanly.
        let topStart = mapClientPointToStreamCoords(
            clientX: 640,
            clientY: 25,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        filter.onLeftButtonDown(clientX: 640, clientY: 25, fit: phoneFit, mappedX: topStart.x, mappedY: topStart.y)
        let resTopExit = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 640,
            clientY: -10,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resTopExit.action, .emitBoundaryUp)
        XCTAssertEqual(resTopExit.streamY, 0)
        _ = filter.onLeftButtonUp()

        let botStart = mapClientPointToStreamCoords(
            clientX: 640,
            clientY: 700,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        filter.onLeftButtonDown(clientX: 640, clientY: 700, fit: phoneFit, mappedX: botStart.x, mappedY: botStart.y)
        let resBotExit = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 640,
            clientY: 750,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resBotExit.action, .emitBoundaryUp)
        XCTAssertEqual(resBotExit.streamY, 2399)
        _ = filter.onLeftButtonUp()

        // Dragging inside the letterbox margin outside fit does not emit boundary up.
        let letterboxCoords = mapClientPointToStreamCoords(
            clientX: 100,
            clientY: 360,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        filter.onLeftButtonDown(clientX: 100, clientY: 360, fit: phoneFit, mappedX: letterboxCoords.x, mappedY: letterboxCoords.y)
        XCTAssertFalse(filter.isActive)
        let resLetterbox = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 40,
            clientY: 360,
            fit: phoneFit,
            streamWidth: 1080,
            streamHeight: 2400
        )
        XCTAssertEqual(resLetterbox.action, .none)
    }

    func testComputeRemoteImeFirstRectAvoidsAndroidInputBoxAndSupportsClickFallback() {
        // Android caret reports top-down topY=1310, h=68 inside 724x1552 stream rendered into 362x776 view (0.5x).
        // Input box occupies top-down [655..689], i.e., AppKit bottom-up [87..121].
        let androidRect = computeRemoteImeFirstRect(
            RemoteImeRectParams(
                isHostAndroid: true,
                caretValid: true,
                caretX: 60,
                caretY: 1310,
                caretHeight: 68,
                hasClickAnchor: false,
                clickAnchorX: 0,
                clickAnchorY: 0,
                containerWidth: 362,
                containerHeight: 776,
                streamWidth: 724,
                streamHeight: 1552
            )
        )
        // Avoidance rect must strictly enclose AppKit [87..121] with vertical padding so candidates go above (>121) or below (<87).
        XCTAssertLessThan(androidRect.y, 87.0)
        XCTAssertGreaterThan(androidRect.y + androidRect.height, 121.0)

        // Restricted Android app without valid caret falls back to the user's click anchor instead of view center.
        let clickFallback = computeRemoteImeFirstRect(
            RemoteImeRectParams(
                isHostAndroid: true,
                caretValid: false,
                caretX: 0,
                caretY: 0,
                caretHeight: 0,
                hasClickAnchor: true,
                clickAnchorX: 120,
                clickAnchorY: 1350,
                containerWidth: 362,
                containerHeight: 776,
                streamWidth: 724,
                streamHeight: 1552
            )
        )
        XCTAssertLessThan(clickFallback.x, 100.0)
        XCTAssertLessThan(clickFallback.y, 100.0)
        XCTAssertGreaterThan(clickFallback.height, 40.0)

        // Desktop caret continues treating caretY as bottom edge in top-down coords.
        let desktopRect = computeRemoteImeFirstRect(
            RemoteImeRectParams(
                isHostAndroid: false,
                caretValid: true,
                caretX: 400,
                caretY: 200,
                caretHeight: 24,
                hasClickAnchor: false,
                clickAnchorX: 0,
                clickAnchorY: 0,
                containerWidth: 1920,
                containerHeight: 1080,
                streamWidth: 1920,
                streamHeight: 1080
            )
        )
        XCTAssertEqual(desktopRect.y, 1080.0 - 200.0, accuracy: 1.0)
        XCTAssertEqual(desktopRect.height, 24.0, accuracy: 0.5)
    }

    func testAndroidInBoundsVerticalFastSwipeSuppressesTailLiftRecoil() {
        let fit = AspectFitRect(x: 0, y: 0, width: 362, height: 776)
        var filter = AndroidLeftDragBoundsFilter()
        let startCoords = mapClientPointToStreamCoords(
            clientX: 180,
            clientY: 120,
            fit: fit,
            streamWidth: 724,
            streamHeight: 1552
        )
        filter.onLeftButtonDown(
            clientX: 180,
            clientY: 120,
            fit: fit,
            mappedX: startCoords.x,
            mappedY: startCoords.y,
            timestampMs: 1000
        )

        // Rapid downward swipe completely inside screen bounds (~3.8 stream px/ms).
        XCTAssertEqual(
            filter.onMouseMove(leftButtonDown: true, clientX: 180, clientY: 220, fit: fit, streamWidth: 724, streamHeight: 1552, timestampMs: 1020).action,
            .none
        )
        XCTAssertEqual(
            filter.onMouseMove(leftButtonDown: true, clientX: 180, clientY: 360, fit: fit, streamWidth: 724, streamHeight: 1552, timestampMs: 1040).action,
            .none
        )
        XCTAssertEqual(
            filter.onMouseMove(leftButtonDown: true, clientX: 180, clientY: 500, fit: fit, streamWidth: 724, streamHeight: 1552, timestampMs: 1060).action,
            .none
        )
        let peakY = filter.lastStreamY

        // Mouse/trackpad mechanical click release nudges 3pt (6 stream px) upward and pauses slightly.
        let recoilMove = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 180,
            clientY: 497,
            fit: fit,
            streamWidth: 724,
            streamHeight: 1552,
            timestampMs: 1082
        )
        XCTAssertEqual(recoilMove.action, .suppressMove)

        let microCrawl = filter.onMouseMove(
            leftButtonDown: true,
            clientX: 180,
            clientY: 501,
            fit: fit,
            streamWidth: 724,
            streamHeight: 1552,
            timestampMs: 1090
        )
        XCTAssertEqual(microCrawl.action, .suppressMove)

        let recoiledCoords = mapClientPointToStreamCoords(
            clientX: 180,
            clientY: 496,
            fit: fit,
            streamWidth: 724,
            streamHeight: 1552
        )
        let upRes = filter.onLeftButtonUp(
            releaseX: recoiledCoords.x,
            releaseY: recoiledCoords.y,
            timestampMs: 1095
        )
        XCTAssertEqual(upRes.action, .overrideUp)
        XCTAssertEqual(upRes.streamY, peakY)

        // Sustained intentional reversal (> 18 stream px) passes through immediately.
        filter.onLeftButtonDown(clientX: 180, clientY: 120, fit: fit, mappedX: startCoords.x, mappedY: startCoords.y, timestampMs: 2000)
        _ = filter.onMouseMove(leftButtonDown: true, clientX: 180, clientY: 360, fit: fit, streamWidth: 724, streamHeight: 1552, timestampMs: 2025)
        let realReverse = filter.onMouseMove(leftButtonDown: true, clientX: 180, clientY: 320, fit: fit, streamWidth: 724, streamHeight: 1552, timestampMs: 2045)
        XCTAssertEqual(realReverse.action, .none)
    }

    func testDockedOutsidePanelBackdropDismissesMainWindowClicks() {
        let drawerRect = ViewerWindowRect(x: 0, y: 0, width: 380, height: 500)
        // Docked outside (Android portrait): clicking inside main window at coordinates that numerically overlap
        // drawer's own bounds must still dismiss because the drawer lives in a separate external NSPanel.
        XCTAssertTrue(
            hudShouldDismissPanelBackdropClick(
                isDrawerHidden: false,
                isDockedOutside: true,
                sameWindow: false,
                drawerBounds: drawerRect,
                localX: 160,
                localY: 240
            )
        )
        // In-overlay drawer: clicks inside drawer bounds do not dismiss, clicks outside dismiss.
        XCTAssertFalse(
            hudShouldDismissPanelBackdropClick(
                isDrawerHidden: false,
                isDockedOutside: false,
                sameWindow: true,
                drawerBounds: drawerRect,
                localX: 160,
                localY: 240
            )
        )
        XCTAssertTrue(
            hudShouldDismissPanelBackdropClick(
                isDrawerHidden: false,
                isDockedOutside: false,
                sameWindow: true,
                drawerBounds: drawerRect,
                localX: -40,
                localY: 240
            )
        )
    }

    func testAndroidImeSwitchButtonProtocolAndDockGeometry() {
        XCTAssertEqual(SpecialAction.androidSwitchIme, 14)

        let imeOnlyData = Data([DirectStreamCaretFlags.imeShown, 0, 0, 0, 0, 0, 0])
        let imeOnly = ViewerWireCodec.parseCaretPos(imeOnlyData)
        XCTAssertNotNil(imeOnly)
        XCTAssertFalse(imeOnly?.valid ?? true)
        XCTAssertTrue(imeOnly?.imeShown ?? false)

        let bothData = Data([
            DirectStreamCaretFlags.valid | DirectStreamCaretFlags.imeShown,
            0x00, 0x78,
            0x01, 0x2C,
            0x00, 0x20,
        ])
        let both = ViewerWireCodec.parseCaretPos(bothData)
        XCTAssertEqual(both?.valid, true)
        XCTAssertEqual(both?.imeShown, true)
        XCTAssertEqual(both?.x, 120)
        XCTAssertEqual(both?.y, 300)
        XCTAssertEqual(both?.height, 32)

        let topBelow = hudComputeRightImeSwitchButtonTopOffset(
            containerHeight: 900,
            capsuleTop: 430,
            capsuleHeight: 40
        )
        XCTAssertEqual(topBelow, 478, accuracy: 0.001)

        let topFlippedAbove = hudComputeRightImeSwitchButtonTopOffset(
            containerHeight: 900,
            capsuleTop: 852,
            capsuleHeight: 40
        )
        XCTAssertEqual(topFlippedAbove, 804, accuracy: 0.001)
    }

    func testImeCompositionPillPlacementAboveInputOrCandidateBar() {
        // Case 1: Space below input box (>= 46pt) lets macOS candidate bar sit below input box,
        // so preedit pill goes cleanly just above input box.
        let pillAboveInput = hudComputeImeCompositionPillRect(
            ImeCompositionPillFrameParams(
                textWidth: 110,
                containerWidth: 448,
                containerHeight: 960,
                avoidRectAppKit: ViewerWindowRect(x: 40, y: 80, width: 2, height: 50)
            )
        )
        XCTAssertGreaterThanOrEqual(pillAboveInput.width, 136)
        XCTAssertEqual(pillAboveInput.height, 32, accuracy: 0.001)
        let inputTopY = 960.0 - (80.0 + 50.0)
        XCTAssertEqual(pillAboveInput.y + pillAboveInput.height, inputTopY - 6.0, accuracy: 0.001)

        // Case 2: Input box docked at very bottom (< 46pt below): macOS candidate bar sits above input box,
        // so preedit pill stacks above the candidate bar.
        let pillAboveCandidate = hudComputeImeCompositionPillRect(
            ImeCompositionPillFrameParams(
                textWidth: 110,
                containerWidth: 448,
                containerHeight: 960,
                avoidRectAppKit: ViewerWindowRect(x: 40, y: 12, width: 2, height: 48)
            )
        )
        let bottomInputTopY = 960.0 - (12.0 + 48.0)
        XCTAssertLessThan(pillAboveCandidate.y + pillAboveCandidate.height, bottomInputTopY - 40.0)
    }

    func testVideoEncoderProtocolAndConfigParity() {
        let cpuPayload = StreamProtocol.encodeSetVideoEncoder(encoderPref: "SW")
        XCTAssertEqual(String(data: cpuPayload, encoding: .utf8), #"{"encoder":"cpu"}"#)

        let intelPayload = StreamProtocol.encodeSetVideoEncoder(encoderPref: "intel")
        XCTAssertEqual(String(data: intelPayload, encoding: .utf8), #"{"encoder":"gpu:intel"}"#)

        let vaapiPayload = StreamProtocol.encodeSetVideoEncoder(encoderPref: "vaapi")
        XCTAssertEqual(String(data: vaapiPayload, encoding: .utf8), #"{"encoder":"gpu:vaapi"}"#)

        var linuxCfg = ViewerConfig()
        linuxCfg.hostOs = "linux"
        XCTAssertTrue(linuxCfg.supportsHostVideoEncoderSelection)
        var macCfg = ViewerConfig()
        macCfg.hostOs = "darwin"
        XCTAssertFalse(macCfg.supportsHostVideoEncoderSelection)
        var androidCfg = ViewerConfig()
        androidCfg.hostOs = "android"
        XCTAssertFalse(androidCfg.supportsHostVideoEncoderSelection)

        let rawList = Data("""
        {"preferredEncoder":"gpu:intel","activeEncoder":"gpu:intel","activeEncoderName":"Intel Quick Sync","activeCodec":"HEVC","activeIsHardware":true,"cpuAvailable":true,"hardwareEncoders":[{"id":"gpu:nvidia","vendor":"nvidia","adapterName":"NVIDIA GeForce GTX 1070","supportsHevc":true,"supportsH264":true},{"id":"gpu:intel","vendor":"intel","adapterName":"Intel(R) HD Graphics 630","supportsHevc":true,"supportsH264":true}]}
        """.utf8)
        let parsed = StreamProtocol.parseEncoderList(rawList)
        XCTAssertNotNil(parsed)
        XCTAssertEqual(parsed?.preferredEncoder, "gpu:intel")
        XCTAssertEqual(parsed?.activeCodec, "HEVC")
        XCTAssertEqual(parsed?.hardwareEncoders.count, 2)

        let zeroCaps = HostVideoEncoderCapabilities(supported: true, detected: true, cpuAvailable: true, hardwareEncoders: [])
        let (zeroOpts, zeroSel) = buildVideoEncoderOptions(caps: zeroCaps, selectedEncoder: "")
        XCTAssertEqual(zeroOpts.count, 2)
        XCTAssertFalse(zeroOpts[0].enabled)
        XCTAssertEqual(zeroSel, "cpu")

        let initJSON = Data("""
        {"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","hostOs":"windows","sessionProtocol":"DIRECT_STREAM","videoEncoder":"gpu:nvidia","hostVideoEncoders":{"supported":true,"detected":true,"cpuAvailable":true,"hardwareEncoders":[{"id":"gpu:nvidia","vendor":"nvidia","adapterName":"NVIDIA GeForce GTX 1070"}]}}
        """.utf8)
        let decodedCfg = try? JSONDecoder().decode(ViewerConfig.self, from: initJSON)
        XCTAssertEqual(decodedCfg?.videoEncoder, "gpu:nvidia")
        XCTAssertEqual(decodedCfg?.hostVideoEncoders.detected, true)
        XCTAssertEqual(decodedCfg?.hostVideoEncoders.hardwareEncoders.count, 1)

        if case let .streamConfig(sc)? = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"stream_config","videoEncoder":"QSV"}"#) {
            XCTAssertEqual(sc.videoEncoder, "gpu:intel")
        } else {
            XCTFail("Expected streamConfig message")
        }
    }

    func testAndroidBottomNavProtocolAndGeometry() {
        let initJSON = Data("""
        {"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","hostOs":"android","sessionProtocol":"DIRECT_STREAM","androidBottomNav":true}
        """.utf8)
        let decoded = try? JSONDecoder().decode(ViewerConfig.self, from: initJSON)
        XCTAssertEqual(decoded?.androidBottomNav, true)

        var nonAndroid = ViewerConfig()
        nonAndroid.hostOs = "windows"
        nonAndroid.androidBottomNav = true
        nonAndroid.applyInitDefaultsIfNeeded()
        XCTAssertFalse(nonAndroid.androidBottomNav)

        if case let .streamConfig(sc)? = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"stream_config","androidBottomNav":true}"#) {
            XCTAssertEqual(sc.androidBottomNav, true)
        } else {
            XCTFail("Expected streamConfig message")
        }

        XCTAssertEqual(hudResolveAndroidBottomNavTabIndex(x: 10, barWidth: 360), 0)
        XCTAssertEqual(hudResolveAndroidBottomNavTabIndex(x: 180, barWidth: 360), 1)
        XCTAssertEqual(hudResolveAndroidBottomNavTabIndex(x: 350, barWidth: 360), 2)
        XCTAssertEqual(hudAndroidBottomNavActionForTab(0), SpecialAction.androidRecents)
        XCTAssertEqual(hudAndroidBottomNavActionForTab(1), SpecialAction.androidHome)
        XCTAssertEqual(hudAndroidBottomNavActionForTab(2), SpecialAction.androidBack)

        let fit = computeAspectFitRect(containerWidth: 500, containerHeight: 960, streamWidth: 1080, streamHeight: 2160)
        let bar = hudComputeAndroidBottomNavRect(fitRectTopDown: fit, navHeight: hudAndroidBottomNavBarHeight)
        XCTAssertEqual(bar.x, fit.x)
        XCTAssertEqual(bar.y, fit.y + fit.height)
        XCTAssertEqual(bar.width, fit.width)
        XCTAssertEqual(bar.height, 40.0)

        let startPt = hudComputeAndroidBottomNavCanvasSwipePoint(
            isStart: true, downX: 180, downY: 20, currentX: 180, currentY: 20, canvasWidth: 360, canvasHeight: 720
        )
        XCTAssertEqual(startPt.x, 180)
        XCTAssertEqual(startPt.y, 719)
        let dragPt = hudComputeAndroidBottomNavCanvasSwipePoint(
            isStart: false, downX: 180, downY: 20, currentX: 182, currentY: -40, canvasWidth: 360, canvasHeight: 720
        )
        XCTAssertEqual(dragPt.x, 182)
        XCTAssertEqual(dragPt.y, 659)

        XCTAssertNotNil(HudVectorIcons.resolvedPath(for: .androidNavRecents))
        XCTAssertNotNil(HudVectorIcons.resolvedPath(for: .androidNavHome))
        XCTAssertNotNil(HudVectorIcons.resolvedPath(for: .androidNavBack))
    }

    func testPhysicalDisplayFollowWindowAndLinuxRotationHelpers() {
        // Legacy JSON without followWindow decodes as false and omits followWindow on re-encode.
        let legacyData = Data(#"{"width":1920,"height":1080,"scalePercent":125}"#.utf8)
        let legacyOv = try? JSONDecoder().decode(ViewerDisplayOverrideConfig.self, from: legacyData)
        XCTAssertEqual(legacyOv, ViewerDisplayOverrideConfig(width: 1920, height: 1080, scalePercent: 125, followWindow: false))
        if let encodedLegacy = try? JSONEncoder().encode(legacyOv),
           let text = String(data: encodedLegacy, encoding: .utf8) {
            XCTAssertFalse(text.contains("followWindow"))
        } else {
            XCTFail("Failed to encode legacy override")
        }

        // followWindow override stays non-empty, zeroes fixed dimensions on normalize, and encodes followWindow:true.
        let followRaw = ViewerDisplayOverrideConfig(width: 2560, height: 1440, scalePercent: 150, followWindow: true)
        XCTAssertFalse(followRaw.isEmpty)
        let followNorm = followRaw.normalized()
        XCTAssertEqual(followNorm, ViewerDisplayOverrideConfig(width: 0, height: 0, scalePercent: 150, followWindow: true))
        XCTAssertFalse(followNorm.isEmpty)
        if let encodedFollow = try? JSONEncoder().encode(followNorm),
           let text = String(data: encodedFollow, encoding: .utf8) {
            XCTAssertTrue(text.contains("\"followWindow\":true"))
        } else {
            XCTFail("Failed to encode followWindow override")
        }

        // ViewerConfig host OS helpers & setDisplayOverride followWindow behavior.
        var linuxCfg = ViewerConfig()
        linuxCfg.hostOs = "Linux"
        XCTAssertTrue(linuxCfg.isHostLinux)
        XCTAssertFalse(linuxCfg.isHostWindows)
        XCTAssertFalse(linuxCfg.isHostDarwin)
        XCTAssertFalse(linuxCfg.isHostAndroid)
        XCTAssertTrue(linuxCfg.supportsStreamMicrophone)
        var macMicCfg = ViewerConfig()
        macMicCfg.hostOs = "darwin"
        XCTAssertTrue(macMicCfg.supportsStreamMicrophone)
        var androidMicCfg = ViewerConfig()
        androidMicCfg.hostOs = "android"
        XCTAssertFalse(androidMicCfg.supportsStreamMicrophone)
        XCTAssertTrue(MicrophoneState.streaming.hint(isLinuxHost: true).contains("LDQ Remote Microphone"))
        XCTAssertTrue(MicrophoneState.streaming.hint(isLinuxHost: false, isMacHost: true).contains("LDQ Remote Microphone"))
        XCTAssertTrue(MicrophoneState.streaming.hint(isLinuxHost: false).contains("CABLE Output"))
        var linuxMicSession = MicrophoneSession()
        linuxMicSession.begin(codec: .pcm)
        _ = linuxMicSession.authorize(linuxMicSession.request, now: 100)
        linuxMicSession.acknowledge(Data([0, 0, 0, 1, 2]), now: 120, isLinuxHost: true)
        if case .failed(let msg) = linuxMicSession.state {
            XCTAssertTrue(msg.contains("PipeWire"))
        } else {
            XCTFail("Expected failed state on Linux NO_CABLE status")
        }
        var macMicSession = MicrophoneSession()
        macMicSession.begin(codec: .pcm)
        _ = macMicSession.authorize(macMicSession.request, now: 100)
        macMicSession.acknowledge(Data([0, 0, 0, 1, 2]), now: 120, isLinuxHost: false, isMacHost: true)
        if case .failed(let msg) = macMicSession.state {
            XCTAssertTrue(msg.contains("虚拟麦克风驱动"))
        } else {
            XCTFail("Expected failed state on macOS NO_CABLE status")
        }

        linuxCfg.setDisplayOverride("Wayland-1", width: 2048, height: 1152, scalePercent: 125, followWindow: true)
        XCTAssertEqual(
            linuxCfg.overrideForDisplay("Wayland-1"),
            ViewerDisplayOverrideConfig(width: 0, height: 0, scalePercent: 125, followWindow: true)
        )
        // Updating scale while preserving followWindow keeps followWindow active.
        let curOv = linuxCfg.overrideForDisplay("Wayland-1")
        linuxCfg.setDisplayOverride("Wayland-1", width: curOv.width, height: curOv.height, scalePercent: 150, followWindow: curOv.followWindow)
        XCTAssertEqual(
            linuxCfg.overrideForDisplay("Wayland-1"),
            ViewerDisplayOverrideConfig(width: 0, height: 0, scalePercent: 150, followWindow: true)
        )
        // Selecting vdd followWindow resets width/height to 0 and enables dynamicResolution.
        linuxCfg.width = 1920
        linuxCfg.height = 1080
        linuxCfg.dynamicResolution = false
        linuxCfg.setDisplayOverride("vdd", width: 1920, height: 1080, scalePercent: 100, followWindow: true)
        XCTAssertEqual(linuxCfg.width, 0)
        XCTAssertEqual(linuxCfg.height, 0)
        XCTAssertTrue(linuxCfg.dynamicResolution)

        // SelectDisplayMessage wire JSON omits followWindow when false and emits true when enabled.
        let fixedMsg = SelectDisplayMessage(displayId: "Wayland-1", width: 1920, height: 1080, scalePercent: 100)
        let fixedEncoded = StreamProtocol.encodeSelectDisplay(fixedMsg)
        XCTAssertFalse((String(data: fixedEncoded, encoding: .utf8) ?? "").contains("followWindow"))
        XCTAssertEqual(StreamProtocol.parseSelectDisplay(fixedEncoded)?.isFollowWindow, false)

        let followMsg = SelectDisplayMessage(displayId: "Wayland-1", width: 2048, height: 1152, scalePercent: 125, followWindow: true)
        let followEncoded = StreamProtocol.encodeSelectDisplay(followMsg)
        XCTAssertTrue((String(data: followEncoded, encoding: .utf8) ?? "").contains("\"followWindow\":true"))
        let decodedFollowMsg = StreamProtocol.parseSelectDisplay(followEncoded)
        XCTAssertEqual(decodedFollowMsg?.isFollowWindow, true)
        XCTAssertEqual(decodedFollowMsg?.width, 2048)
        XCTAssertEqual(decodedFollowMsg?.height, 1152)

        // Physical followWindow unlocks aspect ratio even if stale fixed configWidth/Height exist.
        XCTAssertNil(resolveLockedWindowAspectSize(
            configWidth: 1920, configHeight: 1080,
            streamWidth: 2048, streamHeight: 1152,
            hasVideoInfo: true, isAdaptingResolution: false,
            lockToStreamAspectWhenDynamic: false,
            physicalDisplayFollowWindow: true,
            physicalDisplayLocked: false
        ))
        let physLockedAspect = resolveLockedWindowAspectSize(
            configWidth: 0, configHeight: 0,
            streamWidth: 1080, streamHeight: 1920,
            hasVideoInfo: true, isAdaptingResolution: false,
            lockToStreamAspectWhenDynamic: false,
            physicalDisplayFollowWindow: false,
            physicalDisplayLocked: true
        )
        XCTAssertEqual(physLockedAspect?.width, 1080)
        XCTAssertEqual(physLockedAspect?.height, 1920)

        // Rotation & aspect fitting helpers match Windows stream_protocol.hpp semantics.
        let toPortrait = computeRotatedStreamDimensions(currentWidth: 1920, currentHeight: 1080, wantPortrait: true)
        XCTAssertEqual(toPortrait.width, 1080)
        XCTAssertEqual(toPortrait.height, 1920)
        let toLandscape = computeRotatedStreamDimensions(currentWidth: 1080, currentHeight: 1920, wantPortrait: false)
        XCTAssertEqual(toLandscape.width, 1920)
        XCTAssertEqual(toLandscape.height, 1080)
        let fitted = fitClientSizeToAspectInBounds(
            desiredWidth: 3840, desiredHeight: 2160,
            aspectWidth: 3840, aspectHeight: 2160,
            maxWidth: 1800, maxHeight: 1000
        )
        XCTAssertEqual(fitted.width, 1777)
        XCTAssertEqual(fitted.height, 1000)

        // VIDEO_INFO_FLAG_DISCRETE_RESOLUTION (0x02) round-trip + tight aspect snap eliminates small black bars.
        let discretePayload = StreamProtocol.encodeVideoInfo(
            captureW: 1440, captureH: 900,
            streamW: 1440, streamH: 900,
            fps: 60, isHEVC: false,
            discreteResolution: true,
            cursorRefHeightPx: 24, hostScalePercent: 125
        )
        let parsedDiscrete = ViewerWireCodec.parseVideoInfo(discretePayload)
        XCTAssertEqual(parsedDiscrete?.discreteResolution, true)
        XCTAssertEqual(parsedDiscrete?.isHevc, false)
        XCTAssertEqual(parsedDiscrete?.streamWidth, 1440)
        XCTAssertEqual(parsedDiscrete?.streamHeight, 900)

        let tightSnap = snapWindowedFrameToFixedAspect(
            currentX: 200, currentY: 120, currentW: 1096, currentH: 756,
            chromeW: 0, chromeH: 28,
            aspectW: 1440, aspectH: 900,
            visibleMinX: 0, visibleMinY: 90, visibleW: 1770, visibleH: 940,
            aspectToleranceRatio: 0.002
        )
        XCTAssertNotNil(tightSnap)
        if let s = tightSnap {
            XCTAssertEqual(s.width / (s.height - 28.0), 1440.0 / 900.0, accuracy: 0.003)
        }
    }

    func testHudHeroTileOrderHelpers() {
        let parsed = hudParseHeroTileOrder(" rotate , unknown , audio , rotate , , disconnect ")
        XCTAssertEqual(parsed, ["rotate", "unknown", "audio", "disconnect"])
        XCTAssertEqual(hudFormatHeroTileOrder(["rotate", "rotate", "audio"]), "rotate,audio")

        let merged = hudMergeHeroTileOrder(parsed)
        XCTAssertEqual(merged.count, kHudDefaultHeroTileOrder.count)
        XCTAssertEqual(Array(merged.prefix(3)), ["rotate", "audio", "disconnect"])

        let swapped = hudReorderHeroFullOrderByVisibleSwap(
            fullOrder: kHudDefaultHeroTileOrder,
            movingKey: "floating",
            targetKey: "fullscreen"
        )
        XCTAssertEqual(swapped.prefix(3), ["disconnect", "floating", "fullscreen"])

        XCTAssertEqual(
            hudComputeHeroTileSwapTargetIndex(currentIndex: 1, tileWidth: 74, spacing: 6, dragOffsetX: 30, itemCount: 6),
            1
        )
        XCTAssertEqual(
            hudComputeHeroTileSwapTargetIndex(currentIndex: 1, tileWidth: 74, spacing: 6, dragOffsetX: 45, itemCount: 6),
            2
        )
        XCTAssertEqual(hudComputeHeroTileAutoScrollDelta(pointerX: 150, viewportLeft: 0, viewportRight: 300), 0)
        XCTAssertLessThan(hudComputeHeroTileAutoScrollDelta(pointerX: 10, viewportLeft: 0, viewportRight: 300), 0)
        XCTAssertGreaterThan(hudComputeHeroTileAutoScrollDelta(pointerX: 295, viewportLeft: 0, viewportRight: 300), 0)

        // Remote pixel-unit vertical wheel events (hasPreciseScrollingDeltas == true) must still scroll horizontally.
        XCTAssertEqual(
            hudResolveHorizontalTileScrollDelta(scrollingDeltaX: 0, scrollingDeltaY: -36, hasPreciseScrollingDeltas: true),
            36
        )
        XCTAssertEqual(
            hudResolveHorizontalTileScrollDelta(scrollingDeltaX: 0, scrollingDeltaY: 36, hasPreciseScrollingDeltas: true),
            -36
        )
        XCTAssertEqual(
            hudResolveHorizontalTileScrollDelta(scrollingDeltaX: 12, scrollingDeltaY: -4, hasPreciseScrollingDeltas: true),
            -12
        )
        XCTAssertEqual(
            hudResolveHorizontalTileScrollDelta(scrollingDeltaX: 0, scrollingDeltaY: -1, hasPreciseScrollingDeltas: false),
            24
        )
    }
}

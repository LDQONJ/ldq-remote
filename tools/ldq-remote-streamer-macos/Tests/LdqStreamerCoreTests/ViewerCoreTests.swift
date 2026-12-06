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

        // Scroll & Button encoding
        let btn = ViewerWireCodec.encodeMouseButton(button: 2, isDown: true, x: 100, y: 200)
        XCTAssertEqual(btn, Data([2, 1, 0, 100, 0, 200]))
        let scroll = ViewerWireCodec.encodeMouseScroll(dx: -120, dy: 120)
        XCTAssertEqual(readSigned16BE(scroll, offset: 0), -120)
        XCTAssertEqual(readSigned16BE(scroll, offset: 2), 120)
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
        XCTAssertEqual(opts.config.portForwards?.count, 1)

        let statsLine = """
        {"cmd":"stats","connected":true,"modeLabel":"UDP P2P","activeRoute":"p2p","activeAddr":"1.2.3.4:5","rttMs":12.5,"minRttMs":10,"jitterMs":1.2,"lossPct":0.1,"rxBytesPerSec":1250000,"txBytesPerSec":64000,"totalRxBytes":10485760,"totalTxBytes":2048,"startedAtMs":1000,"routes":[{"kind":"p2p","label":"UDP直连","addr":"1.2.3.4:5","reachable":true,"rttMs":12.5,"lossPct":0,"current":true}],"portForwards":[],"portForwardStatuses":[]}
        """
        let msg = ViewerControlCodec.parseInboundJSONLine(statsLine)
        guard case let .stats(telemetry, _, _) = msg else {
            return XCTFail("Expected stats message")
        }
        XCTAssertTrue(telemetry.connected)
        XCTAssertEqual(telemetry.modeLabel, "UDP P2P")
        XCTAssertEqual(telemetry.routes.count, 1)

        let endedMsg = ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"session_ended","reason":"taken_over","by":"MBP"}"#)
        XCTAssertEqual(endedMsg, .sessionEnded(reason: "taken_over", by: "MBP", message: ""))
        XCTAssertEqual(ViewerControlCodec.parseInboundJSONLine(#"{"cmd":"focus"}"#), .focus)
        XCTAssertEqual(
            ViewerWireCodec.formatSessionEndedMessage(reason: "taken_over", by: "MBP"),
            "当前远控已被 MBP 接管"
        )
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

        // Floating window edge dock
        let leftSnap = decideFloatingReleaseTarget(
            currentX: 5,
            currentY: 500,
            winW: 360,
            winH: 202,
            workMinX: 0,
            workMinY: 0,
            workW: 1920,
            workH: 1080
        )
        XCTAssertEqual(leftSnap.dockEdge, .left)
        XCTAssertEqual(leftSnap.targetX, -330)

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
            "P2P",
            "串流 HEVC",
            "120 fps",
            "12.0 Mbps",
            "128 ms",
            "2.4 ms jit.",
            "12.3% loss",
            "2560x1440",
            "Wi-Fi",
            "热键拦截已暂停 · 点击画面 / 再聚焦 / Ctrl+Option 恢复",
            "正在适配分辨率，画面将短暂刷新...",
        ])
        XCTAssertTrue(lines[5].isAlert)
        XCTAssertTrue(lines[7].isAlert)
        XCTAssertTrue(lines[10].isAlert)
        XCTAssertTrue(lines[11].isWarning)

        // Relay mode detection & quick transport switch
        tm.activeRoute = "relay-v4"
        tm.modeLabel = "中继 (自动)"
        tm.routes[0].current = true
        tm.routes[2].current = false
        XCTAssertEqual(hudResolveTransportModeLabel(cfg: cfg, telemetry: tm), "Relay (Auto)")
        let quick = hudResolveQuickTransportSwitch(cfg: cfg, telemetry: tm)
        XCTAssertTrue(quick.available)
        XCTAssertEqual(quick.label, "切回 P2P")
        XCTAssertEqual(quick.targetKind, "lan-v4")

        let sorted = hudSortRoutesForDisplay(tm.routes)
        XCTAssertEqual(sorted.map(\.kind), ["lan-v4", "p2p-v4", "relay-v4"])
        XCTAssertEqual(hudFormatRouteAddrForDisplay("[2409:8a::1]:34890"), "2409:8a::1")
        XCTAssertEqual(hudFormatRouteNodeDisplay(tm.routes[0]), "上海节点")
        XCTAssertEqual(hudFormatBitrateSpaced(100), "100 B/s")
        XCTAssertEqual(hudFormatBitrateSpaced(125), "1.0 Kbps")

        // Anchored right panel top clamping
        let topMid = hudComputeAnchoredPanelTopOffset(containerHeight: 900, panelHeight: 500, capsuleHeight: 40, yFraction: 0.5)
        XCTAssertEqual(topMid, 200, accuracy: 1.0)
        let topBot = hudComputeAnchoredPanelTopOffset(containerHeight: 900, panelHeight: 500, capsuleHeight: 40, yFraction: 1.0)
        XCTAssertEqual(topBot, 390, accuracy: 1.0)
    }

    func testAllSharedSvgIconsParseToValidPaths() {
        for icon in HudIconId.allCases {
            switch icon {
            case .chevronLeft, .chevronRight, .chevronDown:
                continue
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
}

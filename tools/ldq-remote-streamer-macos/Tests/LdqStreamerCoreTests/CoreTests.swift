import XCTest
@testable import LdqStreamerCore

final class CoreTests: XCTestCase {
    func testPacketEncodingAndBigEndianHelpers() {
        let info = StreamProtocol.encodeVideoInfo(
            captureW: 2560,
            captureH: 1600,
            streamW: 1920,
            streamH: 1200,
            fps: 60,
            isHEVC: true
        )
        XCTAssertEqual(info.count, 10)
        XCTAssertEqual(readUInt16BE(info, offset: 0), 2560)
        XCTAssertEqual(readUInt16BE(info, offset: 2), 1600)
        XCTAssertEqual(readUInt16BE(info, offset: 4), 1920)
        XCTAssertEqual(readUInt16BE(info, offset: 6), 1200)
        XCTAssertEqual(info[8], 60)
        XCTAssertEqual(info[9], 1)

        let pkt = StreamProtocol.encodePacket(type: MsgType.videoInfo.rawValue, payload: info)
        XCTAssertEqual(pkt.count, 15)
        XCTAssertEqual(readUInt32BE(pkt, offset: 0), 11)
        XCTAssertEqual(pkt[4], MsgType.videoInfo.rawValue)
    }

    func testVideoFrameAndAudioEncodingLayouts() {
        let vf = StreamProtocol.encodeVideoFrame(
            isIDR: true,
            isHEVC: false,
            ptsUs: 0x0102030405060708,
            seq: 42,
            annexBData: Data([0x00, 0x00, 0x00, 0x01, 0x65])
        )
        XCTAssertEqual(vf.count, 18)
        XCTAssertEqual(vf[0], VideoFlags.idr)
        XCTAssertEqual(readUInt32BE(vf, offset: 9), 42)

        let ai = StreamProtocol.encodeAudioInfo(
            codec: AudioCodec.aac,
            sampleRate: 48_000,
            channels: 2,
            bitsPerSample: 16,
            codecConfig: Data([0x11, 0x90])
        )
        XCTAssertEqual(ai, Data([1, 0x00, 0x00, 0xBB, 0x80, 2, 16, 2, 0x11, 0x90]))

        let af = StreamProtocol.encodeAudioFrame(
            ptsUs: 123_456,
            seq: 7,
            discontinuity: true,
            data: Data([0xAA, 0xBB])
        )
        XCTAssertEqual(af.count, 15)
        XCTAssertEqual(readUInt32BE(af, offset: 8), 7)
        XCTAssertEqual(af[12], AudioFlags.discontinuity)
    }

    func testVideoConfigAndBitrateCapParsing() {
        var cfg = StreamSessionConfig()
        var payload = Data()
        writeUInt16BE(1921, into: &payload)
        writeUInt16BE(1081, into: &payload)
        payload.append(90)
        payload.append(25)
        payload.append(ConfigFlags.hevc | ConfigFlags.audioRedirect | ConfigFlags.cursorCache | ConfigFlags.lockOnDisconnect)

        let delta = cfg.applyVideoConfigPayload(payload)
        XCTAssertTrue(delta.reinitVideo)
        XCTAssertTrue(delta.bitrateChanged)
        XCTAssertTrue(delta.audioChanged)
        XCTAssertEqual(cfg.requestedWidth, 1920)
        XCTAssertEqual(cfg.requestedHeight, 1080)
        XCTAssertEqual(cfg.fps, 90)
        XCTAssertEqual(cfg.bitrateBps, 25_000_000)
        XCTAssertTrue(cfg.preferHEVC)
        XCTAssertTrue(cfg.redirectAudio)
        XCTAssertTrue(cfg.enableCursorCache)
        XCTAssertTrue(cfg.lockOnDisconnect)

        var capPayload = Data()
        writeUInt32BE(6_000_000, into: &capPayload)
        writeUInt16BE(12, into: &capPayload)
        let capRes = cfg.applyBitrateCapPayload(capPayload)
        XCTAssertTrue(capRes.changed)
        XCTAssertEqual(capRes.paceDelayMs, 12)
        XCTAssertEqual(cfg.effectiveBitrateBps, 6_000_000)
    }

    func testAuthHelpersAndUTF8Truncation() {
        XCTAssertEqual(AuthHelper.parseStdinAuthLine("AUTH abcdef123\r\n"), "abcdef123")
        XCTAssertNil(AuthHelper.parseStdinAuthLine("NOPE abc"))
        XCTAssertNil(AuthHelper.parseStdinAuthLine("AUTH   "))
        XCTAssertTrue(AuthHelper.constantTimeEquals(Data("secret".utf8), Data("secret".utf8)))
        XCTAssertFalse(AuthHelper.constantTimeEquals(Data("secret".utf8), Data("Secret".utf8)))

        let text = "你好世界🌍abc"
        let truncated = boundedUTF8Data(text, maxBytes: 8)
        XCTAssertLessThanOrEqual(truncated.count, 8)
        XCTAssertNotNil(String(data: truncated, encoding: .utf8))
    }

    func testAnnexBConverterForH264AndHEVC() {
        let sps = Data([0x67, 0x64, 0x00, 0x28])
        let pps = Data([0x68, 0xEB, 0xEF, 0x2C])
        let idrSlice = Data([0x65, 0x88, 0x84, 0x21])

        var avcc = Data()
        writeUInt32BE(UInt32(idrSlice.count), into: &avcc)
        avcc.append(idrSlice)

        let out = AnnexBConverter.convertLengthPrefixedNALUs(
            avcc,
            nalLengthFieldBytes: 4,
            parameterSets: [sps, pps],
            isIDR: true,
            isHEVC: false
        )
        var expected = Data([0x00, 0x00, 0x00, 0x01])
        expected.append(sps)
        expected.append(contentsOf: [0x00, 0x00, 0x00, 0x01])
        expected.append(pps)
        expected.append(contentsOf: [0x00, 0x00, 0x00, 0x01])
        expected.append(idrSlice)
        XCTAssertEqual(out, expected)

        // If AVCC already includes SPS before slice, avoid duplicating parameter sets.
        var avccWithSPS = Data()
        writeUInt32BE(UInt32(sps.count), into: &avccWithSPS)
        avccWithSPS.append(sps)
        writeUInt32BE(UInt32(idrSlice.count), into: &avccWithSPS)
        avccWithSPS.append(idrSlice)

        let outNoDup = AnnexBConverter.convertLengthPrefixedNALUs(
            avccWithSPS,
            nalLengthFieldBytes: 4,
            parameterSets: [sps, pps],
            isIDR: true,
            isHEVC: false
        )
        var expectedNoDup = Data([0x00, 0x00, 0x00, 0x01])
        expectedNoDup.append(sps)
        expectedNoDup.append(contentsOf: [0x00, 0x00, 0x00, 0x01])
        expectedNoDup.append(idrSlice)
        XCTAssertEqual(outNoDup, expectedNoDup)
    }

    func testKeymapAndDisplayMath() {
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x1E, extended: false), 0x00) // A
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x1D, extended: false, swapCmdCtrl: false), 0x3B) // LCtrl
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x1D, extended: false, swapCmdCtrl: true), 0x37) // LCtrl -> Command
        XCTAssertEqual(MacKeymap.windowsScancodeToMacKeyCode(code: 0x5B, extended: true, swapCmdCtrl: true), 0x3B) // LWin -> Ctrl

        // 16:10 Retina (3024x1964) capped to 1920x1080 bounding box keeps aspect ratio & even numbers.
        let fitted = DisplayMath.resolveStreamDimensions(
            displayPixelW: 3024,
            displayPixelH: 1964,
            requestedW: 1920,
            requestedH: 1080
        )
        XCTAssertEqual(fitted.width % 2, 0)
        XCTAssertEqual(fitted.height % 2, 0)
        XCTAssertLessThanOrEqual(fitted.width, 1920)
        XCTAssertLessThanOrEqual(fitted.height, 1080)
        XCTAssertGreaterThan(fitted.width, 1600)

        // Portrait 4K (2160x3840) keeps 1:1 native stream size under symmetric portrait bounds.
        let portrait4K = DisplayMath.resolveStreamDimensions(
            displayPixelW: 2160,
            displayPixelH: 3840,
            requestedW: 0,
            requestedH: 0
        )
        XCTAssertEqual(portrait4K.width, 2160)
        XCTAssertEqual(portrait4K.height, 3840)

        // Portrait 5K (2880x5120) scales down proportionally to fit 2400x3840 portrait cap.
        let portrait5K = DisplayMath.resolveStreamDimensions(
            displayPixelW: 2880,
            displayPixelH: 5120,
            requestedW: 0,
            requestedH: 0
        )
        XCTAssertEqual(portrait5K.width, 2160)
        XCTAssertEqual(portrait5K.height, 3840)

        // Landscape 5K (5120x2880) scales down proportionally to fit 3840x2400 landscape cap.
        let landscape5K = DisplayMath.resolveStreamDimensions(
            displayPixelW: 5120,
            displayPixelH: 2880,
            requestedW: 0,
            requestedH: 0
        )
        XCTAssertEqual(landscape5K.width, 3840)
        XCTAssertEqual(landscape5K.height, 2160)

        let pt = DisplayMath.mapStreamPointToDisplayPoint(
            x: 960,
            y: 540,
            streamW: 1920,
            streamH: 1080,
            displayOriginX: 0,
            displayOriginY: 0,
            displayWidthPts: 1440,
            displayHeightPts: 900
        )
        XCTAssertEqual(pt.x, 720, accuracy: 0.5)
        XCTAssertEqual(pt.y, 450, accuracy: 0.5)
    }

    func testParseTouchFrame() {
        XCTAssertNil(StreamProtocol.parseTouchFrame(Data()))
        XCTAssertNil(StreamProtocol.parseTouchFrame(Data([0])))
        XCTAssertNil(StreamProtocol.parseTouchFrame(Data([1, 0, 0, 0]))) // truncated

        var payload = Data([2])
        // Contact 0: id=3, phase=down(0), x=1280, y=720
        payload.append(3)
        payload.append(TouchPhase.down)
        writeUInt16BE(1280, into: &payload)
        writeUInt16BE(720, into: &payload)
        // Contact 1: id=4, phase=up(2), x=1400, y=800
        payload.append(4)
        payload.append(TouchPhase.up)
        writeUInt16BE(1400, into: &payload)
        writeUInt16BE(800, into: &payload)

        let contacts = StreamProtocol.parseTouchFrame(payload)
        XCTAssertEqual(contacts?.count, 2)
        XCTAssertEqual(contacts?[0], TouchContactEvent(id: 3, phase: TouchPhase.down, x: 1280, y: 720))
        XCTAssertEqual(contacts?[1], TouchContactEvent(id: 4, phase: TouchPhase.up, x: 1400, y: 800))

        // Caps contact count at 10 per protocol specification.
        var bigPayload = Data([12])
        for idx: UInt8 in 0..<12 {
            bigPayload.append(idx)
            bigPayload.append(TouchPhase.move)
            writeUInt16BE(UInt16(idx) * 10, into: &bigPayload)
            writeUInt16BE(UInt16(idx) * 20, into: &bigPayload)
        }
        let capped = StreamProtocol.parseTouchFrame(bigPayload)
        XCTAssertEqual(capped?.count, 10)
        XCTAssertEqual(capped?.last, TouchContactEvent(id: 9, phase: TouchPhase.move, x: 90, y: 180))
    }

    func testCursorPixelMetricsScalesHiDPI() {
        // 4K display (3840px) running @2x HiDPI (1920pt) scales 28x40 arrow to 56x80 pixels.
        let hi = DisplayMath.resolveCursorPixelMetrics(
            pointWidth: 28,
            pointHeight: 40,
            hotSpotX: 5,
            hotSpotY: 5,
            displayPixelW: 3840,
            displayBoundsWidthPts: 1920
        )
        XCTAssertEqual(hi.width, 56)
        XCTAssertEqual(hi.height, 80)
        XCTAssertEqual(hi.hotX, 10)
        XCTAssertEqual(hi.hotY, 10)

        // Large accessibility pointer is scaled down proportionally when exceeding maxDimension.
        let clamped = DisplayMath.resolveCursorPixelMetrics(
            pointWidth: 160,
            pointHeight: 200,
            hotSpotX: 20,
            hotSpotY: 20,
            displayPixelW: 3840,
            displayBoundsWidthPts: 1920,
            maxDimension: 255
        )
        XCTAssertEqual(clamped.height, 255)
        XCTAssertEqual(clamped.width, 204)
    }

    func testVirtualDisplayConfigParsingAndScaleResolution() {
        var cfg = StreamSessionConfig()
        var p1 = Data()
        writeUInt16BE(2560, into: &p1)
        writeUInt16BE(1600, into: &p1)
        p1.append(120)
        p1.append(20)
        p1.append(ConfigFlags.hevc | ConfigFlags.virtualDisplay | ConfigFlags.privacyScreen | ConfigFlags.blockHostInput)
        writeUInt16BE(150, into: &p1)
        p1.append(ExtendPlacement.left.rawValue)

        let d1 = cfg.applyVideoConfigPayload(p1)
        XCTAssertTrue(d1.reinitVideo)
        XCTAssertTrue(d1.inputBlockChanged)
        XCTAssertTrue(cfg.useVirtualDisplay)
        XCTAssertTrue(cfg.privacyScreen)
        XCTAssertFalse(cfg.extendDisplay)
        XCTAssertTrue(cfg.blockHostInput)
        XCTAssertEqual(cfg.streamScalePercent, 150)

        // Extend mode clears privacyScreen, lockOnDisconnect, and blockHostInput while forcing useVirtualDisplay.
        var p2 = Data()
        writeUInt16BE(1600, into: &p2)
        writeUInt16BE(2560, into: &p2)
        p2.append(60)
        p2.append(14)
        p2.append(ConfigFlags.extendDisplay | ConfigFlags.privacyScreen | ConfigFlags.lockOnDisconnect | ConfigFlags.blockHostInput)
        writeUInt16BE(125, into: &p2)
        p2.append(ExtendPlacement.top.rawValue)

        let d2 = cfg.applyVideoConfigPayload(p2)
        XCTAssertTrue(d2.reinitVideo)
        XCTAssertTrue(cfg.useVirtualDisplay)
        XCTAssertTrue(cfg.extendDisplay)
        XCTAssertFalse(cfg.privacyScreen)
        XCTAssertFalse(cfg.lockOnDisconnect)
        XCTAssertFalse(cfg.blockHostInput)
        XCTAssertEqual(cfg.extendPlacement, .top)
        XCTAssertEqual(cfg.streamScalePercent, 125)

        let specDefault = VirtualDisplayMath.resolveVirtualDisplaySpec(
            requestedW: 2520,
            requestedH: 1398,
            fps: 60,
            scalePercent: 0,
            extendDisplay: false
        )
        XCTAssertFalse(specDefault.hiDPI)
        XCTAssertEqual(specDefault.logicalWidth, 2520)
        XCTAssertEqual(specDefault.logicalHeight, 1398)
        XCTAssertEqual(specDefault.streamWidth, 2520)
        XCTAssertEqual(specDefault.streamHeight, 1398)
        XCTAssertEqual(specDefault.fps, 60)

        let spec200 = VirtualDisplayMath.resolveVirtualDisplaySpec(
            requestedW: 2800,
            requestedH: 1752,
            fps: 120,
            scalePercent: 200,
            extendDisplay: false
        )
        XCTAssertTrue(spec200.hiDPI)
        XCTAssertEqual(spec200.logicalWidth, 1400)
        XCTAssertEqual(spec200.logicalHeight, 876)
        XCTAssertEqual(spec200.streamWidth, 2800)
        XCTAssertEqual(spec200.streamHeight, 1752)
        XCTAssertEqual(spec200.fps, 120)

        let spec150 = VirtualDisplayMath.resolveVirtualDisplaySpec(
            requestedW: 2560,
            requestedH: 1600,
            fps: 60,
            scalePercent: 150,
            extendDisplay: true
        )
        XCTAssertTrue(spec150.hiDPI)
        XCTAssertEqual(spec150.logicalWidth, 1706)
        XCTAssertEqual(spec150.logicalHeight, 1066)
        XCTAssertEqual(spec150.streamWidth, 2560)
        XCTAssertEqual(spec150.streamHeight, 1600)

        let spec100 = VirtualDisplayMath.resolveVirtualDisplaySpec(
            requestedW: 1920,
            requestedH: 1080,
            fps: 60,
            scalePercent: 100,
            extendDisplay: false
        )
        XCTAssertFalse(spec100.hiDPI)
        XCTAssertEqual(spec100.logicalWidth, 1920)
        XCTAssertEqual(spec100.logicalHeight, 1080)

        let portrait = VirtualDisplayMath.resolveVirtualDisplaySpec(
            requestedW: 1080,
            requestedH: 2400,
            fps: 60,
            scalePercent: 200,
            extendDisplay: false
        )
        XCTAssertTrue(portrait.hiDPI)
        XCTAssertEqual(portrait.logicalWidth, 540)
        XCTAssertEqual(portrait.logicalHeight, 1200)
        XCTAssertEqual(portrait.streamWidth, 1080)
        XCTAssertEqual(portrait.streamHeight, 2400)
    }

    func testExtendOriginsAndCursorBoundsClamp() {
        let r = VirtualDisplayMath.computeExtendOrigin(
            anchorOriginX: 0, anchorOriginY: 0,
            anchorWidthPts: 1920, anchorHeightPts: 1080,
            virtualWidthPts: 1400, virtualHeightPts: 876,
            placement: .right
        )
        XCTAssertEqual(r.x, 1920)
        XCTAssertEqual(r.y, 102)

        let l = VirtualDisplayMath.computeExtendOrigin(
            anchorOriginX: 0, anchorOriginY: 0,
            anchorWidthPts: 1920, anchorHeightPts: 1080,
            virtualWidthPts: 1400, virtualHeightPts: 876,
            placement: .left
        )
        XCTAssertEqual(l.x, -1400)
        XCTAssertEqual(l.y, 102)

        let t = VirtualDisplayMath.computeExtendOrigin(
            anchorOriginX: 0, anchorOriginY: 0,
            anchorWidthPts: 1920, anchorHeightPts: 1080,
            virtualWidthPts: 1400, virtualHeightPts: 876,
            placement: .top
        )
        XCTAssertEqual(t.x, 260)
        XCTAssertEqual(t.y, -876)

        let b = VirtualDisplayMath.computeExtendOrigin(
            anchorOriginX: 0, anchorOriginY: 0,
            anchorWidthPts: 1920, anchorHeightPts: 1080,
            virtualWidthPts: 1400, virtualHeightPts: 876,
            placement: .bottom
        )
        XCTAssertEqual(b.x, 260)
        XCTAssertEqual(b.y, 1080)

        let clamped = VirtualDisplayMath.clampPointToDisplayBounds(
            pointX: 1950, pointY: -10,
            originX: 0, originY: 0,
            widthPts: 1400, heightPts: 876
        )
        XCTAssertTrue(clamped.clamped)
        XCTAssertEqual(clamped.x, 1399)
        XCTAssertEqual(clamped.y, 0)

        // Window already sitting inside virtual display needs no move/resize.
        XCTAssertNil(VirtualDisplayMath.clampWindowRectToBounds(
            winX: 88, winY: 30, winW: 740, winH: 493,
            boundsMinX: 0, boundsMinY: 0, boundsW: 1280, boundsH: 720
        ))

        // Partially straddling window overflowing onto physical display right edge shifts inside cleanly.
        let straddle = VirtualDisplayMath.clampWindowRectToBounds(
            winX: 500, winY: 60, winW: 1020, winH: 600,
            boundsMinX: 0, boundsMinY: 0, boundsW: 1280, boundsH: 720
        )
        XCTAssertNotNil(straddle)
        XCTAssertTrue(straddle?.needsMove == true)
        XCTAssertFalse(straddle?.needsResize == true)
        XCTAssertEqual(straddle?.x, 252)
        XCTAssertEqual(straddle?.y, 60)

        // Window stranded completely on secondary physical monitor moves centered onto virtual bounds and shrinks if oversized.
        let remoteScreen = VirtualDisplayMath.clampWindowRectToBounds(
            winX: 1400, winY: 50, winW: 1600, winH: 900,
            boundsMinX: 0, boundsMinY: 0, boundsW: 1280, boundsH: 720
        )
        XCTAssertNotNil(remoteScreen)
        XCTAssertEqual(remoteScreen?.width, 1264)
        XCTAssertEqual(remoteScreen?.height, 684)
        XCTAssertEqual(remoteScreen?.x, 8)
        XCTAssertEqual(remoteScreen?.y, 28)
    }

    func testAsciiPasswordAnsiKeymapCoverage() {
        for scalarVal in 0x20...0x7E {
            guard let scalar = UnicodeScalar(scalarVal) else {
                XCTFail("invalid scalar \(scalarVal)")
                continue
            }
            let ch = Character(scalar)
            let mapped = MacKeymap.asciiCharToMacKeyStroke(ch)
            XCTAssertNotNil(mapped, "missing ANSI mapping for printable ASCII '\(ch)' (0x\(String(scalarVal, radix: 16)))")
        }
        XCTAssertEqual(MacKeymap.asciiCharToMacKeyStroke("a"), MacAnsiKeyStroke(keyCode: 0x00, needShift: false))
        XCTAssertEqual(MacKeymap.asciiCharToMacKeyStroke("A"), MacAnsiKeyStroke(keyCode: 0x00, needShift: true))
        XCTAssertEqual(MacKeymap.asciiCharToMacKeyStroke("@"), MacAnsiKeyStroke(keyCode: 0x13, needShift: true))
        XCTAssertEqual(MacKeymap.asciiCharToMacKeyStroke("\n"), MacAnsiKeyStroke(keyCode: 0x24, needShift: false))
        XCTAssertNil(MacKeymap.asciiCharToMacKeyStroke("中"))
    }

    func testCaretPacketAndCoordinateMapping() {
        let validPkt = StreamProtocol.encodeCaretPos(valid: true, x: 960, y: 540, height: 28)
        XCTAssertEqual(validPkt.count, 7)
        XCTAssertEqual(validPkt[0], 1)
        XCTAssertEqual(readUInt16BE(validPkt, offset: 1), 960)
        XCTAssertEqual(readUInt16BE(validPkt, offset: 3), 540)
        XCTAssertEqual(readUInt16BE(validPkt, offset: 5), 28)

        let invalidPkt = StreamProtocol.encodeCaretPos(valid: false, x: 100, y: 200, height: 20)
        XCTAssertEqual(invalidPkt, Data([0, 0, 0, 0, 0, 0, 0]))

        // Retina secondary display offset (origin = 1920, 0; size = 1920x1080 pts -> stream = 2560x1440 px).
        let display = CaretRect(x: 1920, y: 0, width: 1920, height: 1080)
        let caretRect = CaretRect(x: 2880, y: 500, width: 1, height: 18)
        XCTAssertTrue(CaretMath.isPlausibleCaretRect(
            caretRect,
            focusedBox: CaretRect(x: 2500, y: 495, width: 500, height: 28),
            displayBounds: display,
            streamW: 2560,
            streamH: 1440
        ))
        let sample = CaretMath.mapDisplayRectToCaretSample(
            caretRect,
            displayBounds: display,
            streamW: 2560,
            streamH: 1440,
            source: "ax-caret"
        )
        XCTAssertNotNil(sample)
        XCTAssertTrue(sample?.valid == true)
        XCTAssertEqual(sample?.x, 1281) // midX=2880.5 -> ((960.5)/1920)*2560 = 1280.66 -> 1281
        XCTAssertEqual(sample?.y, 691)  // bottom=518 -> (518/1080)*1440 = 690.66 -> 691
        XCTAssertEqual(sample?.height, 24) // (18/1080)*1440 = 24

        // Off-display caret on another monitor must be rejected.
        let offDisplay = CaretRect(x: 400, y: 300, width: 1, height: 18)
        XCTAssertFalse(CaretMath.isPlausibleCaretRect(
            offDisplay,
            focusedBox: nil,
            displayBounds: display,
            streamW: 2560,
            streamH: 1440
        ))

        // Compact secure text field fallback & bottom composer anchor fallback.
        let passwordBox = CaretRect(x: 2400, y: 600, width: 260, height: 26)
        let compact = CaretMath.tryMapFocusedInputBox(
            passwordBox,
            isInputRoleOrEditable: true,
            displayBounds: display,
            streamW: 1920,
            streamH: 1080
        )
        XCTAssertNotNil(compact)
        XCTAssertEqual(compact?.source, "ax-edit-compact")
        XCTAssertEqual(compact?.y, 626)

        let composerBox = CaretRect(x: 2200, y: 520, width: 700, height: 320)
        let composer = CaretMath.tryMapFocusedInputBox(
            composerBox,
            isInputRoleOrEditable: true,
            displayBounds: display,
            streamW: 1920,
            streamH: 1080
        )
        XCTAssertNotNil(composer)
        XCTAssertEqual(composer?.source, "ax-composer")
        XCTAssertEqual(composer?.y, 664) // 520 + floor/round(320*0.45)=144 => 664

        // Non-editable giant container rejected.
        XCTAssertNil(CaretMath.tryMapFocusedInputBox(
            CaretRect(x: 1920, y: 0, width: 1920, height: 1080),
            isInputRoleOrEditable: false,
            displayBounds: display,
            streamW: 1920,
            streamH: 1080
        ))

        let a = CaretFocusSample(valid: true, x: 500, y: 400, height: 24)
        let b = CaretFocusSample(valid: true, x: 503, y: 402, height: 24)
        let c = CaretFocusSample(valid: true, x: 506, y: 402, height: 24)
        XCTAssertFalse(a.isMeaningfullyDifferent(from: b, tolerancePx: 4))
        XCTAssertTrue(a.isMeaningfullyDifferent(from: c, tolerancePx: 4))

        var debouncer = CaretValidityDebouncer(invalidHoldSeconds: 0.45)
        XCTAssertEqual(debouncer.filter(a, nowSeconds: 10.0), a)
        XCTAssertNil(debouncer.filter(.invalid, nowSeconds: 10.02))
        XCTAssertNil(debouncer.filter(.invalid, nowSeconds: 10.20))
        XCTAssertNil(debouncer.filter(.invalid, nowSeconds: 10.40))
        XCTAssertNil(debouncer.filter(b, nowSeconds: 10.42))
        XCTAssertNil(debouncer.filter(.invalid, nowSeconds: 11.00))
        XCTAssertEqual(debouncer.filter(.invalid, nowSeconds: 11.45), .invalid)
    }

    func testAudioMuteBackupCodecAndPolicy() throws {
        XCTAssertFalse(AudioMutePolicy.shouldManageDevice(hasOutputStreams: false, transportType: 0x626c746e))
        XCTAssertFalse(AudioMutePolicy.shouldManageDevice(hasOutputStreams: true, transportType: AudioMutePolicy.virtualTransportType))
        XCTAssertTrue(AudioMutePolicy.shouldManageDevice(hasOutputStreams: true, transportType: 0x626c746e))

        let first = AudioMuteBackupEntry(
            deviceUID: "BuiltInSpeakerDevice",
            deviceID: 81,
            kind: .mute,
            elements: [AudioMuteElementBackup(element: 0, muteValue: 0, volumeValue: nil)]
        )
        let duplicateWithDifferentVal = AudioMuteBackupEntry(
            deviceUID: "BuiltInSpeakerDevice",
            deviceID: 81,
            kind: .mute,
            elements: [AudioMuteElementBackup(element: 0, muteValue: 1, volumeValue: nil)]
        )
        let usbHeadset = AudioMuteBackupEntry(
            deviceUID: "USB-DAC-01",
            deviceID: 95,
            kind: .volumeScalar,
            elements: [AudioMuteElementBackup(element: 1, muteValue: nil, volumeValue: 0.65)]
        )

        var merged = AudioMutePolicy.mergeBackupEntries(existing: [], adding: first)
        merged = AudioMutePolicy.mergeBackupEntries(existing: merged, adding: duplicateWithDifferentVal)
        merged = AudioMutePolicy.mergeBackupEntries(existing: merged, adding: usbHeadset)
        XCTAssertEqual(merged.count, 2)
        XCTAssertEqual(merged[0].elements[0].muteValue, 0)

        let record = AudioMuteBackupRecord(pid: 4242, createdUnixMs: 1_700_000_000_000, entries: merged)
        let data = try record.encodePrettyJSON()
        let decoded = try AudioMuteBackupRecord.decodeJSON(data)
        XCTAssertEqual(decoded, record)
    }

    func testClipboard512KBLimitAndDisplayTopologyRestore() throws {
        XCTAssertEqual(ProtocolLimits.maxClipboardUtf8Bytes, 512 * 1024)
        // 128 KB text must survive without 64 KB truncation.
        let large128K = String(repeating: "A", count: 128 * 1024)
        XCTAssertEqual(boundedUTF8Data(large128K).count, 128 * 1024)
        // Over 512 KB text truncates safely on UTF-8 boundaries to <= 512 KB.
        let over600K = String(repeating: "中", count: 220 * 1024)
        let capped = boundedUTF8Data(over600K)
        XCTAssertLessThanOrEqual(capped.count, 512 * 1024)
        XCTAssertGreaterThan(capped.count, 500 * 1024)
        XCTAssertNotNil(String(data: capped, encoding: .utf8))

        // Display topology backup round-trip and hardware/ID matching restore.
        let saved = [
            DisplayOriginSnapshot(
                displayID: 1,
                vendorNumber: 0x0610,
                modelNumber: 0xA050,
                serialNumber: 111,
                isBuiltin: true,
                x: 0,
                y: 0,
                isMain: true
            ),
            DisplayOriginSnapshot(
                displayID: 2,
                vendorNumber: 0x1E6D,
                modelNumber: 0x5B11,
                serialNumber: 222,
                isBuiltin: false,
                x: 1920,
                y: 0,
                isMain: false
            ),
        ]
        let backup = DisplayTopologyBackupRecord(pid: 99, createdUnixMs: 1_700_000_001_000, entries: saved)
        let decoded = try DisplayTopologyBackupRecord.decodeJSON(backup.encodePrettyJSON())
        XCTAssertEqual(decoded, backup)

        // Even if CoreGraphics assigned new displayIDs after crash/replug, hardware match restores origins.
        let liveReordered = [
            LivePhysicalDisplayInfo(displayID: 42, vendorNumber: 0x1E6D, modelNumber: 0x5B11, serialNumber: 222, isBuiltin: false),
            LivePhysicalDisplayInfo(displayID: 41, vendorNumber: 0x0610, modelNumber: 0xA050, serialNumber: 111, isBuiltin: true),
        ]
        let matched = DisplayTopologyPolicy.matchRestoreTargets(saved: saved, live: liveReordered)
        XCTAssertEqual(matched, [
            DisplayTopologyTarget(displayID: 41, x: 0, y: 0, isMain: true),
            DisplayTopologyTarget(displayID: 42, x: 1920, y: 0, isMain: false),
        ])

        // If original (0,0) primary monitor was unplugged, remaining monitor is normalized to (0,0).
        let onlySecondary = [
            LivePhysicalDisplayInfo(displayID: 42, vendorNumber: 0x1E6D, modelNumber: 0x5B11, serialNumber: 222, isBuiltin: false),
        ]
        let normalized = DisplayTopologyPolicy.matchRestoreTargets(saved: saved, live: onlySecondary)
        XCTAssertEqual(normalized, [
            DisplayTopologyTarget(displayID: 42, x: 0, y: 0, isMain: true),
        ])
    }

    func testTextInjectionOpPlanningAndInjectedTag() {
        XCTAssertTrue(VirtualDisplayMath.isInjectedEventTag(VirtualDisplayMath.injectedEventUserDataTag))
        XCTAssertTrue(VirtualDisplayMath.isInjectedEventTag(VirtualDisplayMath.injectedUnicodeEventUserDataTag))
        XCTAssertFalse(VirtualDisplayMath.isInjectedEventTag(0))

        let ops = MacKeymap.planTextInjectionOps("你好bB@\r\n😀\t\u{0008}")
        XCTAssertEqual(ops, [
            .unicodeChunk(utf16: Array("你".utf16), virtualKey: 0, needShift: false),
            .unicodeChunk(utf16: Array("好".utf16), virtualKey: 0, needShift: false),
            .unicodeChunk(utf16: Array("b".utf16), virtualKey: 0x0B, needShift: false),
            .unicodeChunk(utf16: Array("B".utf16), virtualKey: 0x0B, needShift: true),
            .unicodeChunk(utf16: Array("@".utf16), virtualKey: 0x13, needShift: true),
            .controlKey(0x24), // \r\n folded to single Return
            .unicodeChunk(utf16: Array("😀".utf16), virtualKey: 0, needShift: false),
            .controlKey(0x30), // Tab
            .controlKey(0x33), // Backspace
        ])

        XCTAssertEqual(
            MacKeymap.planTextInjectionOps("a\rb\nc"),
            [
                .unicodeChunk(utf16: Array("a".utf16), virtualKey: 0x00, needShift: false),
                .controlKey(0x24),
                .unicodeChunk(utf16: Array("b".utf16), virtualKey: 0x0B, needShift: false),
                .controlKey(0x24),
                .unicodeChunk(utf16: Array("c".utf16), virtualKey: 0x08, needShift: false),
            ]
        )
        XCTAssertTrue(MacKeymap.planTextInjectionOps("").isEmpty)
    }

    func testDisplayListAndSelectDisplayProtocolRoundTrip() {
        let msg = DisplayListMessage(
            activeDisplayId: "mac:ABC-123",
            displays: [
                HostDisplayDescriptorPayload(
                    id: "vdd",
                    name: "虚拟显示器",
                    isVirtual: true,
                    isPrimary: true,
                    width: 2560,
                    height: 1600,
                    nativeWidth: 2560,
                    nativeHeight: 1600,
                    scalePercent: 150,
                    nativeScalePercent: 150,
                    refreshRate: 60,
                    modes: []
                ),
                HostDisplayDescriptorPayload(
                    id: "mac:ABC-123",
                    name: "Built-in Retina Display",
                    isVirtual: false,
                    isPrimary: false,
                    width: 1512,
                    height: 982,
                    nativeWidth: 1512,
                    nativeHeight: 982,
                    scalePercent: 200,
                    nativeScalePercent: 200,
                    refreshRate: 120,
                    modes: [
                        DisplayModeOptionPayload(w: 1800, h: 1169),
                        DisplayModeOptionPayload(w: 1512, h: 982),
                    ]
                ),
            ]
        )
        let encodedList = StreamProtocol.encodeDisplayList(msg)
        let decodedList = StreamProtocol.parseDisplayList(encodedList)
        XCTAssertEqual(decodedList, msg)

        let sel = SelectDisplayMessage(displayId: "mac:ABC-123", width: 1800, height: 1169, scalePercent: 150)
        let encodedSel = StreamProtocol.encodeSelectDisplay(sel)
        let decodedSel = StreamProtocol.parseSelectDisplay(encodedSel)
        XCTAssertEqual(decodedSel, sel)

        var cfg = StreamSessionConfig()
        XCTAssertTrue(cfg.applySelectDisplayPayload(encodedSel))
        XCTAssertTrue(cfg.hasDisplaySelect)
        XCTAssertEqual(cfg.selectedDisplayId, "mac:ABC-123")
        XCTAssertEqual(cfg.displayOverrideWidth, 1800)
        XCTAssertEqual(cfg.displayOverrideHeight, 1168) // even aligned
        XCTAssertEqual(cfg.displayOverrideScalePercent, 150)
        XCTAssertTrue(cfg.isTargetingPhysicalDisplay)

        // Updating bitrate only via MSG_SET_VIDEO_CONFIG while targeting a physical display must not trigger video reinit.
        var pkt = Data()
        pkt.append(contentsOf: [0x07, 0x80, 0x04, 0x38, 60, 40, ConfigFlags.hevc, 0x00, 0x96])
        let delta = cfg.applyVideoConfigPayload(pkt)
        XCTAssertFalse(delta.reinitVideo)
        XCTAssertTrue(delta.bitrateChanged)
        XCTAssertEqual(cfg.selectedDisplayId, "mac:ABC-123")

        // Portrait 5K physical display override (2880x5120) must be accepted without clearing to 0x0.
        let portSel = StreamProtocol.encodeSelectDisplay(
            SelectDisplayMessage(displayId: "mac:PORT-5K", width: 2880, height: 5120, scalePercent: 200)
        )
        XCTAssertTrue(cfg.applySelectDisplayPayload(portSel))
        XCTAssertEqual(cfg.displayOverrideWidth, 2880)
        XCTAssertEqual(cfg.displayOverrideHeight, 5120)
    }

    func testImeStateRoundTripAndMacInputSourceClassification() {
        let zhState = HostImeState(
            mode: .chinese,
            capsLock: false,
            conversionOpen: true,
            label: "com.apple.inputmethod.SCIM.ITABC"
        )
        let encoded = StreamProtocol.encodeImeState(zhState)
        XCTAssertEqual(StreamProtocol.parseImeState(encoded), zhState)

        XCTAssertEqual(
            classifyMacInputSourceImeMode(
                sourceID: "com.apple.keylayout.ABC",
                inputModeID: nil,
                isKeyboardLayout: true,
                languages: ["en"]
            ),
            .english
        )
        XCTAssertEqual(
            classifyMacInputSourceImeMode(
                sourceID: "com.apple.inputmethod.SCIM.ITABC",
                inputModeID: "com.apple.inputmethod.SCIM.ITABC",
                isKeyboardLayout: false,
                languages: ["zh-Hans"]
            ),
            .chinese
        )
        XCTAssertEqual(
            classifyMacInputSourceImeMode(
                sourceID: "com.apple.inputmethod.SCIM",
                inputModeID: "com.apple.inputmethod.Roman",
                isKeyboardLayout: false,
                languages: ["en"]
            ),
            .english
        )

        XCTAssertEqual(StreamProtocol.parseImeToggle(StreamProtocol.encodeImeToggle(.chinese)), .chinese)
        XCTAssertEqual(StreamProtocol.parseImeToggle(StreamProtocol.encodeImeToggle(.english)), .english)
        XCTAssertEqual(resolveImeToggleTargetMode(requested: .unknown, current: .chinese), .english)
        XCTAssertEqual(resolveImeToggleTargetMode(requested: .unknown, current: .english), .chinese)

        let macCandidates = [
            MacInputSourceCandidate(sourceID: "com.apple.keylayout.ABC", mode: .english),
            MacInputSourceCandidate(sourceID: "com.apple.inputmethod.SCIM.ITABC", mode: .chinese),
            MacInputSourceCandidate(sourceID: "com.sogou.inputmethod.sogou", mode: .chinese),
        ]
        XCTAssertEqual(
            selectPreferredMacInputSourceCandidate(
                desiredMode: .chinese,
                currentSourceID: "com.apple.keylayout.ABC",
                lastChineseSourceID: "com.sogou.inputmethod.sogou",
                lastEnglishSourceID: "com.apple.keylayout.ABC",
                candidates: macCandidates
            )?.sourceID,
            "com.sogou.inputmethod.sogou"
        )
        XCTAssertEqual(
            selectPreferredMacInputSourceCandidate(
                desiredMode: .english,
                currentSourceID: "com.sogou.inputmethod.sogou",
                lastChineseSourceID: "com.sogou.inputmethod.sogou",
                lastEnglishSourceID: nil,
                candidates: macCandidates
            )?.sourceID,
            "com.apple.keylayout.ABC"
        )
    }
}

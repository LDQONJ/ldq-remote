import Foundation
import XCTest
@testable import LdqStreamerCore

final class MicrophoneTests: XCTestCase {
    func testPermissionAndStatusCannotReopenStoppedCapture() {
        var session = MicrophoneSession()
        session.begin()
        let first = session.request
        XCTAssertNil(session.end())
        session.begin()
        XCTAssertNil(session.authorize(first, now: 10))
        XCTAssertEqual(session.authorize(session.request, now: 20), Data([0, 0, 0, 2, 1]))
        session.acknowledge(Data([0, 0, 0, 1, 1]), now: 30)
        session.acknowledge(Data([0, 0, 0, 2]), now: 40)
        XCTAssertEqual(session.state, .waiting)
        XCTAssertEqual(session.end(), Data([0, 0, 0, 2, 0]))
        session.acknowledge(Data([0, 0, 0, 2, 1]), now: 50)
        XCTAssertEqual(session.state, .off)
    }

    func testHeartbeatAndTimeout() {
        var session = MicrophoneSession()
        session.begin()
        let ready = session.authorize(session.request, now: 0)!
        session.acknowledge(ready, now: 100)
        session.acknowledge(ready, now: 3000)
        XCTAssertFalse(session.expired(now: 5999))
        XCTAssertTrue(session.expired(now: 6000))
        session.acknowledge(ready, now: 6001)
        XCTAssertTrue(session.expired(now: 6001))
    }

    func testFrameBoundariesAndDiscardOnStop() {
        var session = MicrophoneSession()
        var frames: [Data] = []
        session.begin()
        let ready = session.authorize(session.request, now: 0)!
        session.append(Data(count: 640)) { frames.append($0) }
        XCTAssertTrue(frames.isEmpty)
        session.acknowledge(ready, now: 10)
        session.append(Data(repeating: 7, count: 639)) { frames.append($0) }
        XCTAssertTrue(frames.isEmpty)
        session.append(Data(repeating: 9, count: 650)) { frames.append($0) }
        XCTAssertEqual(frames.count, 2)
        XCTAssertEqual(frames.first, Data([0, 0, 0, 1]) + Data(repeating: 7, count: 639) + Data([9]))
        XCTAssertEqual(frames.last, Data([0, 0, 0, 1]) + Data(repeating: 9, count: 640))
        _ = session.end()
        session.begin()
        let second = session.authorize(session.request, now: 20)!
        session.acknowledge(second, now: 30)
        session.append(Data(count: 639)) { frames.append($0) }
        XCTAssertEqual(frames.count, 2)
    }

    func testRemoteErrorStopsStreaming() {
        for status: UInt8 in [2, 3, 4, 5, 255] {
            var session = MicrophoneSession()
            session.begin()
            let ready = session.authorize(session.request, now: 0)!
            session.acknowledge(ready, now: 10)
            session.acknowledge(Data([0, 0, 0, 1, status]), now: 20)
            XCTAssertFalse(session.state.enabled)
            session.append(Data(count: 640)) { _ in XCTFail("frame after error") }
        }
    }

    func testOpusControlPacketAndRoundtrip() {
        var session = MicrophoneSession()
        session.begin(codec: .opus)
        XCTAssertEqual(session.authorize(session.request, now: 10), Data([0, 0, 0, 1, 1, 1]))
        XCTAssertEqual(session.end(), Data([0, 0, 0, 1, 0]))

        guard let enc = OpusMicEncoder(bitrateBps: MicCodec.opusBitrateBps),
              let dec = OpusMicDecoder() else {
            XCTFail("OpusMicEncoder/Decoder init failed")
            return
        }
        var pcm = Data(capacity: 640)
        for i in 0..<320 {
            let v = Int16(12000.0 * sin(2.0 * Double.pi * 440.0 * Double(i) / 16000.0))
            let u = UInt16(bitPattern: v)
            pcm.append(UInt8(u & 0xFF))
            pcm.append(UInt8((u >> 8) & 0xFF))
        }
        var encoded: Data?
        for _ in 0..<3 {
            encoded = enc.encode(pcm16le640: pcm)
            XCTAssertNotNil(encoded)
        }
        guard let opusFrame = encoded else { return }
        XCTAssertGreaterThan(opusFrame.count, 4)
        XCTAssertLessThan(opusFrame.count, 320)
        let decoded = dec.decode(opusFrame)
        XCTAssertEqual(decoded?.count, 640)
    }

    func testAudioVolumeCurve() {
        XCTAssertEqual(audioVolumePercentToGain(-5), 0.0, accuracy: 0.0001)
        XCTAssertEqual(audioVolumePercentToGain(0), 0.0, accuracy: 0.0001)
        XCTAssertEqual(audioVolumePercentToGain(50), Float(0.5 * sqrt(0.5)), accuracy: 0.001)
        XCTAssertEqual(audioVolumePercentToGain(100), 1.0, accuracy: 0.0001)
        XCTAssertEqual(audioVolumePercentToGain(150), 1.0, accuracy: 0.0001)
        XCTAssertEqual(normalizeMicrophoneCodec("OPUS"), "opus")
        XCTAssertEqual(normalizeMicrophoneCodec("pcm"), "pcm")
        XCTAssertEqual(normalizeMicrophoneCodec(""), "pcm")
    }

    func testMicLevelCurve() {
        XCTAssertEqual(computeMicLevelFromPcm16(Data()), 0.0, accuracy: 0.0001)
        XCTAssertEqual(computeMicLevelFromPcm16(Data(count: 640)), 0.0, accuracy: 0.0001)

        var midPcm = Data(capacity: 640)
        for i in 0..<320 {
            let s: Int16 = (i % 2 == 0) ? 1840 : -1840
            let u = UInt16(bitPattern: s)
            midPcm.append(UInt8(u & 0xFF))
            midPcm.append(UInt8((u >> 8) & 0xFF))
        }
        let midLvl = computeMicLevelFromPcm16(midPcm)
        XCTAssertGreaterThan(midLvl, 0.50)
        XCTAssertLessThan(midLvl, 0.65)

        var loudPcm = Data(capacity: 640)
        for _ in 0..<320 {
            let u = UInt16(bitPattern: Int16(24000))
            loudPcm.append(UInt8(u & 0xFF))
            loudPcm.append(UInt8((u >> 8) & 0xFF))
        }
        XCTAssertEqual(computeMicLevelFromPcm16(loudPcm), 1.0, accuracy: 0.0001)
    }
}

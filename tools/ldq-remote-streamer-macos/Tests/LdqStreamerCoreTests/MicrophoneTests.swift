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
}

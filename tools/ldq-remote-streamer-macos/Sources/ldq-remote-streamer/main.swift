import AppKit
import ApplicationServices
import CoreGraphics
import Darwin
import Foundation
import LdqStreamerCore

private final class ShutdownState {
    private let lock = NSLock()
    private var requested = false

    func request() {
        lock.lock()
        requested = true
        lock.unlock()
    }

    func isRequested() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return requested
    }
}

private let globalShutdown = ShutdownState()
private var signalSources: [DispatchSourceSignal] = []

private func installSignalHandlers() {
    Darwin.signal(SIGPIPE, SIG_IGN)
    Darwin.signal(SIGINT, SIG_IGN)
    Darwin.signal(SIGTERM, SIG_IGN)

    let sigQueue = DispatchQueue(label: "com.ldq.streamer.signals")
    for sig in [SIGINT, SIGTERM] {
        let src = DispatchSource.makeSignalSource(signal: sig, queue: sigQueue)
        src.setEventHandler {
            globalShutdown.request()
            DispatchQueue.main.async {
                CFRunLoopStop(CFRunLoopGetMain())
            }
        }
        src.resume()
        signalSources.append(src)
    }
}

/// Reads the initial "AUTH <token>\n" line directly from STDIN_FILENO without C stdio buffering
/// so --watch-stdin can safely monitor raw file-descriptor EOF afterwards.
private func readRawStdinLine(maxBytes: Int = 1024) -> String? {
    var bytes: [UInt8] = []
    bytes.reserveCapacity(128)
    var b: UInt8 = 0
    while bytes.count < maxBytes {
        let n = Darwin.read(STDIN_FILENO, &b, 1)
        if n == 1 {
            if b == 0x0A { // '\n'
                break
            }
            bytes.append(b)
        } else if n < 0 && errno == EINTR {
            continue
        } else {
            break
        }
    }
    if bytes.isEmpty {
        return nil
    }
    return String(bytes: bytes, encoding: .utf8)
}

private func printUsage() {
    print("""
    LDQ Remote macOS Streamer
    Usage:
      ldq-remote-streamer [options]

    Options:
      --listen <addr>         Listen address (default: 127.0.0.1:34890)
      --watch-stdin           Exit automatically when stdin closes
      --require-auth-stdin    Read "AUTH <token>" from stdin before accepting sessions
      --session-mode <mode>   GUI bootstrap session mode: aqua (default) or loginwindow
      --login-user <user>     Default macOS login username hint for LoginWindow unlock
      --restore-displays      Restore display state and exit 0
      --restore-audio         Restore backed-up host audio mute/volume state and exit 0
      --self-test-vdd         Verify CGVirtualDisplay + ScreenCaptureKit capture & cleanup
      --mic-self-test         Verify macOS virtual microphone sink + Opus decode & cleanup
      --check-permissions     Print Screen Recording & Accessibility TCC permission status
      --request-permissions   Trigger macOS Screen Recording & Accessibility prompt if missing
      --help, -h              Show this help
    """)
}

private func printPermissionDiagnostics(prompt: Bool = false) {
    let axOpts = ["AXTrustedCheckOptionPrompt": prompt] as CFDictionary
    let axTrusted = AXIsProcessTrustedWithOptions(axOpts)
    let screenGranted = prompt ? CGRequestScreenCaptureAccess() : CGPreflightScreenCaptureAccess()
    print("""
    {
      "screenRecordingGranted": \(screenGranted),
      "accessibilityGranted": \(axTrusted)
    }
    """)
}

private func pumpMainEventLoopIteration(timeout: TimeInterval) {
    autoreleasepool {
        if let app = NSApp {
            if let ev = app.nextEvent(
                matching: .any,
                until: Date(timeIntervalSinceNow: timeout),
                inMode: .default,
                dequeue: true
            ) {
                app.sendEvent(ev)
            }
            return
        }
        // Keep streamer out of LaunchServices / Dock app matching unless a GUI feature
        // (e.g. privacy shielding windows) lazily initializes NSApplication on demand.
        CFRunLoopRunInMode(.defaultMode, timeout, true)
    }
}

private func runVirtualDisplaySelfTest() -> Int32 {
    var initialCount: UInt32 = 0
    CGGetActiveDisplayList(0, nil, &initialCount)

    var resultCode: Int32 = 6
    let workerDone = ShutdownState()

    let worker = Thread {
        defer {
            workerDone.request()
            DispatchQueue.main.async {
                CFRunLoopStop(CFRunLoopGetMain())
            }
        }
        let mgr = MacVirtualDisplayManager()
        defer { mgr.deactivate() }

        fputs("[vdd-test] step 1: creating 2560x1600 @150% extend-right virtual display...\n", stdout)
        fflush(stdout)
        guard let res = mgr.activateOrReconfigure(
            requestedW: 2560,
            requestedH: 1600,
            fps: 60,
            scalePercent: 150,
            extendDisplay: true,
            extendPlacement: .right,
            privacyScreen: false,
            headlessFallback: false,
            blockHostInput: false
        ) else {
            fputs("[vdd-test] FAILED: activateOrReconfigure returned nil\n", stderr)
            fflush(stderr)
            resultCode = 2
            return
        }

        do {
            fputs("[vdd-test] step 2: querying ScreenCaptureKit SCDisplay for id=\(res.displayID)...\n", stdout)
            fflush(stdout)
            let (scDisplay, geom) = try ScreenCapturer.queryDisplayGeometry(
                targetDisplayID: res.displayID,
                requestedW: res.spec.streamWidth,
                requestedH: res.spec.streamHeight,
                exactStreamW: res.spec.streamWidth,
                exactStreamH: res.spec.streamHeight
            )
            let frameSem = DispatchSemaphore(value: 0)
            let encLock = NSLock()
            var gotFrame = false
            var encodedBytes = 0
            let enc = try VideoEncoder(
                width: geom.streamWidth,
                height: geom.streamHeight,
                fps: 60,
                bitrateBps: 8_000_000,
                preferHEVC: false,
                onEncodedFrame: { _, _, _, _, data in
                    encLock.lock()
                    encodedBytes += data.count
                    let first = !gotFrame
                    gotFrame = true
                    encLock.unlock()
                    if first {
                        frameSem.signal()
                    }
                }
            )
            fputs("[vdd-test] step 3: starting SCStream \(geom.streamWidth)x\(geom.streamHeight)...\n", stdout)
            fflush(stdout)
            let cap = try ScreenCapturer(
                display: scDisplay,
                geometry: geom,
                fps: 60,
                captureAudio: false,
                onVideoFrame: { pb, pts in
                    enc.encode(pixelBuffer: pb, pts: pts, forceKeyFrame: true)
                },
                onAudioSample: nil
            )
            try cap.start()
            // Nudge cursor briefly inside virtual display bounds so compositor emits an immediate frame even on idle desktop.
            let oldCursor = CGEvent(source: nil)?.location
            CGWarpMouseCursorPosition(CGPoint(x: res.boundsPts.midX, y: res.boundsPts.midY))
            _ = frameSem.wait(timeout: .now() + 5.0)
            if let oldCursor {
                CGWarpMouseCursorPosition(oldCursor)
            }
            cap.stop()
            enc.close()

            encLock.lock()
            let totalBytes = encodedBytes
            let hasFrame = gotFrame
            encLock.unlock()
            guard hasFrame, totalBytes > 0 else {
                fputs("[vdd-test] FAILED: ScreenCaptureKit did not emit encoded frames for virtual display\n", stderr)
                fflush(stderr)
                resultCode = 3
                return
            }

            fputs("[vdd-test] step 4: testing live portrait 1080x2400 @200% + privacy curtain switch...\n", stdout)
            fflush(stdout)
            guard let portRes = mgr.activateOrReconfigure(
                requestedW: 1080,
                requestedH: 2400,
                fps: 60,
                scalePercent: 200,
                extendDisplay: false,
                extendPlacement: .right,
                privacyScreen: true,
                headlessFallback: false,
                blockHostInput: false
            ), portRes.displayID == res.displayID else {
                fputs("[vdd-test] FAILED: live portrait+privacy reconfigure failed\n", stderr)
                fflush(stderr)
                resultCode = 4
                return
            }
            usleep(200_000)

            fputs("[vdd-test] step 5: deactivating virtual display & restoring topology...\n", stdout)
            fflush(stdout)
            mgr.deactivate()
            var afterCount: UInt32 = 0
            CGGetActiveDisplayList(0, nil, &afterCount)
            guard afterCount == initialCount else {
                fputs("[vdd-test] FAILED: display leak after deactivate initial=\(initialCount) after=\(afterCount)\n", stderr)
                fflush(stderr)
                resultCode = 5
                return
            }
            fputs("[vdd-test] PASS id=\(res.displayID) stream=\(geom.streamWidth)x\(geom.streamHeight) logical=\(res.spec.logicalWidth)x\(res.spec.logicalHeight) portraitLogical=\(portRes.spec.logicalWidth)x\(portRes.spec.logicalHeight) encodedBytes=\(totalBytes) restoredDisplays=\(afterCount)\n", stdout)
            fflush(stdout)
            resultCode = 0
        } catch {
            fputs("[vdd-test] FAILED: \(error.localizedDescription)\n", stderr)
            fflush(stderr)
            resultCode = 6
        }
    }
    worker.name = "ldq-vdd-selftest"
    worker.start()

    while !workerDone.isRequested() && !globalShutdown.isRequested() {
        pumpMainEventLoopIteration(timeout: 0.1)
    }
    return resultCode
}

private func runCLI() -> Int32 {
    installSignalHandlers()
    // Raise scheduler priority, clear any Darwin background QoS bit, and opt out of App Nap.
    Darwin.setpriority(4 /* PRIO_DARWIN_PROCESS */, 0, 0)
    if Darwin.setpriority(PRIO_PROCESS, 0, -10) != 0 {
        _ = Darwin.setpriority(PRIO_PROCESS, 0, -5)
    }
    _ = pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE, 0)

    var listenAddr = "127.0.0.1:34890"
    var watchStdin = false
    var requireAuthStdin = false
    var sessionMode: StreamSessionMode = .aqua
    var loginUser: String?
    var restoreDisplays = false
    var restoreAudio = false
    var selfTestVDD = false
    var selfTestMic = false
    var checkPermissions = false
    var requestPermissions = false

    let args = CommandLine.arguments
    var i = 1
    while i < args.count {
        let arg = args[i]
        switch arg {
        case "-v", "-version", "--version":
            print("LDQ Remote macOS Streamer")
            return 0
        case "--help", "-h", "-help":
            printUsage()
            return 0
        case "--listen":
            if i + 1 < args.count {
                listenAddr = args[i + 1]
                i += 1
            }
        case "--session-mode":
            if i + 1 < args.count {
                sessionMode = StreamSessionMode(rawValue: args[i + 1].lowercased()) ?? .aqua
                i += 1
            }
        case "--login-user":
            if i + 1 < args.count {
                loginUser = args[i + 1]
                i += 1
            }
        case "--watch-stdin":
            watchStdin = true
        case "--require-auth-stdin":
            requireAuthStdin = true
        case "--restore-displays":
            restoreDisplays = true
        case "--restore-audio":
            restoreAudio = true
        case "--self-test-vdd":
            selfTestVDD = true
        case "--mic-self-test":
            selfTestMic = true
        case "--check-permissions":
            checkPermissions = true
        case "--request-permissions":
            requestPermissions = true
        default:
            break
        }
        i += 1
    }

    if restoreDisplays || restoreAudio {
        if restoreDisplays {
            _ = MacVirtualDisplayManager.restoreBackupIfPresent()
        }
        _ = HostAudioMuteGuard.restoreBackupIfPresent()
        return 0
    }
    if selfTestVDD {
        return runVirtualDisplaySelfTest()
    }
    if selfTestMic {
        return runMicrophoneSinkSelfTest()
    }
    if checkPermissions || requestPermissions {
        printPermissionDiagnostics(prompt: requestPermissions)
        return 0
    }

    var authToken: String?
    if requireAuthStdin {
        guard let line = readRawStdinLine(),
              let parsed = AuthHelper.parseStdinAuthLine(line)
        else {
            fputs("[auth] --require-auth-stdin specified but failed to read AUTH <token> line from stdin\n", stderr)
            fflush(stderr)
            return 2
        }
        authToken = parsed
    }

    if watchStdin {
        let stdinThread = Thread {
            var buf = [UInt8](repeating: 0, count: 256)
            while !globalShutdown.isRequested() {
                let n = Darwin.read(STDIN_FILENO, &buf, buf.count)
                if n == 0 {
                    globalShutdown.request()
                    DispatchQueue.main.async {
                        CFRunLoopStop(CFRunLoopGetMain())
                    }
                    break
                }
                if n < 0 {
                    if errno == EINTR { continue }
                    globalShutdown.request()
                    DispatchQueue.main.async {
                        CFRunLoopStop(CFRunLoopGetMain())
                    }
                    break
                }
            }
        }
        stdinThread.name = "ldq-streamer-stdin-watch"
        stdinThread.start()
    }

    let latencyActivity = ProcessInfo.processInfo.beginActivity(
        options: [.userInitiated, .latencyCritical],
        reason: "LDQ low-latency remote desktop streaming"
    )
    defer {
        ProcessInfo.processInfo.endActivity(latencyActivity)
    }

    var exitCode: Int32 = 0
    let serverThread = Thread {
        _ = pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE, 0)
        do {
            let runtime = StreamServerRuntime(
                listenAddr: listenAddr,
                requiredAuthToken: authToken,
                sessionMode: sessionMode,
                loginUser: loginUser,
                shutdownFlag: { globalShutdown.isRequested() }
            )
            try runtime.run()
        } catch {
            fputs("[main] fatal error: \(error)\n", stderr)
            fflush(stderr)
            exitCode = 1
        }
        globalShutdown.request()
        DispatchQueue.main.async {
            CFRunLoopStop(CFRunLoopGetMain())
        }
    }
    serverThread.name = "ldq-streamer-server"
    serverThread.start()

    while !globalShutdown.isRequested() {
        pumpMainEventLoopIteration(timeout: 0.25)
    }
    return exitCode
}

exit(runCLI())

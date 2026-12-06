import AppKit
import Foundation
import LdqStreamerCore

let ldqViewerVersion = "0.1.9"

private func printUsage() {
    print("""
    ldq-remote-viewer (macOS Native DirectStream Viewer) v\(ldqViewerVersion)
    Usage:
      ldq-remote-viewer --stdin-init
      ldq-remote-viewer --host <ip> --port <port> [--auth-token <token>] [options]

    Options:
      --stdin-init              Read single-line JSON initialization payload from stdin
      --ctrl-addr <host:port>   Loopback desktop control IPC address
      --ctrl-token <token>      Loopback desktop control auth token
      --width <px>              Requested remote display width (0 = follow window)
      --height <px>             Requested remote display height (0 = follow window)
      --fps <n>                 Target FPS (15..120, default 60)
      --bitrate <mbps>          Target bitrate Mbps (1..100, default 15)
      --fullscreen              Launch in macOS Space fullscreen
      --no-hevc                 Disable HEVC preference (force H.264)
      --no-audio                Disable remote audio playback
      --no-clipboard            Disable clipboard synchronization
      --version, -v             Show version and exit
      --help, -h                Show help and exit
    """)
}

do {
    let args = CommandLine.arguments
    var stdinData: Data? = nil
    if args.contains("--stdin-init") {
        // Read initialization JSON line synchronously from pipe without hanging after newline.
        var lineBytes = Data()
        while true {
            var ch: UInt8 = 0
            let n = Darwin.read(STDIN_FILENO, &ch, 1)
            if n <= 0 { break }
            lineBytes.append(ch)
            if ch == 0x0A { break }
            if lineBytes.count >= 512 * 1024 { break }
        }
        stdinData = lineBytes
    }

    let launchOpts = try ViewerCliParser.parse(arguments: args, stdinData: stdinData)
    if launchOpts.showVersion {
        print("ldq-remote-viewer \(ldqViewerVersion)")
        exit(0)
    }
    if launchOpts.showHelp {
        printUsage()
        exit(0)
    }

    let app = NSApplication.shared
    let delegate = ViewerAppController(config: launchOpts.config)
    app.delegate = delegate
    app.run()
} catch {
    let errText = error.localizedDescription
    fputs("ldq-remote-viewer: initialization failed: \(errText)\n", stderr)
    if isatty(STDERR_FILENO) == 0 && ProcessInfo.processInfo.environment["LDQ_NO_GUI_ALERTS"] != "1" {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.alertStyle = .critical
        alert.messageText = "LDQ远程串流启动失败"
        alert.informativeText = errText
        alert.addButton(withTitle: "确定")
        alert.runModal()
    }
    exit(2)
}

import AppKit
import Foundation

private let ldqTermViewerVersion = "0.1.0"

private func printUsage() {
    print("""
    ldq-term-viewer (macOS Native Terminal Viewer) v\(ldqTermViewerVersion)
    Usage:
      ldq-term-viewer [--local] [--focus-session <sid>] [--theme <dark|light>]
      ldq-term-viewer --socket <path> [--profile <id>] [--theme <dark|light>]

    Options:
      --local                 Launch standalone local managed terminal (default when --socket is omitted)
      --focus-session <sid>   Focus/select the given session tab if running
      --socket <path>         Unix domain socket path created by ldq-remote
      --profile <id>          Remote device profile identifier
      --theme <mode>          Initial app appearance (dark|light)
      --version, -v           Show version and exit
      --help, -h              Show help and exit
    """)
}

let args = CommandLine.arguments
if args.contains("--version") || args.contains("-v") {
    print("ldq-term-viewer \(ldqTermViewerVersion)")
    exit(0)
}
if args.contains("--help") || args.contains("-h") {
    printUsage()
    exit(0)
}

var socketPath = ""
var profileId = ""
var theme = "dark"
var focusSessionId = ""
var localMode = false

var i = 1
while i < args.count {
    switch args[i] {
    case "--socket":
        if i + 1 < args.count { socketPath = args[i + 1]; i += 1 }
    case "--profile":
        if i + 1 < args.count { profileId = args[i + 1]; i += 1 }
    case "--theme":
        if i + 1 < args.count { theme = args[i + 1]; i += 1 }
    case "--focus-session":
        if i + 1 < args.count { focusSessionId = args[i + 1]; i += 1 }
    case "--local":
        localMode = true
    default:
        break
    }
    i += 1
}

if socketPath.isEmpty {
    localMode = true
}

if localMode && TermAppController.forwardFocusToExistingLocal(sessionId: focusSessionId) {
    exit(0)
}

let app = NSApplication.shared
let delegate = TermAppController(socketPath: socketPath,
                                 profileId: profileId,
                                 initialTheme: theme,
                                 localMode: localMode,
                                 focusSessionId: focusSessionId)
app.delegate = delegate
app.run()

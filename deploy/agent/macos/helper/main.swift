// The Pulsix Agent app: the handler for pulsix-agent:// links (backlog
// 3.137c, plan docs/superpowers/plans/2026-11-30-agent-pairing-3.137c.md,
// R12). LaunchServices delivers such a link as an Apple event, which only
// an app can receive. Everything else is the agent's own `pair`
// subcommand, run as the logged-in user: it hands the link to the agent
// service and prints the pairing page to open, where the user confirms.
// The app never connects anything itself. Opened by hand, it opens the
// pairing page.
import AppKit

let agentPath = "/Library/PulsixAgent/pulsix-agent"

final class LinkHandler: NSObject, NSApplicationDelegate {
    private var started = false

    func applicationDidFinishLaunching(_ note: Notification) {
        let byHand = (note.userInfo?[NSApplication.launchIsDefaultUserInfoKey] as? Bool) ?? true
        if byHand {
            pair(nil)
        }
    }

    func application(_ application: NSApplication, open urls: [URL]) {
        // One link at a time: the first pulsix-agent link wins.
        guard let url = urls.first(where: { $0.scheme?.lowercased() == "pulsix-agent" }) else {
            NSApp.terminate(nil)
            return
        }
        pair(url.absoluteString)
    }

    private func pair(_ link: String?) {
        if started {
            return
        }
        started = true
        DispatchQueue.global(qos: .userInitiated).async {
            let line = runPair(link)
            DispatchQueue.main.async {
                finish(line)
                NSApp.terminate(nil)
            }
        }
    }
}

// runPair runs `pulsix-agent pair --stdin` with the link on stdin (never
// in the arguments, which any local user's ps shows), or `pair` alone for
// the paste form, and returns its one output line.
func runPair(_ link: String?) -> String {
    let process = Process()
    process.executableURL = URL(fileURLWithPath: agentPath)
    process.arguments = link == nil ? ["pair"] : ["pair", "--stdin"]
    let input = Pipe()
    process.standardInput = input
    let out = Pipe()
    process.standardOutput = out
    process.standardError = FileHandle.nullDevice
    do {
        try process.run()
    } catch {
        return "error unavailable"
    }
    if let link = link {
        input.fileHandleForWriting.write(Data(link.utf8))
    }
    try? input.fileHandleForWriting.close()
    let data = out.fileHandleForReading.readDataToEndOfFile()
    process.waitUntilExit()
    let text = String(decoding: data.prefix(4096), as: UTF8.self)
    return text.split(separator: "\n").first.map(String.init) ?? "error internal"
}

// finish opens the page the agent named, or says why it refused.
func finish(_ line: String) {
    if line.hasPrefix("open "), let url = URL(string: String(line.dropFirst(5))),
       url.scheme == "http" || url.scheme == "https", isLoopback(url.host) {
        NSWorkspace.shared.open(url)
        return
    }
    let code = line.hasPrefix("error ") ? String(line.dropFirst(6)) : "internal"
    NSApp.activate(ignoringOtherApps: true)
    let alert = NSAlert()
    alert.messageText = "Pulsix Agent"
    alert.informativeText = message(code)
    alert.alertStyle = .warning
    alert.runModal()
}

// isLoopback admits only this machine's own pages.
func isLoopback(_ host: String?) -> Bool {
    guard let host = host?.lowercased() else { return false }
    return host == "localhost" || host == "::1" || host.hasPrefix("127.")
}

func message(_ code: String) -> String {
    let german = Locale.preferredLanguages.first?.lowercased().hasPrefix("de") ?? false
    let texts: [String: (String, String)] = [
        "enrolled": ("This device is already connected.",
                     "Dieses Gerät ist bereits verbunden."),
        "invalid_link": ("This connection link is not valid. Open the connection page again.",
                         "Dieser Verbindungslink ist nicht gültig. Öffne die Verbindungsseite erneut."),
        "busy": ("Too many attempts. Wait a minute and try again.",
                 "Zu viele Versuche. Warte eine Minute und versuche es dann erneut."),
        "forbidden": ("Only the person logged in at this device can connect it.",
                      "Nur die an diesem Gerät angemeldete Person kann es verbinden."),
        "unavailable": ("The agent is not running. Install it again, then try once more.",
                        "Der Agent läuft nicht. Installiere ihn erneut und versuche es dann noch einmal."),
    ]
    let fallback = ("Something went wrong. Try again.", "Etwas ist schiefgegangen. Versuche es erneut.")
    let pair = texts[code] ?? fallback
    return german ? pair.1 : pair.0
}

let app = NSApplication.shared
let handler = LinkHandler()
app.delegate = handler
app.setActivationPolicy(.accessory)
app.run()

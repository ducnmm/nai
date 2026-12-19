import AppKit
import Foundation

@MainActor
final class BoxManager: ObservableObject {
    @Published var boxes: [BoxItem] = []
    @Published var snapshotsByBox: [String: [SnapItem]] = [:]
    @Published var secretsByBox: [String: [String]] = [:]
    @Published var dockerOK: Bool = true
    @Published var busyBoxes: Set<String> = []
    @Published var busyGlobal: String? = nil
    @Published var toast: String? = nil
    @Published var lastError: String? = nil
    @Published var isDarkMode: Bool = true

    var settings = AppSettings()
    var onStatusChange: ((Bool) -> Void)?
    var onAutoPopBox: ((BoxItem) -> Void)?

    private var pollTimer: Timer?
    private var lastAlertKeys: Set<String> = []
    private var isRefreshing = false

    func startPolling() {
        updateResolvedTheme(syncBoxes: true)
        Task { await refresh() }
        pollTimer?.invalidate()
        pollTimer = Timer.scheduledTimer(withTimeInterval: 2.0, repeats: true) { [weak self] _ in
            Task { @MainActor in
                await self?.refresh()
            }
        }
    }

    static func macOSIsDark() -> Bool {
        let style = UserDefaults.standard.string(forKey: "AppleInterfaceStyle")
        return style?.lowercased() == "dark"
    }

    func updateResolvedTheme(syncBoxes: Bool = true) {
        switch settings.appearance {
        case "light":
            isDarkMode = false
        case "dark":
            isDarkMode = true
        default:
            isDarkMode = Self.macOSIsDark()
        }
        if syncBoxes {
            let themeName = isDarkMode ? "dark" : "light"
            Task {
                for b in boxes where b.isRunning {
                    await setTheme(uiPort: b.ui_port, theme: themeName)
                }
            }
        }
    }

    func toggleQuickTheme() {
        settings.appearance = isDarkMode ? "light" : "dark"
        updateResolvedTheme(syncBoxes: true)
    }

    func showToast(_ msg: String) {
        toast = msg
        lastError = nil
        Task {
            try? await Task.sleep(nanoseconds: 2_600_000_000)
            if self.toast == msg { self.toast = nil }
        }
    }

    func showError(_ msg: String) {
        lastError = msg
        Task {
            try? await Task.sleep(nanoseconds: 5_000_000_000)
            if self.lastError == msg { self.lastError = nil }
        }
    }

    func refresh() async {
        guard !isRefreshing else { return }
        isRefreshing = true
        defer { isRefreshing = false }

        let dockerBin = ShellRunner.dockerBinary
        let dRes = dockerBin == "/usr/bin/env"
            ? await ShellRunner.run("/usr/bin/env", ["docker", "info", "--format", "{{.ServerVersion}}"])
            : await ShellRunner.run(dockerBin, ["info", "--format", "{{.ServerVersion}}"])
        dockerOK = (dRes.code == 0)

        let res = await ShellRunner.runNai(["ls", "--json"])
        if res.code == 0, let data = res.stdout.data(using: .utf8),
           let decoded = try? JSONDecoder().decode([BoxItem].self, from: data) {
            boxes = decoded
        }

        // Check if any box needs human attention
        let attentionBoxes = boxes.filter { $0.needsAttention }
        onStatusChange?(!attentionBoxes.isEmpty)

        var newKeys: Set<String> = []
        for b in attentionBoxes {
            let key = "\(b.name)::\(b.message ?? "")"
            newKeys.insert(key)
            if !lastAlertKeys.contains(key), settings.autoPopOnAskHuman {
                onAutoPopBox?(b)
            }
        }
        lastAlertKeys = newKeys
    }

    func loadSnapshots(for box: String) async {
        let res = await ShellRunner.runNai(["snapshot", "ls", box, "--json"])
        if res.code == 0, let data = res.stdout.data(using: .utf8),
           let decoded = try? JSONDecoder().decode([SnapItem].self, from: data) {
            snapshotsByBox[box] = decoded
        }
    }

    func loadSecrets(for box: String) async {
        let res = await ShellRunner.runNai(["secret", "ls", box, "--json"])
        if res.code == 0, let data = res.stdout.data(using: .utf8),
           let decoded = try? JSONDecoder().decode([String].self, from: data) {
            secretsByBox[box] = decoded
        }
    }

    func setSecret(box: String, key: String, value: String, origin: String = "") async {
        var args = ["secret", "set", box, key, value]
        let cleanOrigin = origin.trimmingCharacters(in: .whitespacesAndNewlines)
        if !cleanOrigin.isEmpty {
            args += ["--origin", cleanOrigin]
        }
        let res = await ShellRunner.runNai(args)
        if res.code == 0 {
            showToast("Saved $secret:\(key) in Keychain")
            await loadSecrets(for: box)
        } else {
            showError(res.stderr)
        }
    }

    func removeSecret(box: String, key: String) async {
        let res = await ShellRunner.runNai(["secret", "rm", box, key])
        if res.code == 0 {
            showToast("Removed $secret:\(key)")
            await loadSecrets(for: box)
        }
    }

    func startColima() async {
        busyGlobal = "Starting Colima..."
        defer { busyGlobal = nil }
        let colimaBin = ShellRunner.colimaBinary
        let res = colimaBin == "/usr/bin/env"
            ? await ShellRunner.run("/usr/bin/env", ["colima", "start", "--cpu", "4", "--memory", "4"])
            : await ShellRunner.run(colimaBin, ["start", "--cpu", "4", "--memory", "4"])
        if res.code == 0 {
            showToast("Colima started")
            await refresh()
        } else {
            showError("Colima failed: \(res.stderr.prefix(120))")
        }
    }

    func upBox(name: String, mirror: String = "", mount: String = "", width: Int? = nil, height: Int? = nil) async -> BoxItem? {
        let clean = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return nil }
        busyBoxes.insert(clean)
        defer { busyBoxes.remove(clean) }

        var args = ["up", clean]
        let m = mirror.trimmingCharacters(in: .whitespacesAndNewlines)
        if !m.isEmpty { args += ["--mirror", m] }
        let mt = mount.trimmingCharacters(in: .whitespacesAndNewlines)
        if !mt.isEmpty { args += ["--mount", mt] }
        if let w = width, w > 0 { args += ["--width", "\(w)"] }
        if let h = height, h > 0 { args += ["--height", "\(h)"] }

        let res = await ShellRunner.runNai(args)
        await refresh()
        if res.code != 0 {
            showError("Failed to start \(clean): \(res.stderr.trimmingCharacters(in: .whitespacesAndNewlines))")
            return nil
        }
        showToast("Box \(clean) ready")
        return boxes.first(where: { $0.name == clean })
    }

    func stopBox(_ name: String) async {
        busyBoxes.insert(name)
        defer { busyBoxes.remove(name) }
        let res = await ShellRunner.runNai(["stop", name])
        await refresh()
        if res.code == 0 {
            showToast("Stopped \(name) (state saved)")
        } else {
            showError(res.stderr)
        }
    }

    func removeBox(_ name: String, rmData: Bool) async {
        busyBoxes.insert(name)
        defer { busyBoxes.remove(name) }
        var args = ["rm", name]
        if rmData { args.append("--rm-data") }
        let res = await ShellRunner.runNai(args)
        await refresh()
        if res.code == 0 {
            showToast(rmData ? "Deleted \(name) + data" : "Removed container \(name)")
        } else {
            showError(res.stderr)
        }
    }

    func cloneBox(src: String, dst: String) async -> BoxItem? {
        let cleanDst = dst.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanDst.isEmpty else { return nil }
        busyBoxes.insert(src)
        defer { busyBoxes.remove(src) }
        let res = await ShellRunner.runNai(["clone", src, cleanDst, "--start"])
        await refresh()
        if res.code == 0 {
            showToast("Cloned \(src) -> \(cleanDst)")
            return boxes.first(where: { $0.name == cleanDst })
        } else {
            showError(res.stderr.trimmingCharacters(in: .whitespacesAndNewlines))
            return nil
        }
    }

    func saveSnapshot(box: String, snapName: String) async {
        busyBoxes.insert(box)
        defer { busyBoxes.remove(box) }
        let res = await ShellRunner.runNai(["snapshot", "save", box, snapName])
        if res.code == 0 {
            showToast("Saved snapshot \(box)/\(snapName)")
            await loadSnapshots(for: box)
        } else {
            showError(res.stderr)
        }
    }

    func restoreSnapshot(box: String, snapName: String) async {
        busyBoxes.insert(box)
        defer { busyBoxes.remove(box) }
        let res = await ShellRunner.runNai(["snapshot", "restore", box, snapName])
        await refresh()
        if res.code == 0 {
            showToast("Restored \(box)/\(snapName)")
        } else {
            showError(res.stderr)
        }
    }

    func copyMCPCommand(for box: String) {
        let cmd = "claude mcp add nai -- nai mcp --box \(box)"
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(cmd, forType: .string)
        showToast("Copied MCP command for \(box)")
    }

    func openShellInTerminal(for box: String) {
        let bin = ShellRunner.naiBinary
        let script = """
        tell application "Terminal"
            activate
            do script "\(bin) sh \(box)"
        end tell
        """
        Task {
            _ = await ShellRunner.run("/usr/bin/osascript", ["-e", script])
        }
    }

    // --- Direct HTTP control calls to naid inside box ---

    func setMode(uiPort: Int, mode: String, note: String = "") async {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/mode") else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: ["mode": mode, "note": note])
        _ = try? await URLSession.shared.data(for: req)
        await refresh()
    }

    func launchApp(uiPort: Int, app: String) async {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/launch") else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: ["app": app])
        _ = try? await URLSession.shared.data(for: req)
    }

    func sendClipboard(uiPort: Int, text: String, paste: Bool = false) async {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/clipboard") else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.timeoutInterval = 4
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: ["text": text, "paste": paste])
        _ = try? await URLSession.shared.data(for: req)
    }

    func readClipboard(uiPort: Int) async -> String? {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/clipboard") else { return nil }
        var req = URLRequest(url: url)
        req.timeoutInterval = 3
        guard let (data, _) = try? await URLSession.shared.data(for: req),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let text = obj["text"] as? String else { return nil }
        return text
    }

    func sendKey(uiPort: Int, combo: String) async {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/input") else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.timeoutInterval = 3
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: ["op": "key", "combo": combo, "force": true])
        _ = try? await URLSession.shared.data(for: req)
    }

    func restartBrowser(uiPort: Int) async {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/restart-browser") else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        _ = try? await URLSession.shared.data(for: req)
        showToast("Restarting Chromium...")
    }

    func setTheme(uiPort: Int, theme: String) async {
        guard let url = URL(string: "http://127.0.0.1:\(uiPort)/api/theme") else { return }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: ["theme": theme])
        _ = try? await URLSession.shared.data(for: req)
    }
}

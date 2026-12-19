import Foundation

struct BoxItem: Identifiable, Codable, Equatable {
    var id: String { name }
    let name: String
    let status: String // "running" | "stopped"
    let ui_port: Int
    let cdp_port: Int
    let mirror_ports: [String]?
    let mounts: [String]?
    let width: Int
    let height: Int
    let mode: String?    // "agent" | "human"
    let message: String? // ask_human reason

    var isRunning: Bool { status == "running" }
    var isHuman: Bool { isRunning && mode == "human" }
    var needsAttention: Bool { isHuman && !(message ?? "").isEmpty }
    var mirrorSummary: String {
        guard let m = mirror_ports, !m.isEmpty else { return "" }
        return ":" + m.joined(separator: ",:")
    }
}

struct SnapItem: Identifiable, Codable, Equatable {
    var id: String { "\(box)/\(name)" }
    let box: String
    let name: String
    let size_mb: Double
    let mod_time: String
}

final class AppSettings: ObservableObject {
    @Published var defaultWidth: Int {
        didSet { UserDefaults.standard.set(defaultWidth, forKey: "nai.defaultWidth") }
    }
    @Published var defaultHeight: Int {
        didSet { UserDefaults.standard.set(defaultHeight, forKey: "nai.defaultHeight") }
    }
    @Published var defaultMirror: String {
        didSet { UserDefaults.standard.set(defaultMirror, forKey: "nai.defaultMirror") }
    }
    @Published var autoPopOnAskHuman: Bool {
        didSet { UserDefaults.standard.set(autoPopOnAskHuman, forKey: "nai.autoPopOnAskHuman") }
    }
    @Published var appearance: String { // "system" | "light" | "dark"
        didSet { UserDefaults.standard.set(appearance, forKey: "nai.appearance") }
    }

    init() {
        let ud = UserDefaults.standard
        let w = ud.integer(forKey: "nai.defaultWidth")
        let h = ud.integer(forKey: "nai.defaultHeight")
        self.defaultWidth = w > 0 ? w : 1280
        self.defaultHeight = h > 0 ? h : 800
        self.defaultMirror = ud.string(forKey: "nai.defaultMirror") ?? "3000"
        if ud.object(forKey: "nai.autoPopOnAskHuman") == nil {
            self.autoPopOnAskHuman = true
        } else {
            self.autoPopOnAskHuman = ud.bool(forKey: "nai.autoPopOnAskHuman")
        }
        self.appearance = ud.string(forKey: "nai.appearance") ?? "system"
    }

    var resolutionKey: String {
        get { "\(defaultWidth)x\(defaultHeight)" }
        set {
            let parts = newValue.split(separator: "x")
            if parts.count == 2, let w = Int(parts[0]), let h = Int(parts[1]) {
                defaultWidth = w
                defaultHeight = h
            }
        }
    }
}

enum ShellRunner {
    static let home = FileManager.default.homeDirectoryForCurrentUser.path

    static var enrichedEnv: [String: String] {
        var env = ProcessInfo.processInfo.environment
        let extra = "\(home)/.local/bin:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
        if let existing = env["PATH"], !existing.isEmpty {
            env["PATH"] = extra + ":" + existing
        } else {
            env["PATH"] = extra
        }
        env["HOME"] = home
        return env
    }

    static func findBinary(_ name: String) -> String {
        let candidates = [
            "\(home)/.local/bin/\(name)",
            "/opt/homebrew/bin/\(name)",
            "/usr/local/bin/\(name)",
            "\(home)/.orbstack/bin/\(name)",
            "/Applications/Docker.app/Contents/Resources/bin/\(name)",
            "/usr/bin/\(name)",
        ]
        for c in candidates where FileManager.default.isExecutableFile(atPath: c) {
            return c
        }
        return "/usr/bin/env"
    }

    static var naiBinary: String {
        let found = findBinary("nai")
        return found == "/usr/bin/env" ? "\(home)/.local/bin/nai" : found
    }

    static var dockerBinary: String { findBinary("docker") }
    static var colimaBinary: String { findBinary("colima") }

    struct Output {
        let code: Int32
        let stdout: String
        let stderr: String
    }

    static func run(_ executable: String, _ args: [String]) async -> Output {
        await withCheckedContinuation { cont in
            DispatchQueue.global(qos: .userInitiated).async {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: executable)
                p.arguments = args
                p.environment = enrichedEnv

                let outPipe = Pipe()
                let errPipe = Pipe()
                p.standardOutput = outPipe
                p.standardError = errPipe

                do {
                    try p.run()
                    let outData = outPipe.fileHandleForReading.readDataToEndOfFile()
                    let errData = errPipe.fileHandleForReading.readDataToEndOfFile()
                    p.waitUntilExit()
                    cont.resume(returning: Output(
                        code: p.terminationStatus,
                        stdout: String(data: outData, encoding: .utf8) ?? "",
                        stderr: String(data: errData, encoding: .utf8) ?? ""
                    ))
                } catch {
                    cont.resume(returning: Output(code: -1, stdout: "", stderr: error.localizedDescription))
                }
            }
        }
    }

    static func runNai(_ args: [String]) async -> Output {
        await run(naiBinary, args)
    }
}

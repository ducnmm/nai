import AppKit
import SwiftUI
import WebKit

@MainActor
final class MirrorWebBridge: ObservableObject {
    weak var webView: WKWebView?

    func pasteText(_ text: String) {
        if let data = try? JSONSerialization.data(withJSONObject: [text]),
           let json = String(data: data, encoding: .utf8) {
            webView?.evaluateJavaScript("window.__naiPaste && window.__naiPaste((\(json))[0])")
        }
    }

    func focusCanvas() {
        webView?.evaluateJavaScript("window.__naiFocus && window.__naiFocus()")
    }
}

final class ClipboardMessageHandler: NSObject, WKScriptMessageHandler {
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.name == "naiClipboard", let text = message.body as? String, !text.isEmpty else { return }
        let pb = NSPasteboard.general
        if pb.string(forType: .string) != text {
            pb.clearContents()
            pb.setString(text, forType: .string)
        }
    }
}

struct VNCWebView: NSViewRepresentable {
    let url: URL
    let bridge: MirrorWebBridge

    func makeCoordinator() -> ClipboardMessageHandler {
        ClipboardMessageHandler()
    }

    func makeNSView(context: Context) -> WKWebView {
        let cfg = WKWebViewConfiguration()
        cfg.userContentController.add(context.coordinator, name: "naiClipboard")
        let wv = WKWebView(frame: .zero, configuration: cfg)
        wv.setValue(false, forKey: "drawsBackground")
        bridge.webView = wv
        wv.load(URLRequest(url: url))
        return wv
    }

    func updateNSView(_ nsView: WKWebView, context: Context) {
        bridge.webView = nsView
        if nsView.url?.host != url.host || nsView.url?.port != url.port {
            nsView.load(URLRequest(url: url))
        }
    }

    static func dismantleNSView(_ nsView: WKWebView, coordinator: ClipboardMessageHandler) {
        nsView.configuration.userContentController.removeScriptMessageHandler(forName: "naiClipboard")
    }
}

// Thin invisible drag handle: drag moves frameless window, double-click toggles Compact <-> Max-Fit
final class DragHandleNSView: NSView {
    var onDoubleClick: (() -> Void)?

    override func mouseDown(with event: NSEvent) {
        if event.clickCount == 2 {
            onDoubleClick?()
            return
        }
        window?.performDrag(with: event)
    }
}

struct DragHandle: NSViewRepresentable {
    let onDoubleClick: (() -> Void)?

    func makeNSView(context: Context) -> DragHandleNSView {
        let v = DragHandleNSView()
        v.onDoubleClick = onDoubleClick
        return v
    }

    func updateNSView(_ nsView: DragHandleNSView, context: Context) {
        nsView.onDoubleClick = onDoubleClick
    }
}

@MainActor
final class MirrorViewModel: ObservableObject {
    @Published var railOpen: Bool = false
    @Published var toast: String? = nil
    @Published var isExpanded: Bool = false
    @Published var hoveredBtn: String? = nil

    private var closeTask: Task<Void, Never>?

    func setHoveringEdge(_ hovering: Bool) {
        closeTask?.cancel()
        if hovering {
            withAnimation(.spring(response: 0.24, dampingFraction: 0.82)) {
                railOpen = true
            }
        } else {
            closeTask = Task {
                try? await Task.sleep(nanoseconds: 220_000_000)
                guard !Task.isCancelled else { return }
                withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                    railOpen = false
                    hoveredBtn = nil
                }
            }
        }
    }
}

struct MirrorWindowView: View {
    let boxName: String
    @ObservedObject var manager: BoxManager
    let onClose: () -> Void
    let onMinimize: () -> Void
    let onToggleZoom: () -> Bool

    @StateObject private var bridge = MirrorWebBridge()
    @StateObject private var vm = MirrorViewModel()

    private var box: BoxItem? {
        manager.boxes.first(where: { $0.name == boxName })
    }

    private var isDark: Bool { manager.isDarkMode }

    var body: some View {
        ZStack {
            // 1. 100% pure edge-to-edge virtual display (NO titlebar, NO clipping, NO black bars)
            if let b = box, b.isRunning, let url = URL(string: "http://127.0.0.1:\(b.ui_port)/?embed=1") {
                VNCWebView(url: url, bridge: bridge)
            } else {
                stoppedPlaceholder
            }

            // 2. Invisible 10px top edge strip: drag moves window, double-click toggles Compact <-> Max-Fit
            VStack(spacing: 0) {
                DragHandle {
                    vm.isExpanded = onToggleZoom()
                }
                .frame(height: 10)
                Spacer()
            }

            // 3. Minimal floating alert pill only when agent calls ask_human
            if let b = box, b.needsAttention, let msg = b.message {
                VStack {
                    HStack(spacing: 6) {
                        Circle().fill(Color.orange).frame(width: 7, height: 7)
                        Text(msg)
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(isDark ? Color.white : Color(red: 0.08, green: 0.10, blue: 0.15))
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background((isDark ? Color(red: 0.10, green: 0.11, blue: 0.15) : Color.white).opacity(0.90), in: Capsule())
                    .overlay(Capsule().stroke(Color.orange.opacity(0.65), lineWidth: 1))
                    .shadow(color: .black.opacity(0.25), radius: 10, y: 4)
                    .padding(.top, 12)
                    Spacer()
                }
            }

            // 4. Sleek VisionOS / Dynamic-Island vertical edge dock (middle-right)
            HStack {
                Spacer()
                sideEdgeDock
            }

            // 5. Subtle bottom toast
            if let toast = vm.toast {
                VStack {
                    Spacer()
                    Text(toast)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(isDark ? Color.white : Color(red: 0.08, green: 0.10, blue: 0.15))
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .background((isDark ? Color(red: 0.10, green: 0.11, blue: 0.15) : Color.white).opacity(0.90), in: Capsule())
                        .overlay(Capsule().stroke((isDark ? Color.white : Color.black).opacity(0.14), lineWidth: 0.75))
                        .shadow(color: .black.opacity(0.22), radius: 8, y: 3)
                        .padding(.bottom, 16)
                }
                .transition(.opacity)
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .stroke((isDark ? Color.white : Color.black).opacity(0.15), lineWidth: 1)
                .allowsHitTesting(false)
        )
        .preferredColorScheme(isDark ? .dark : .light)
    }

    private var sideEdgeDock: some View {
        let isHuman = box?.isHuman ?? false
        let needsAttention = box?.needsAttention ?? false
        let ink: Color = isDark ? .white : Color(red: 0.10, green: 0.12, blue: 0.18)

        return ZStack(alignment: .trailing) {
            if vm.railOpen {
                // Expanded floating vertical glass rail (adapts to Light & Dark mode!)
                VStack(spacing: 6) {
                    // Top tiny drag grip (drag rail to move window!)
                    ZStack {
                        Capsule()
                            .fill(ink.opacity(0.24))
                            .frame(width: 16, height: 3)
                        DragHandle(onDoubleClick: {
                            vm.isExpanded = onToggleZoom()
                        })
                    }
                    .frame(width: 34, height: 12)
                    .help("Drag to move · Double-click to zoom")

                    if let b = box, b.isRunning {
                        // Primary Agent <-> Human toggle circle
                        if b.isHuman {
                            railPrimaryButton(
                                id: "mode",
                                symbol: "checkmark",
                                fill: Color(red: 0.18, green: 0.82, blue: 0.44),
                                fg: .black,
                                help: "Hand Back to Agent"
                            ) {
                                Task { await manager.setMode(uiPort: b.ui_port, mode: "agent", note: "") }
                                vm.setHoveringEdge(false)
                            }
                        } else {
                            railPrimaryButton(
                                id: "mode",
                                symbol: "hand.raised.fill",
                                fill: Color(red: 0.98, green: 0.62, blue: 0.12),
                                fg: .black,
                                help: "Take Over (Human Control)"
                            ) {
                                Task {
                                    await manager.setMode(uiPort: b.ui_port, mode: "human")
                                    bridge.focusCanvas()
                                }
                                vm.setHoveringEdge(false)
                            }
                        }

                        railDivider

                        railIconButton(
                            id: "zoom",
                            symbol: vm.isExpanded ? "arrow.down.right.and.arrow.up.left" : "arrow.up.left.and.arrow.down.right",
                            help: vm.isExpanded ? "Compact Size" : "Fit Screen"
                        ) {
                            vm.isExpanded = onToggleZoom()
                        }

                        railIconButton(id: "term", symbol: "terminal", help: "Open Terminal") {
                            Task { await manager.launchApp(uiPort: b.ui_port, app: "terminal") }
                        }

                        railIconButton(id: "paste", symbol: "doc.on.clipboard", help: "Paste Mac Clipboard (⌘V)") {
                            if let clip = NSPasteboard.general.string(forType: .string), !clip.isEmpty {
                                Task {
                                    await manager.sendClipboard(uiPort: b.ui_port, text: clip, paste: true)
                                    bridge.pasteText(clip)
                                    flashToast("Pasted from Mac")
                                }
                            } else {
                                flashToast("Clipboard empty")
                            }
                        }

                        railIconButton(id: "snap", symbol: "camera", help: "Quick Snapshot") {
                            let df = DateFormatter()
                            df.dateFormat = "MMdd-HHmm"
                            let snap = "snap-\(df.string(from: Date()))"
                            Task {
                                await manager.saveSnapshot(box: b.name, snapName: snap)
                                flashToast("Saved \(snap)")
                            }
                        }

                        railIconButton(id: "theme", symbol: isDark ? "sun.max" : "moon", help: isDark ? "Switch to Light Mode" : "Switch to Dark Mode") {
                            manager.toggleQuickTheme()
                        }

                        railIconButton(id: "reload", symbol: "arrow.clockwise", help: "Restart Chromium") {
                            Task {
                                await manager.restartBrowser(uiPort: b.ui_port)
                                flashToast("Restarting browser…")
                            }
                        }

                        railDivider
                    }

                    railIconButton(id: "close", symbol: "xmark", tint: ink.opacity(0.65), help: "Close Window (⌘W)") {
                        onClose()
                    }
                }
                .padding(.vertical, 8)
                .padding(.horizontal, 6)
                .background(
                    RoundedRectangle(cornerRadius: 22, style: .continuous)
                        .fill(.ultraThinMaterial)
                        .background(
                            RoundedRectangle(cornerRadius: 22, style: .continuous)
                                .fill(isDark
                                      ? Color(red: 0.09, green: 0.10, blue: 0.14).opacity(0.76)
                                      : Color.white.opacity(0.80))
                        )
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 22, style: .continuous)
                        .stroke(
                            LinearGradient(
                                colors: [ink.opacity(isDark ? 0.24 : 0.16), ink.opacity(0.06)],
                                startPoint: .top,
                                endPoint: .bottom
                            ),
                            lineWidth: 0.8
                        )
                )
                .shadow(color: .black.opacity(isDark ? 0.45 : 0.20), radius: 16, x: -2, y: 6)
                .padding(.trailing, 10)
                .transition(.asymmetric(
                    insertion: .scale(scale: 0.82, anchor: .trailing).combined(with: .opacity),
                    removal: .scale(scale: 0.88, anchor: .trailing).combined(with: .opacity)
                ))
            } else {
                // Collapsed whisper-thin Apple edge indicator pill (5x44) with generous 24px hover hit zone
                ZStack(alignment: .trailing) {
                    Color.clear.frame(width: 24, height: 76)
                    Capsule()
                        .fill(isHuman || needsAttention
                              ? Color(red: 0.98, green: 0.62, blue: 0.12).opacity(0.92)
                              : ink.opacity(isDark ? 0.45 : 0.35))
                        .frame(width: 5, height: 44)
                        .shadow(color: (isHuman ? Color.orange : Color.black).opacity(0.35), radius: 4)
                        .padding(.trailing, 6)
                }
                .contentShape(Rectangle())
                .transition(.opacity)
            }
        }
        .onHover { hovering in
            vm.setHoveringEdge(hovering)
        }
    }

    private var railDivider: some View {
        Rectangle()
            .fill((isDark ? Color.white : Color.black).opacity(0.12))
            .frame(width: 18, height: 1)
            .padding(.vertical, 2)
    }

    private func railPrimaryButton(id: String, symbol: String, fill: Color, fg: Color, help: String, action: @escaping () -> Void) -> some View {
        let isHov = vm.hoveredBtn == id
        return Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 13, weight: .bold))
                .foregroundStyle(fg)
                .frame(width: 30, height: 30)
                .background(fill, in: Circle())
                .scaleEffect(isHov ? 1.08 : 1.0)
                .shadow(color: fill.opacity(0.4), radius: isHov ? 6 : 2)
        }
        .buttonStyle(.plain)
        .onHover { h in
            withAnimation(.easeOut(duration: 0.12)) {
                vm.hoveredBtn = h ? id : (vm.hoveredBtn == id ? nil : vm.hoveredBtn)
            }
        }
        .help(help)
    }

    private func railIconButton(id: String, symbol: String, tint: Color? = nil, help: String, action: @escaping () -> Void) -> some View {
        let isHov = vm.hoveredBtn == id
        let baseInk = tint ?? (isDark ? Color.white : Color(red: 0.10, green: 0.12, blue: 0.18))
        return Button(action: action) {
            Image(systemName: symbol)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(isHov ? (isDark ? Color.white : Color.black) : baseInk.opacity(0.88))
                .frame(width: 30, height: 30)
                .background(isHov ? (isDark ? Color.white : Color.black).opacity(0.14) : Color.clear, in: Circle())
        }
        .buttonStyle(.plain)
        .onHover { h in
            withAnimation(.easeOut(duration: 0.12)) {
                vm.hoveredBtn = h ? id : (vm.hoveredBtn == id ? nil : vm.hoveredBtn)
            }
        }
        .help(help)
    }

    private var stoppedPlaceholder: some View {
        ZStack {
            Color(nsColor: NSColor(red: 0.08, green: 0.09, blue: 0.12, alpha: 1))
            VStack(spacing: 12) {
                Image(systemName: "power")
                    .font(.system(size: 30))
                    .foregroundStyle(.secondary)
                Text("Box \"\(boxName)\" is stopped")
                    .font(.headline)
                Button {
                    Task { _ = await manager.upBox(name: boxName) }
                } label: {
                    Label("Start \(boxName)", systemImage: "play.fill")
                }
                .buttonStyle(.borderedProminent)
            }
        }
    }

    private func flashToast(_ msg: String) {
        vm.toast = msg
        Task {
            try? await Task.sleep(nanoseconds: 1_800_000_000)
            if vm.toast == msg { vm.toast = nil }
        }
    }
}

// Pure borderless resizable NSWindow: contentRect == window.frame to the exact pixel (ZERO top clipping!)
final class FramelessMirrorWindow: NSWindow {
    var onShortcut: ((String) -> Void)?

    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { true }

    override func performClose(_ sender: Any?) {
        close()
    }

    override func performMiniaturize(_ sender: Any?) {
        miniaturize(sender)
    }

    override func performKeyEquivalent(with event: NSEvent) -> Bool {
        let mods = event.modifierFlags.intersection(.deviceIndependentFlagsMask)
        let key = event.charactersIgnoringModifiers?.lowercased() ?? ""
        if mods == .command {
            switch key {
            case "v":
                onShortcut?("paste")
                return true
            case "c":
                onShortcut?("copy")
                return true
            case "x":
                onShortcut?("cut")
                return true
            case "a":
                onShortcut?("select_all")
                return true
            case "z":
                onShortcut?("undo")
                return true
            default:
                break
            }
        } else if mods == [.command, .shift], key == "z" {
            onShortcut?("redo")
            return true
        }
        return super.performKeyEquivalent(with: event)
    }
}

@MainActor
final class MirrorWindowManager: NSObject, NSWindowDelegate {
    private var windows: [String: NSWindow] = [:]
    private var expandedState: [String: Bool] = [:]
    private var boxAspect: [String: CGSize] = [:]
    private var windowManagerRef: BoxManager?

    private func compactFrame(aspect: CGSize, on screen: NSScreen) -> NSRect {
        let vf = screen.visibleFrame
        let ratio = aspect.width / max(aspect.height, 1)
        var w: CGFloat = min(896, vf.width * 0.62)
        var h: CGFloat = floor(w / ratio)
        if h > vf.height * 0.68 {
            h = floor(vf.height * 0.68)
            w = floor(h * ratio)
        }
        let x = vf.midX - w / 2
        let y = vf.midY - h / 2
        return NSRect(x: floor(x), y: floor(y), width: w, height: h)
    }

    private func maxFitFrame(aspect: CGSize, on screen: NSScreen) -> NSRect {
        let vf = screen.visibleFrame.insetBy(dx: 24, dy: 20)
        let ratio = aspect.width / max(aspect.height, 1)
        var w: CGFloat
        var h: CGFloat
        if vf.width / vf.height > ratio {
            h = floor(vf.height)
            w = floor(h * ratio)
        } else {
            w = floor(vf.width)
            h = floor(w / ratio)
        }
        let x = vf.midX - w / 2
        let y = vf.midY - h / 2
        return NSRect(x: floor(x), y: floor(y), width: w, height: h)
    }

    @discardableResult
    func toggleZoom(boxName: String) -> Bool {
        guard let win = windows[boxName],
              let screen = win.screen ?? NSScreen.main,
              let aspect = boxAspect[boxName] else { return false }
        let nextExpanded = !(expandedState[boxName] ?? false)
        let target = nextExpanded ? maxFitFrame(aspect: aspect, on: screen) : compactFrame(aspect: aspect, on: screen)
        expandedState[boxName] = nextExpanded
        win.setFrame(target, display: true, animate: true)
        return nextExpanded
    }

    func open(box: BoxItem, manager: BoxManager) {
        if NSApp.activationPolicy() != .regular {
            NSApp.setActivationPolicy(.regular)
        }
        if let existing = windows[box.name] {
            existing.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
            return
        }

        let aspect = CGSize(width: max(box.width, 640), height: max(box.height, 400))
        boxAspect[box.name] = aspect
        expandedState[box.name] = false

        let screen = NSScreen.main ?? NSScreen.screens[0]
        let initialFrame = compactFrame(aspect: aspect, on: screen)

        let win = FramelessMirrorWindow(
            contentRect: initialFrame,
            styleMask: [.borderless, .resizable],
            backing: .buffered,
            defer: false
        )
        win.title = "nai — \(box.name)"
        win.isOpaque = false
        win.backgroundColor = .clear
        win.hasShadow = true
        win.contentAspectRatio = aspect
        win.minSize = NSSize(width: 640, height: floor(640 / (aspect.width / aspect.height)))
        win.collectionBehavior = [.managed, .participatesInCycle]
        win.isReleasedWhenClosed = false
        win.delegate = self
        self.windowManagerRef = manager

        let boxName = box.name
        win.onShortcut = { [weak self] action in
            Task { @MainActor in
                await self?.handleShortcut(action, boxName: boxName)
            }
        }

        let content = MirrorWindowView(
            boxName: box.name,
            manager: manager,
            onClose: { [weak win] in win?.close() },
            onMinimize: { [weak win] in win?.miniaturize(nil) },
            onToggleZoom: { [weak self] in self?.toggleZoom(boxName: box.name) ?? false }
        )

        win.contentViewController = NSHostingController(rootView: content)
        windows[box.name] = win
        win.setFrame(initialFrame, display: true)
        win.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        Task {
            await manager.setTheme(uiPort: box.ui_port, theme: manager.isDarkMode ? "dark" : "light")
            if let clip = NSPasteboard.general.string(forType: .string), !clip.isEmpty {
                await manager.sendClipboard(uiPort: box.ui_port, text: clip, paste: false)
            }
        }
    }

    private func handleShortcut(_ action: String, boxName: String) async {
        guard let manager = windowManagerRef,
              let box = manager.boxes.first(where: { $0.name == boxName }),
              box.isRunning else { return }
        switch action {
        case "paste":
            if let clip = NSPasteboard.general.string(forType: .string), !clip.isEmpty {
                await manager.sendClipboard(uiPort: box.ui_port, text: clip, paste: true)
            } else {
                await manager.sendKey(uiPort: box.ui_port, combo: "smart_paste")
            }
        case "copy":
            await manager.sendKey(uiPort: box.ui_port, combo: "smart_copy")
            try? await Task.sleep(nanoseconds: 100_000_000)
            if let text = await manager.readClipboard(uiPort: box.ui_port), !text.isEmpty {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(text, forType: .string)
            }
        case "cut":
            await manager.sendKey(uiPort: box.ui_port, combo: "smart_cut")
            try? await Task.sleep(nanoseconds: 100_000_000)
            if let text = await manager.readClipboard(uiPort: box.ui_port), !text.isEmpty {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(text, forType: .string)
            }
        case "select_all":
            await manager.sendKey(uiPort: box.ui_port, combo: "ctrl+a")
        case "undo":
            await manager.sendKey(uiPort: box.ui_port, combo: "ctrl+z")
        case "redo":
            await manager.sendKey(uiPort: box.ui_port, combo: "ctrl+shift+z")
        default:
            break
        }
    }

    func windowDidBecomeKey(_ notification: Notification) {
        guard let win = notification.object as? NSWindow,
              let manager = windowManagerRef else { return }
        for (name, w) in windows where w === win {
            guard let box = manager.boxes.first(where: { $0.name == name }), box.isRunning else { return }
            if let clip = NSPasteboard.general.string(forType: .string), !clip.isEmpty {
                Task { await manager.sendClipboard(uiPort: box.ui_port, text: clip, paste: false) }
            }
            break
        }
    }

    func windowWillClose(_ notification: Notification) {
        guard let win = notification.object as? NSWindow else { return }
        for (k, v) in windows where v === win {
            windows.removeValue(forKey: k)
            expandedState.removeValue(forKey: k)
            boxAspect.removeValue(forKey: k)
            break
        }
        if windows.isEmpty {
            NSApp.setActivationPolicy(.accessory)
        }
    }

    func focusAnyWindow() {
        if let win = windows.values.first {
            win.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
        }
    }
}

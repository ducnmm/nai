import AppKit
import SwiftUI

@main
@MainActor
final class NaiAppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private var statusItem: NSStatusItem!
    private var menu: NSMenu!
    private let manager = BoxManager()
    private let windowManager = MirrorWindowManager()

    static func main() {
        let app = NSApplication.shared
        let delegate = NaiAppDelegate()
        app.delegate = delegate
        app.setActivationPolicy(.accessory)
        app.run()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        setupMainMenu()

        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        updateMenuBarIcon(needsAttention: false)

        menu = NSMenu()
        menu.delegate = self
        statusItem.menu = menu

        manager.onStatusChange = { [weak self] needsAttention in
            self?.updateMenuBarIcon(needsAttention: needsAttention)
        }
        manager.onAutoPopBox = { [weak self] box in
            guard let self else { return }
            self.windowManager.open(box: box, manager: self.manager)
        }
        DistributedNotificationCenter.default().addObserver(
            forName: NSNotification.Name("AppleInterfaceThemeChangedNotification"),
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor in
                self?.manager.updateResolvedTheme(syncBoxes: true)
            }
        }
        manager.startPolling()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        windowManager.focusAnyWindow()
        return true
    }

    // Handle `nai://open/<box>` URL scheme (called by `nai open <box>`)
    func application(_ application: NSApplication, open urls: [URL]) {
        for u in urls where u.scheme == "nai" && u.host == "open" {
            let boxName = u.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
            guard !boxName.isEmpty else { continue }
            openOrStartBox(named: boxName)
        }
    }

    private func updateMenuBarIcon(needsAttention: Bool) {
        guard let btn = statusItem?.button else { return }
        let symbolName = needsAttention ? "hand.raised.fill" : "macwindow.on.rectangle"
        let cfg = NSImage.SymbolConfiguration(pointSize: 14, weight: .medium)
        if let img = NSImage(systemSymbolName: symbolName, accessibilityDescription: "nai")?.withSymbolConfiguration(cfg) {
            if needsAttention {
                img.isTemplate = false
                btn.image = img
                btn.contentTintColor = .systemOrange
            } else {
                img.isTemplate = true
                btn.image = img
                btn.contentTintColor = nil
            }
        }
        btn.title = needsAttention ? " !" : ""
    }

    // MARK: - Native NSMenu

    func menuWillOpen(_ menu: NSMenu) {
        rebuildMenu()
        Task { @MainActor in
            await manager.refresh()
            for b in manager.boxes {
                await manager.loadSnapshots(for: b.name)
                await manager.loadSecrets(for: b.name)
            }
        }
    }

    private func dotImage(color: NSColor) -> NSImage? {
        let cfg = NSImage.SymbolConfiguration(pointSize: 7, weight: .bold)
            .applying(.init(paletteColors: [color]))
        let img = NSImage(systemSymbolName: "circle.fill", accessibilityDescription: nil)?
            .withSymbolConfiguration(cfg)
        img?.isTemplate = false
        return img
    }

    private func rebuildMenu() {
        menu.removeAllItems()

        // 1. Boxes — each box directly contains Open Screen + Stop/Start/Snapshot/Delete (no redundant Manage menu!)
        if manager.boxes.isEmpty {
            let empty = NSMenuItem(title: "No boxes yet", action: nil, keyEquivalent: "")
            empty.isEnabled = false
            menu.addItem(empty)
        } else {
            for box in manager.boxes {
                var title = box.name
                if box.needsAttention {
                    title += " — Needs You"
                } else if box.isRunning {
                    title += box.mirrorSummary.isEmpty ? "" : "  (\(box.mirrorSummary))"
                } else {
                    title += "  (Stopped)"
                }
                let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
                if box.needsAttention {
                    item.image = dotImage(color: .systemOrange)
                } else if box.isRunning {
                    item.image = dotImage(color: .systemGreen)
                } else {
                    item.image = dotImage(color: .tertiaryLabelColor)
                }
                item.submenu = buildBoxSubmenu(box)
                menu.addItem(item)
            }
        }

        menu.addItem(.separator())

        let newItem = NSMenuItem(title: "New Box…", action: #selector(handleNewBox), keyEquivalent: "n")
        newItem.target = self
        menu.addItem(newItem)

        // 2. Settings submenu
        let settingsItem = NSMenuItem(title: "Settings", action: nil, keyEquivalent: "")
        settingsItem.submenu = buildSettingsSubmenu()
        menu.addItem(settingsItem)

        // Docker / Colima status
        if manager.dockerOK {
            let d = NSMenuItem(title: "Docker: Running", action: nil, keyEquivalent: "")
            d.isEnabled = false
            menu.addItem(d)
        } else {
            let d = NSMenuItem(title: "Start Colima…", action: #selector(handleStartColima), keyEquivalent: "")
            d.target = self
            menu.addItem(d)
        }

        menu.addItem(.separator())

        let quitItem = NSMenuItem(title: "Quit Nai", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        menu.addItem(quitItem)
    }

    private func buildBoxSubmenu(_ box: BoxItem) -> NSMenu {
        let sub = NSMenu()

        let openItem = NSMenuItem(title: box.isRunning ? "Open Screen" : "Start & Open Screen", action: #selector(handleOpenBox(_:)), keyEquivalent: "")
        openItem.target = self
        openItem.representedObject = box.name
        sub.addItem(openItem)

        if box.isRunning {
            let stopItem = NSMenuItem(title: "Stop", action: #selector(handleStopBox(_:)), keyEquivalent: "")
            stopItem.target = self
            stopItem.representedObject = box.name
            sub.addItem(stopItem)
        } else {
            let startItem = NSMenuItem(title: "Start", action: #selector(handleStartBox(_:)), keyEquivalent: "")
            startItem.target = self
            startItem.representedObject = box.name
            sub.addItem(startItem)
        }

        sub.addItem(.separator())

        let mcpItem = NSMenuItem(title: "Copy MCP Command", action: #selector(handleCopyMCP(_:)), keyEquivalent: "")
        mcpItem.target = self
        mcpItem.representedObject = box.name
        sub.addItem(mcpItem)

        if box.isRunning {
            let shItem = NSMenuItem(title: "Open Bash Shell", action: #selector(handleOpenShell(_:)), keyEquivalent: "")
            shItem.target = self
            shItem.representedObject = box.name
            sub.addItem(shItem)
        }

        sub.addItem(.separator())

        let cloneItem = NSMenuItem(title: "Clone Box…", action: #selector(handleCloneBox(_:)), keyEquivalent: "")
        cloneItem.target = self
        cloneItem.representedObject = box.name
        sub.addItem(cloneItem)

        let saveSnap = NSMenuItem(title: "Save Snapshot…", action: #selector(handleSaveSnapshot(_:)), keyEquivalent: "")
        saveSnap.target = self
        saveSnap.representedObject = box.name
        sub.addItem(saveSnap)

        let restoreItem = NSMenuItem(title: "Restore Snapshot", action: nil, keyEquivalent: "")
        let restoreMenu = NSMenu()
        let snaps = manager.snapshotsByBox[box.name] ?? []
        if snaps.isEmpty {
            let none = NSMenuItem(title: "No snapshots", action: nil, keyEquivalent: "")
            none.isEnabled = false
            restoreMenu.addItem(none)
        } else {
            for s in snaps {
                let si = NSMenuItem(
                    title: String(format: "%@ (%.1f MB)", s.name, s.size_mb),
                    action: #selector(handleRestoreSnapshot(_:)),
                    keyEquivalent: ""
                )
                si.target = self
                si.representedObject = [box.name, s.name]
                restoreMenu.addItem(si)
            }
        }
        restoreItem.submenu = restoreMenu
        sub.addItem(restoreItem)

        sub.addItem(.separator())

        // Blind Secrets submenu ($secret:<key>)
        let secretsItem = NSMenuItem(title: "Secrets ($secret:…)", action: nil, keyEquivalent: "")
        let secretsMenu = NSMenu()
        let addSec = NSMenuItem(title: "Add Secret…", action: #selector(handleAddSecret(_:)), keyEquivalent: "")
        addSec.target = self
        addSec.representedObject = box.name
        secretsMenu.addItem(addSec)
        let keys = manager.secretsByBox[box.name] ?? []
        if !keys.isEmpty {
            secretsMenu.addItem(.separator())
            for k in keys {
                let ki = NSMenuItem(title: "Remove $secret:\(k)", action: #selector(handleRemoveSecret(_:)), keyEquivalent: "")
                ki.target = self
                ki.representedObject = [box.name, k]
                secretsMenu.addItem(ki)
            }
        }
        secretsItem.submenu = secretsMenu
        sub.addItem(secretsItem)

        sub.addItem(.separator())

        let delItem = NSMenuItem(title: "Delete Box…", action: #selector(handleDeleteBox(_:)), keyEquivalent: "")
        delItem.target = self
        delItem.representedObject = box.name
        sub.addItem(delItem)

        return sub
    }

    private func buildSettingsSubmenu() -> NSMenu {
        let sub = NSMenu()

        let appLabel: String = {
            switch manager.settings.appearance {
            case "light": return "Light"
            case "dark": return "Dark"
            default: return "System"
            }
        }()
        let themeItem = NSMenuItem(title: "Appearance (\(appLabel))", action: nil, keyEquivalent: "")
        let themeMenu = NSMenu()
        for (key, label) in [("system", "System (Auto)"), ("light", "Light"), ("dark", "Dark")] {
            let ti = NSMenuItem(title: label, action: #selector(handleSetAppearance(_:)), keyEquivalent: "")
            ti.target = self
            ti.representedObject = key
            ti.state = (manager.settings.appearance == key) ? .on : .off
            themeMenu.addItem(ti)
        }
        themeItem.submenu = themeMenu
        sub.addItem(themeItem)

        let autoPop = NSMenuItem(title: "Auto-open Screen on ask_human", action: #selector(handleToggleAutoPop), keyEquivalent: "")
        autoPop.target = self
        autoPop.state = manager.settings.autoPopOnAskHuman ? .on : .off
        sub.addItem(autoPop)

        let resItem = NSMenuItem(title: "Default Resolution (\(manager.settings.resolutionKey))", action: nil, keyEquivalent: "")
        let resMenu = NSMenu()
        for res in ["1280x800", "1440x900", "1920x1080"] {
            let ri = NSMenuItem(title: res, action: #selector(handleSetResolution(_:)), keyEquivalent: "")
            ri.target = self
            ri.representedObject = res
            ri.state = (manager.settings.resolutionKey == res) ? .on : .off
            resMenu.addItem(ri)
        }
        resItem.submenu = resMenu
        sub.addItem(resItem)

        let mirrorItem = NSMenuItem(title: "Default Mirror Ports (:\(manager.settings.defaultMirror))…", action: #selector(handleSetDefaultMirror), keyEquivalent: "")
        mirrorItem.target = self
        sub.addItem(mirrorItem)

        sub.addItem(.separator())

        let openDir = NSMenuItem(title: "Open ~/.nai Folder", action: #selector(handleOpenDataDir), keyEquivalent: "")
        openDir.target = self
        sub.addItem(openDir)

        return sub
    }

    // MARK: - Actions

    private func openOrStartBox(named name: String) {
        Task { @MainActor in
            await manager.refresh()
            if let box = manager.boxes.first(where: { $0.name == name }) {
                if box.isRunning {
                    windowManager.open(box: box, manager: manager)
                } else if let started = await manager.upBox(name: name) {
                    windowManager.open(box: started, manager: manager)
                }
            }
        }
    }

    @objc private func handleOpenBox(_ sender: NSMenuItem) {
        guard let name = sender.representedObject as? String else { return }
        openOrStartBox(named: name)
    }

    @objc private func handleStartBox(_ sender: NSMenuItem) {
        guard let name = sender.representedObject as? String else { return }
        Task { _ = await manager.upBox(name: name) }
    }

    @objc private func handleStopBox(_ sender: NSMenuItem) {
        guard let name = sender.representedObject as? String else { return }
        Task { await manager.stopBox(name) }
    }

    @objc private func handleCopyMCP(_ sender: NSMenuItem) {
        guard let name = sender.representedObject as? String else { return }
        manager.copyMCPCommand(for: name)
    }

    @objc private func handleOpenShell(_ sender: NSMenuItem) {
        guard let name = sender.representedObject as? String else { return }
        manager.openShellInTerminal(for: name)
    }

    @objc private func handleStartColima() {
        Task { await manager.startColima() }
    }

    @objc private func handleToggleAutoPop() {
        manager.settings.autoPopOnAskHuman.toggle()
    }

    @objc private func handleSetAppearance(_ sender: NSMenuItem) {
        guard let mode = sender.representedObject as? String else { return }
        manager.settings.appearance = mode
        manager.updateResolvedTheme(syncBoxes: true)
    }

    @objc private func handleSetResolution(_ sender: NSMenuItem) {
        guard let res = sender.representedObject as? String else { return }
        manager.settings.resolutionKey = res
    }

    @objc private func handleSetDefaultMirror() {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "Default Mirror Ports"
        alert.informativeText = "Comma-separated host localhost ports (e.g. 3000,8080):"
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 240, height: 24))
        field.stringValue = manager.settings.defaultMirror
        alert.accessoryView = field
        alert.addButton(withTitle: "Save")
        alert.addButton(withTitle: "Cancel")
        if alert.runModal() == .alertFirstButtonReturn {
            manager.settings.defaultMirror = field.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        }
    }

    @objc private func handleOpenDataDir() {
        NSWorkspace.shared.open(URL(fileURLWithPath: ShellRunner.home + "/.nai"))
    }

    @objc private func handleNewBox() {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "New Virtual Box"
        alert.informativeText = "Create an isolated Linux desktop box."

        let stack = NSStackView(frame: NSRect(x: 0, y: 0, width: 260, height: 58))
        stack.orientation = .vertical
        stack.spacing = 8

        let nameField = NSTextField(frame: NSRect(x: 0, y: 0, width: 260, height: 24))
        nameField.placeholderString = "Box name (e.g. suipay-2)"

        let mirrorField = NSTextField(frame: NSRect(x: 0, y: 0, width: 260, height: 24))
        mirrorField.placeholderString = "Mirror localhost ports (e.g. 3000)"
        mirrorField.stringValue = manager.settings.defaultMirror

        stack.addArrangedSubview(nameField)
        stack.addArrangedSubview(mirrorField)
        alert.accessoryView = stack
        alert.addButton(withTitle: "Create & Open")
        alert.addButton(withTitle: "Cancel")
        alert.window.initialFirstResponder = nameField

        if alert.runModal() == .alertFirstButtonReturn {
            let name = nameField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            let mirror = mirrorField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !name.isEmpty else { return }
            Task { @MainActor in
                if let created = await manager.upBox(
                    name: name,
                    mirror: mirror,
                    width: manager.settings.defaultWidth,
                    height: manager.settings.defaultHeight
                ) {
                    windowManager.open(box: created, manager: manager)
                }
            }
        }
    }

    @objc private func handleCloneBox(_ sender: NSMenuItem) {
        guard let src = sender.representedObject as? String else { return }
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "Clone \"\(src)\""
        alert.informativeText = "Instant copy-on-write clone of /home/nai & browser profile (secrets are not copied):"
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 240, height: 24))
        field.stringValue = "\(src)-2"
        alert.accessoryView = field
        alert.addButton(withTitle: "Clone & Start")
        alert.addButton(withTitle: "Cancel")
        alert.window.initialFirstResponder = field
        if alert.runModal() == .alertFirstButtonReturn {
            let dst = field.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !dst.isEmpty else { return }
            Task { @MainActor in
                if let cloned = await manager.cloneBox(src: src, dst: dst) {
                    windowManager.open(box: cloned, manager: manager)
                }
            }
        }
    }

    @objc private func handleSaveSnapshot(_ sender: NSMenuItem) {
        guard let box = sender.representedObject as? String else { return }
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "Save Snapshot (\(box))"
        alert.informativeText = "Saves browser profile (wallets) and /home/nai:"
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 240, height: 24))
        field.placeholderString = "e.g. slush-ready"
        alert.accessoryView = field
        alert.addButton(withTitle: "Save")
        alert.addButton(withTitle: "Cancel")
        alert.window.initialFirstResponder = field
        if alert.runModal() == .alertFirstButtonReturn {
            let snap = field.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !snap.isEmpty else { return }
            Task { await manager.saveSnapshot(box: box, snapName: snap) }
        }
    }

    @objc private func handleRestoreSnapshot(_ sender: NSMenuItem) {
        guard let pair = sender.representedObject as? [String], pair.count == 2 else { return }
        Task { await manager.restoreSnapshot(box: pair[0], snapName: pair[1]) }
    }

    @objc private func handleAddSecret(_ sender: NSMenuItem) {
        guard let box = sender.representedObject as? String else { return }
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "Add Secret for \"\(box)\""
        alert.informativeText = "Stored in macOS Keychain. Optionally restrict to an allowed URL prefix (anti prompt-injection)."

        let stack = NSStackView(frame: NSRect(x: 0, y: 0, width: 280, height: 88))
        stack.orientation = .vertical
        stack.spacing = 8

        let keyField = NSTextField(frame: NSRect(x: 0, y: 0, width: 280, height: 24))
        keyField.placeholderString = "Key name (e.g. slush_pw)"

        let valField = NSSecureTextField(frame: NSRect(x: 0, y: 0, width: 280, height: 24))
        valField.placeholderString = "Password / secret value"

        let originField = NSTextField(frame: NSRect(x: 0, y: 0, width: 280, height: 24))
        originField.placeholderString = "Allowed origin (e.g. chrome-extension://...)"

        stack.addArrangedSubview(keyField)
        stack.addArrangedSubview(valField)
        stack.addArrangedSubview(originField)
        alert.accessoryView = stack
        alert.addButton(withTitle: "Save to Keychain")
        alert.addButton(withTitle: "Cancel")
        alert.window.initialFirstResponder = keyField

        if alert.runModal() == .alertFirstButtonReturn {
            let k = keyField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            let v = valField.stringValue
            let o = originField.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !k.isEmpty, !v.isEmpty else { return }
            Task { await manager.setSecret(box: box, key: k, value: v, origin: o) }
        }
    }

    @objc private func handleRemoveSecret(_ sender: NSMenuItem) {
        guard let pair = sender.representedObject as? [String], pair.count == 2 else { return }
        Task { await manager.removeSecret(box: pair[0], key: pair[1]) }
    }

    @objc private func handleDeleteBox(_ sender: NSMenuItem) {
        guard let box = sender.representedObject as? String else { return }
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "Delete \"\(box)\"?"
        alert.informativeText = "Choose whether to keep /home/nai & wallet profile or wipe everything."
        alert.alertStyle = .warning
        alert.addButton(withTitle: "Remove Container Only")
        alert.addButton(withTitle: "Delete Everything")
        alert.addButton(withTitle: "Cancel")
        let resp = alert.runModal()
        if resp == .alertFirstButtonReturn {
            Task { await manager.removeBox(box, rmData: false) }
        } else if resp == .alertSecondButtonReturn {
            Task { await manager.removeBox(box, rmData: true) }
        }
    }

    private func setupMainMenu() {
        let mainMenu = NSMenu()

        let appMenuItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "Quit Nai", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appMenuItem.submenu = appMenu
        mainMenu.addItem(appMenuItem)

        let editMenuItem = NSMenuItem()
        let editMenu = NSMenu(title: "Edit")
        editMenu.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
        editMenu.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editMenuItem.submenu = editMenu
        mainMenu.addItem(editMenuItem)

        let winMenuItem = NSMenuItem()
        let winMenu = NSMenu(title: "Window")
        winMenu.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        winMenu.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        winMenuItem.submenu = winMenu
        mainMenu.addItem(winMenuItem)

        NSApp.mainMenu = mainMenu
    }
}

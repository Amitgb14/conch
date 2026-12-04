import AppKit
import ConchKit

// Copy mode (⌘⇧C) in the window: reads the focused pane's history and
// screen from its server, takes the keyboard while it is on, and puts
// what is copied on the clipboard. What it decides is ConchKit's CopyMode.

extension Store {
    /// The clipboard, as copy mode writes it: a variable so nothing but
    /// the app itself ever reaches the real one.
    nonisolated(unsafe) static var putClipboard: (String) -> Void = { text in
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }

    /// ⌘⇧C: copy mode on the focused terminal, or off again.
    func toggleCopyMode() {
        if copyMode != nil {
            closeCopyMode()
            return
        }
        guard let k = layout.focused, isTerminalKey(k), !showsChat(k) else { NSSound.beep(); return }
        let (machine, id) = unkey(k)
        guard let c = connection(machine) else {
            say("\(label(machine)) is not connected", .err)
            return
        }
        // An older conch reads the screen alone; copy mode works over that.
        let whole = c.hello?.capabilities?.contains(copyModeCapability) == true
        if find?.pane == k { closeFind() }
        Task {
            do {
                let r = try await c.call("pane.read", PaneReadParams(id: id, history: whole, limit: whole ? copyModeChunk : 0), as: PaneReadResult.self)
                // Focus moved on while it read.
                guard self.layout.focused == k, self.copyMode == nil else { return }
                self.copyMode = CopyMode(pane: k, read: r, wholeHistory: whole)
                self.watchCopyOutput()
            } catch {
                self.say("Copy mode: \(error)", .err)
            }
        }
    }

    func closeCopyMode() {
        copyMode = nil
        copyWatch?.invalidate()
        copyWatch = nil
        focusTerminal()
    }

    /// A key while copy mode is on, and what it asks for.
    func copyKey(_ k: CopyKey) {
        guard var m = copyMode else { return }
        let e = m.press(k)
        copyMode = m
        copyEffect(e)
    }

    private func copyEffect(_ e: CopyEffect) {
        switch e {
        case .none: break
        case .leave: closeCopyMode()
        case let .copy(text, lines):
            guard let pane = copyMode?.pane else { return }
            Self.putClipboard(text)
            closeCopyMode()
            let toast = copiedToast(lines: lines, chars: text.count)
            copyToast = (pane, toast)
            DispatchQueue.main.asyncAfter(deadline: .now() + 2.5) {
                if self.copyToast?.text == toast, self.copyToast?.pane == pane { self.copyToast = nil }
            }
        case .loadEarlier, .loadAll: readEarlier()
        }
    }

    /// The part of the history before what copy mode has, from the server.
    private func readEarlier() {
        guard var m = copyMode, m.wholeHistory, m.moreAbove, !m.loading else { return }
        let (machine, id) = unkey(m.pane)
        guard let c = connection(machine) else { return }
        m.loading = true
        copyMode = m
        let params = PaneReadParams(id: id, history: true, before: m.start, limit: copyModeChunk)
        Task {
            let r = try? await c.call("pane.read", params, as: PaneReadResult.self)
            guard var now = self.copyMode, now.pane == m.pane else { return }
            if let r {
                let e = now.merge(earlier: r)
                self.copyMode = now
                self.copyEffect(e)
            } else {
                now.noEarlier()
                self.copyMode = now
            }
        }
    }

    /// Copy mode is a snapshot: a look at the screen now and then says
    /// whether the program has printed since, which the view notes.
    private func watchCopyOutput() {
        copyWatch?.invalidate()
        copyWatch = Timer.scheduledTimer(withTimeInterval: 1.5, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, let m = self.copyMode, !m.newOutput else { return }
                let (machine, id) = unkey(m.pane)
                guard let c = self.connection(machine) else { return }
                Task {
                    guard let r = try? await c.call("pane.read", PaneReadParams(id: id), as: PaneReadResult.self),
                          self.copyMode?.pane == m.pane, copyScreenChanged(was: m.screen, now: r.lines ?? []) else { return }
                    self.copyMode?.newOutput = true
                }
            }
        }
    }

    /// Takes the keys while copy mode is on in this window: they move its
    /// cursor rather than reach the program. ⌘'s stay the menus' (⌘C
    /// copies, as y does).
    func watchCopyKeys() {
        eventMonitors += [NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] e in
            let taken = MainActor.assumeIsolated { () -> Bool in
                guard let self, let m = self.copyMode, self.layout.focused == m.pane, !self.paletteOpen,
                      let win = NSApp.keyWindow, win === self.mainWindow, win.attachedSheet == nil,
                      !(win.firstResponder is NSText) else { return false }
                let f = e.modifierFlags
                guard let k = CopyKey(keyCode: e.keyCode, characters: m.searching ? e.characters : e.charactersIgnoringModifiers,
                                      control: f.contains(.control), command: f.contains(.command), typing: m.searching)
                else { return !f.contains(.command) } // not the program's either
                self.copyKey(k)
                return true
            }
            return taken ? nil : e
        }]
    }
}

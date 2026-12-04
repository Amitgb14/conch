import AppKit
import Carbon.HIToolbox
import ConchKit
import SwiftUI

// The scratch layer, after Rex's floating layers: option-space shows a
// shell over the splits, in the project on screen, and hides it again. It
// is an ordinary conch pane named "Scratch" — the TUI lists it under the
// project's terminals, it survives a reload and the app quitting — that
// floats over the splits, as any pane can (Floating.swift), until it is
// docked into one or made a tab. A pane is shown in exactly one place, so
// one already in a split is gone to rather than floated as well.

extension Store {
    /// Where the scratch layer is for: the focused pane's machine and
    /// project (nil outside every project), and the folder to start one in
    /// — the focused pane's own, so a branch's worktree when it is on one,
    /// else the project's checkout.
    func scratchPlace() -> (machine: String, project: String?, cwd: String?) {
        guard let k = layout.focused else { return ("local", nil, nil) }
        let m = machine(ofKey: k)
        if let c = parseChangesKey(k) {
            return (m, c.project, snapshots[m]?.project(c.project)?.path)
        }
        let p = pane(k)
        let project = p?.projectID ?? parseSessionsKey(k)?.project ?? parseCommitsKey(k)?.project ?? parseFilesKey(k)?.project ?? parseMailKey(k)?.project
        return (m, project, p?.cwd ?? project.flatMap { snapshots[m]?.project($0)?.path })
    }

    /// Whether pane k is a scratch layer's: named so, by a pane's key.
    func isScratch(_ k: String) -> Bool { isPaneKey(k) && pane(k)?.name == scratchName }

    /// option-space: the project's scratch layer shown, started on first
    /// use; shown already, hidden. It is one of the floating panes
    /// (Floating.swift), in the taskbar with the rest.
    func toggleScratch() {
        let up = layout.shownFloats.map(\.pane).filter(isScratch)
        if !up.isEmpty {
            for k in up { layout.hideFloat(k) }
            focusTerminal()
            return
        }
        let (m, project, cwd) = scratchPlace()
        if let p = scratchPane(snapshots[m] ?? Snapshot(), in: ws, machine: m, project: project) {
            showScratch(key(m, p.id))
            return
        }
        guard let c = connection(m) else { NSSound.beep(); return }
        let starting = "\(m)|\(project ?? "")"
        guard scratchStarting != starting else { return } // option-space twice while it starts
        scratchStarting = starting
        struct Create: Encodable {
            var name: String
            var cwd: String?
            var no_project: Bool?
        }
        Task {
            defer { self.scratchStarting = nil }
            do {
                let p = try await c.call("pane.create", Create(name: scratchName, cwd: cwd, no_project: project == nil ? true : nil), as: PaneInfo.self)
                self.added(machine: m, pane: p)
                self.showScratch(key(m, p.id))
            } catch {
                self.error = "\(error)"
            }
        }
    }

    /// Shows a pane as the scratch layer — floating, in front, with the
    /// keyboard — or goes to it where it is in a split already.
    func showScratch(_ k: String) {
        if let t = layout.tab(showing: k) {
            layout.select(t)
            layout.focus(k)
            focusTerminal()
            return
        }
        // Its terminal made before the layer is drawn, not while it is.
        let t = terminal(for: k)
        floatHere(k)
        DispatchQueue.main.async {
            if t.view.window?.makeFirstResponder(t.view) == true { self.terminalHasKeyboard = true }
        }
    }
}

/// option-space from anywhere, the app in the background or not, when
/// [app] scratch_key says so. A Carbon hot key, which needs no
/// Accessibility permission, unlike watching every key the system sees.
final class ScratchHotKey {
    static let shared = ScratchHotKey()
    private var ref: EventHotKeyRef?
    private var handler: EventHandlerRef?
    var fire: (() -> Void)?

    /// On or off, as [app] scratch_key has it.
    func set(_ on: Bool) {
        if on == (ref != nil) { return }
        if on {
            if handler == nil {
                var spec = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
                InstallEventHandler(GetApplicationEventTarget(), { _, _, _ in
                    DispatchQueue.main.async { ScratchHotKey.shared.fire?() }
                    return noErr
                }, 1, &spec, nil, &handler)
            }
            let id = EventHotKeyID(signature: OSType(0x636F6E63), id: 1) // "conc"
            RegisterEventHotKey(UInt32(kVK_Space), UInt32(optionKey), id, GetApplicationEventTarget(), 0, &ref)
        } else if let r = ref {
            UnregisterEventHotKey(r)
            ref = nil
        }
    }
}

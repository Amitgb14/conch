import ConchKit
import Foundation

// What the Activity popover reads and does (ActivityView.swift draws it):
// the board built from every machine's snapshot (ConchKit/Activity.swift),
// and marking finished agents seen. Answering is the Needs you card's own
// store.answer, opening store.open.

extension Store {
    /// Every machine the window shows, this computer first, as Activity
    /// lists them — narrowed to the workspace, as the toolbar's counts are.
    var activity: ActivityBoard {
        ActivityBoard(machines: machines.map { ActivityMachine(id: $0.id, label: $0.label, state: $0.state, lastSeen: $0.lastSeen) },
                      snapshots: snapshots, in: ws)
    }

    /// A finished agent taken as seen without opening it (pane.mark_seen),
    /// as looking at it would: its done goes, so it leaves the list and
    /// the toolbar's count.
    func markSeen(_ keys: [String]) {
        for k in keys {
            let (m, id) = unkey(k)
            guard let c = conns[m] else { continue }
            Task {
                do { try await c.call("pane.mark_seen", PaneRefParams(id: id)) } catch { self.error = "\(error)" }
            }
        }
    }
}

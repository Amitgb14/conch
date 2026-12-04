import AppKit
import ConchKit

// view.show and browser.open, from `conch show`, `conch browse` and the
// commands that end in -show: an agent asking for something to be put in
// front of the person. Every window is a client of the server and hears
// the request, so exactly one acts — the window that holds the pane it
// is asked beside, or that pane's project or workspace, else the one in
// front — and says who asked, since a window that rearranges itself has
// to.
extension Store {
    func showRequested(_ machine: String, _ event: String, _ data: Data) {
        guard let r = try? JSONDecoder().decode(ShowRequest.self, from: data) else { return }
        let beside = r.beside.flatMap { $0.isEmpty ? nil : key(machine, $0) }
        let target = beside.flatMap { AppWindows.shared.store(forPane: $0) } ?? AppWindows.shared.frontStore
        guard target === self else { return }
        let who = r.why.flatMap { $0.isEmpty ? nil : $0 } ?? "An agent"
        switch event {
        case "browser.open":
            guard let url = r.url, !url.isEmpty else { return }
            if let b = beside, layout.tab(showing: b) != nil { layout.focus(b) }
            openBrowser(url, split: r.axis)
            say("\(who) opened \(url)")
        default:
            let keys = (r.panes ?? []).map { key(machine, $0) }.filter { pane($0) != nil }
            guard !keys.isEmpty else {
                say("\(who) asked for panes that are not here any more", .err)
                return
            }
            layout.show(keys, name: r.name, axis: r.axis, beside: beside)
            focusTerminal()
            say(keys.count == 1 ? "\(who) brought up \(pane(keys[0])?.displayName ?? "a pane")" : "\(who) put \(keys.count) panes side by side")
        }
        AppWindows.shared.bringForward(self)
    }
}

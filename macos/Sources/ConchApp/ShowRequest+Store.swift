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
        if event == "browser.open", let action = r.action, !action.isEmpty {
            browserAction(action, r)
            return
        }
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

    /// go, reload or close on a browser the server picked by its ID: the
    /// window holding it acts, every other window has nothing to do.
    private func browserAction(_ action: String, _ r: ShowRequest) {
        guard let id = r.browser, let k = layout.browserKey(id: id, window: windowID) else { return }
        let who = r.why.flatMap { $0.isEmpty ? nil : $0 } ?? "An agent"
        switch action {
        case "close":
            closeBrowser(k)
            say("\(who) closed a browser")
            publishBrowsers()
            return
        case "reload":
            if let m = browser(for: k), let t = m.tabs.active { m.reload(t.id) }
            say("\(who) reloaded the browser")
        case "go":
            guard let url = r.url, !url.isEmpty, let m = browser(for: k) else { return }
            m.go(url)
            say("\(who) opened \(url)")
        default:
            return
        }
        layout.focus(k)
        terminalHasKeyboard = false
        AppWindows.shared.bringForward(self)
    }

    /// Tells each server which browsers this window holds (browser.state),
    /// once a turn however many changes asked, and only what changed: a
    /// browser's ID, page and the panes beside it are how a command names
    /// it (conch browse ls, -here).
    func publishBrowsers() {
        guard !browsersPending else { return }
        browsersPending = true
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.browsersPending = false
            for (machine, c) in self.conns where c.hello?.capabilities?.contains(capBrowserList) == true {
                let list = self.layout.browsers(window: self.windowID, machine: machine) { k in
                    self.browserViews[k].map { (url: $0.address, title: $0.title) }
                }
                if self.browsersSent[machine] == list { continue }
                self.browsersSent[machine] = list
                c.notify("browser.state", BrowserStatePayload(browsers: list))
            }
        }
    }
}

private struct BrowserStatePayload: Encodable {
    var browsers: [BrowserInfo]
}

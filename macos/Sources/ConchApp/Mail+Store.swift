import AppKit
import ConchKit

// Mail between agents in the window (mail.v1, internal/server/mail.go):
// each machine's mail read when it connects and kept fresh by
// mail.changed, the Mail tab for a project (MailView.swift), and what the
// person does there — deliver a held message now, cancel it, answer one,
// send one of their own — each the same call `conch mail` makes.

extension Store {
    /// Whether a machine's server keeps mail.
    func sendsMail(_ machine: String) -> Bool {
        conns[machine]?.hello?.capabilities?.contains(mailCapability) == true
    }

    /// A machine's mail read again; one whose conch is older says what
    /// brings it.
    func loadMail(_ machine: String) {
        guard let c = conns[machine] else { return }
        guard sendsMail(machine) else {
            mailBook.markUnsupported(machine, machine == "local"
                ? "This Mac's conch server is older and keeps no mail: reload it (right-click the machine → Reload Server)."
                : "\(machineLabel(machine))'s conch is older and keeps no mail yet: conch machine upgrade \(machine)")
            return
        }
        struct All: Encodable { var all = false }
        Task {
            if let l = try? await c.call("mail.list", All(), as: MailList.self) {
                mailBook.load(machine, l.mail ?? [])
            }
        }
    }

    /// mail.changed: one message, as it is now.
    func mailChanged(_ machine: String, _ data: Data) {
        guard let m = try? conchDecoder().decode(Mail.self, from: data) else { return }
        mailBook.apply(machine, m)
    }

    /// A project's Mail tab, beside the focused pane when it is the
    /// project's, else in front.
    func openMail(machine m: String, project pid: String) {
        let k = mailKey(m, pid)
        if layout.tab(showing: k) != nil {
            layout.focus(k)
        } else if let f = layout.focused, scratchPlace().project == pid, isPaneKey(f) {
            layout.split(.horizontal, with: k)
        } else {
            layout.open(k)
        }
        loadMail(m)
        terminalHasKeyboard = false
    }

    /// ⌃⌘M: the Mail tab of the project in front.
    func showMail() {
        let place = scratchPlace()
        guard let pid = place.project else {
            say("Mail is a project's: pick an agent in one first", .info)
            return
        }
        openMail(machine: place.machine, project: pid)
    }

    /// The panes of a project, by id, for its Mail tab.
    func mailPanes(_ machine: String, _ project: String) -> [PaneInfo] {
        (snapshots[machine]?.panes ?? []).filter { $0.projectID == project }
    }

    /// One of the tab's calls, the server's refusal said in the window.
    func mailCall(_ machine: String, _ method: String, _ params: some Encodable, done: String) async -> Bool {
        guard let c = conns[machine] else {
            say("\(machineLabel(machine)) is not connected", .err)
            return false
        }
        do {
            let m = try await c.call(method, params, as: Mail.self)
            mailBook.apply(machine, m)
            say(done.replacingOccurrences(of: "{id}", with: m.id), .ok)
            return true
        } catch {
            say(mailRefusal(error), .err)
            return false
        }
    }

    func deliverMailNow(_ machine: String, _ id: String) async {
        struct Ref: Encodable { var id: String }
        _ = await mailCall(machine, "mail.deliver", Ref(id: id), done: "{id} typed in")
    }

    func cancelMail(_ machine: String, _ id: String) async {
        struct Ref: Encodable { var id: String }
        _ = await mailCall(machine, "mail.cancel", Ref(id: id), done: "{id} cancelled")
    }

    func replyMail(_ machine: String, _ id: String, _ text: String) async -> Bool {
        struct P: Encodable { var id: String; var text: String }
        return await mailCall(machine, "mail.reply", P(id: id, text: text), done: "Replied to {id}")
    }

    /// The person's own message: held until the agent is free, as any.
    func sendMail(_ machine: String, to: String, _ text: String) async -> Bool {
        struct P: Encodable { var to: String; var text: String }
        return await mailCall(machine, "mail.send", P(to: to, text: text), done: "{id} sent; it goes in when the agent is free")
    }
}

#if DEBUG
import AppKit
import AVKit
import ConchKit
import SwiftTerm

// CONCH_CHAT_DRIVE=DIR (debug builds only): a running app driven from a
// file, for trying a Chat session live from a session with no
// Accessibility to press its buttons. Each line of DIR/cmd is done once
// and the file emptied; what happened goes to DIR/done. The commands call
// what the chat's buttons call:
//
//	open KEY            show pane KEY (machine|pane)
//	flip                ⌘⇧J on the pane in focus
//	send TEXT           the composer's text, sent with Enter
//	steer TEXT          … with ⌘Enter
//	answer OPTION [WHY] the first waiting approval or plan, by option id
//	reply A|B|…         the first waiting question, a choice per question
//	stop                Stop (Force stop once the server says so)
//	resume              the paused queue sent on
//	set KEY VALUE       permission/plan/model
//	key K               up/down/left/right/choose/submit, as the composer passes them
//	type TEXT           the composer's text, as typed (opens the / and @ menus)
//	find TEXT           Find in chat; findnext [back] steps
//	restore|rewind|rewindfiles TURN   what Edit from here's buttons call
//	fork TURN           what Fork from here calls; note says what came of either
//	paste BYTES         a paste of that much text; unpaste puts the first back
//	snap PATH           the window, drawn by the app into a PNG
//	switch AGENT        the agent pill: carry the conversation to AGENT
//	git …               the git panel: open|close|changes|pr|turn N|branch|rebase|merge|continue|abort|resolve|conflict FILE|take N ours|theirs|both
//	size W H            the window's size
//	task AGENT PROMPT    a task on the first project, as the task sheet starts it
//	launchtime R,I,D,S;…  Launch Time showing these launches; launchhistory, launchkeep its buttons
//	snapsheet TITLE PATH  the sheet over that window, drawn into a PNG
@MainActor
enum ChatDrive {
    static func start(_ store: Store) {
        guard let dir = ProcessInfo.processInfo.environment["CONCH_CHAT_DRIVE"], !dir.isEmpty else { return }
        let cmd = (dir as NSString).appendingPathComponent("cmd")
        let done = (dir as NSString).appendingPathComponent("done")
        Timer.scheduledTimer(withTimeInterval: 0.5, repeats: true) { _ in
            MainActor.assumeIsolated {
                guard let text = try? String(contentsOfFile: cmd, encoding: .utf8), !text.isEmpty else { return }
                try? "".write(toFile: cmd, atomically: true, encoding: .utf8)
                var out = ""
                for line in text.split(separator: "\n") { out += run(store, String(line)) + "\n" }
                if let h = FileHandle(forWritingAtPath: done) {
                    h.seekToEndOfFile()
                    h.write(out.data(using: .utf8)!)
                    h.closeFile()
                } else {
                    try? out.write(toFile: done, atomically: true, encoding: .utf8)
                }
            }
        }
    }

    static func run(_ store: Store, _ line: String) -> String {
        let parts = line.split(separator: " ", maxSplits: 1).map(String.init)
        let arg = parts.count > 1 ? parts[1] : ""
        let chat = store.layout.focused.flatMap { store.pane($0)?.chat == true ? store.agentChat(for: $0) : nil }
        switch parts.first ?? "" {
        case "open":
            store.open(arg)
            return "opened \(arg)"
        case "task":
            // task AGENT PROMPT: this computer's first project's task,
            // started as the task sheet's Start does.
            let w = arg.split(separator: " ", maxSplits: 1).map(String.init)
            guard w.count == 2, let pr = store.snapshots["local"]?.projects.first else { return "task: AGENT PROMPT, and a project" }
            var d = TaskDraft(project: key("local", pr.id), agent: w[0])
            d.prompt = w[1]
            store.startTask(d)
            return "task started on \(pr.name)"
        case "flip":
            store.flipChatTerminal()
            return "flipped"
        case "send", "steer":
            guard let chat else { return "no chat in focus" }
            chat.draft = arg
            chat.send(command: parts[0] == "steer")
            return "\(parts[0]) \(arg)"
        case "answer":
            guard let chat, let it = chat.t.waiting.first(where: { $0.approval != nil }) else { return "nothing to answer" }
            let w = arg.split(separator: " ", maxSplits: 1).map(String.init)
            chat.answer(it, ChatAnswer(option: w[0], reason: w.count > 1 ? w[1] : nil))
            return "answered \(it.id) \(w[0])"
        case "reply":
            guard let chat, let it = chat.t.waiting.first(where: { $0.kind == "question" }) else { return "no question" }
            let answers = arg.split(separator: "|").map { ChatAskAnswer(choices: $0.split(separator: ",").map(String.init)) }
            chat.answer(it, ChatAnswer(answers: answers))
            return "replied \(it.id)"
        case "stop":
            chat?.stop()
            return "stop"
        case "resume":
            chat?.queue("chat.queue.resume")
            return "resume"
        case "set":
            let kv = arg.split(separator: " ").map(String.init)
            guard let chat, kv.count == 2 else { return "set KEY VALUE" }
            switch kv[0] {
            case "permission": chat.set(permission: kv[1])
            case "plan": chat.set(plan: kv[1] == "on")
            case "model": chat.set(model: kv[1])
            default: return "no \(kv[0])"
            }
            return "set \(arg)"
        case "key":
            // up, down, left, right, choose, submit — as the empty composer passes them
            let k: ChatModel.PickerKey? = ["up": .up, "down": .down, "left": .left, "right": .right, "choose": .choose, "submit": .submit][arg]
            guard let chat, let k else { return "key up|down|left|right|choose|submit" }
            let taken = chat.menuKey(k) || chat.pinnedKey(k)
            return "key \(arg) taken=\(taken) cursor=\(chat.cursor) tab=\(chat.tab) menu=\(chat.menu?.items.map(\.title) ?? []) draft=\(chat.draft)"
        case "type":
            // The composer's whole text, as typed, the cursor at its end.
            guard let chat else { return "no chat" }
            chat.draft = arg
            chat.input?.string = arg
            chat.input?.setSelectedRange(NSRange(location: (arg as NSString).length, length: 0))
            chat.cursorMoved(arg, (arg as NSString).length)
            return "typed \(arg): menu \(chat.menu?.items.map(\.title) ?? [])"
        case "find":
            guard let chat else { return "no chat" }
            chat.findOpen = true
            chat.findQuery = arg
            return "find \(arg): \(chat.findHits.count) hits, at \(chat.findAt)"
        case "findstate":
            // where find is: its query, its matches, the one shown
            guard let chat else { return "no chat" }
            return "find \(chat.findQuery): \(chat.findAt + 1) of \(chat.findHits.count) — \(chat.findCurrent ?? "-")"
        case "findnext":
            chat?.findNext(back: arg == "back")
            return "at \(chat?.findAt ?? -1)"
        case "restore", "rewind", "rewindfiles":
            // TURN — what Edit from here's buttons call
            guard let chat, let n = Int(arg), let it = chat.t.list.first(where: { $0.kind == "user" && $0.turn == n }) else { return "no turn \(arg)" }
            chat.edit(it, rewind: parts[0] != "restore", files: parts[0] != "rewind")
            return "\(parts[0]) \(n)"
        case "fork":
            guard let chat, let n = Int(arg) else { return "fork TURN" }
            chat.fork(n)
            return "fork \(n)"
        case "note":
            return "note: \(chat?.note ?? "")"
        case "paste":
            // BYTES of text, as a paste
            guard let chat, let n = Int(arg) else { return "paste BYTES" }
            let text = String(repeating: "x", count: n)
            if !chat.pasteText(text) { chat.draft += text }
            return "pasted \(n): taken as a file=\(chatPasteIsFile(text))"
        case "unpaste":
            if let chat, let f = chat.pastes.keys.first { chat.unpaste(f); return "back as text: \(chat.draft.count) characters" }
            return "no paste"
        case "editlast":
            // ⌘↑ in an empty composer, for a queued message
            guard let chat else { return "no chat" }
            if case .queued(let id, let text)? = chatLastEdit(queue: chat.t.queue, items: chat.t.list) {
                chat.editing = id
                chat.editText = text
                return "editing \(id): \(text)"
            }
            return "would edit: \(String(describing: chatLastEdit(queue: chat.t.queue, items: chat.t.list)))"
        case "draft":
            // what is in the box
            guard let chat else { return "no chat" }
            return "draft: \(chat.draft) files: \(chat.files)"
        case "findall":
            // Find in Chats, open; the panel is typed into by the person
            store.chatSearchSeed = arg
            store.chatSearchOpen = true
            return "find in chats: \(arg)"
        case "findopen":
            // ⏎ in Find in Chats
            NotificationCenter.default.post(name: .conchFindInChatsOpen, object: nil)
            return "opened the first hit"
        case "summary":
            // what the header's usage line opens
            guard let chat else { return "no chat" }
            let s = chatSummary(chat.t.list)
            return "turns \(s.turns) failed \(s.failed) stopped \(s.stopped) worked \(s.workedMs)ms commands \(s.commands) reads \(s.reads) files \(s.files) +\(s.added) -\(s.removed) context \(s.context ?? 0) cost \(s.cost ?? 0)"
        case "markdown":
            // markdown PATH: the chat as Copy as Markdown gives it, to a file
            guard let chat else { return "no chat" }
            try? store.chatMarkdownOf(chat.key).write(toFile: arg, atomically: true, encoding: .utf8)
            return "wrote \(arg)"
        case "retry":
            // the latest turn's Retry
            guard let chat else { return "no chat" }
            return chat.retry(chat.state.turn ?? 0) ? "retried" : "nothing to retry"
        case "compare":
            // the race strip's Compare Answers
            guard let chat else { return "no chat" }
            NotificationCenter.default.post(name: .conchCompareRace, object: chat.key)
            return "comparing"
        case "together":
            // the race strip's Side by Side
            guard let chat else { return "no chat" }
            store.showRace(chat.key)
            return "together"
        case "ask":
            // ask TURN AGENT: Ask Another Agent on that turn's message
            guard let chat else { return "no chat" }
            let w = arg.split(separator: " ").map(String.init)
            guard w.count == 2, let turn = Int(w[0]) else { return "ask TURN AGENT" }
            store.askAnother(chat.key, turn: turn, to: w[1])
            return "asked \(w[1]) turn \(turn)"
        case "zoom":
            // the open viewer: in, out, fit, or a scale
            guard let z = ZoomControl.current else { return "no viewer open" }
            switch arg {
            case "in": z.in()
            case "out": z.out()
            case "fit": z.toggle()
            default: if let v = Double(arg) { z.set(v) }
            }
            return "zoom \(ChatZoom.label(z.scale)) fit \(ChatZoom.label(z.fitScale))"
        case "players":
            // each player on screen: what it plays, whether it could, and where it is
            return AVPlayerBox.live.compactMap(\.p).map { p in
                let a = p.currentItem?.asset as? AVURLAsset
                let item = p.currentItem
                return "\(a?.url.lastPathComponent ?? "?") status=\(item?.status.rawValue ?? -1) err=\(item?.error?.localizedDescription ?? "-") t=\(String(format: "%.1f", p.currentTime().seconds)) of \(String(format: "%.1f", item?.duration.seconds ?? 0)) rate=\(p.rate) video=\(item?.presentationSize ?? .zero)"
            }.joined(separator: " | ")
        case "play":
            // a player in the chat started, as Play would
            ChatMediaPlayer.drivePlay.insert(arg)
            return "will play \(arg) (open the chat again)"
        case "unfold":
            // unfold: every agents card open, and each agent's steps, so a
            // finished card can be snapped as somebody clicking it sees it.
            guard let chat else { return "no chat" }
            for r in chat.rows {
                if case .agents(let g) = r {
                    chat.opened.insert("agents:" + g.id)
                    for a in g.agents { chat.opened.insert("agent:" + a.id) }
                }
            }
            return "unfolded"
        case "attach":
            // a file on the next message, as + or a drop puts it there
            guard let chat else { return "no chat" }
            chat.files.append(arg)
            return "attached \(arg)"
        case "launchtime":
            // launchtime R,I,D,S;… : Window → Launch Time, open and showing
            // these launches (ready, first ink, server ms; S 1 from a spare),
            // as a measurement leaves it — to draw it with snapwin.
            let samples: [LaunchSample] = arg.split(separator: ";").compactMap { item in
                let f = item.split(separator: ",").compactMap { Double($0) }
                guard f.count == 4 else { return nil }
                let us = { (ms: Double) in Int64(ms * 1000) }
                return LaunchSample(requested: 0, replied: us(f[2]), firstInk: us(f[1]), settled: us(f[0]), fromSpare: f[3] != 0)
            }
            guard let w = (NSApp.delegate as? AppDelegate)?.launchWindow else { return "no launch window" }
            w.show()
            w.showForDrive(samples)
            return "launchtime \(samples.count)"
        case "snap":
            // snap PATH: the window drawn into a PNG by the app itself — no
            // screen recording needed, and it works with the screen locked.
            guard let w = NSApp.windows.filter({ $0.isVisible && $0.contentView != nil }).max(by: { $0.frame.width < $1.frame.width }),
                  let v = w.contentView, let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else { return "no window" }
            v.cacheDisplay(in: v.bounds, to: rep)
            try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: arg))
            return "snapped \(arg)"
        case "settings":
            // settings [SECTION]: the Settings window, at that section
            store.openSettings(arg.isEmpty ? nil : arg)
            return "settings \(arg)"
        case "launchhistory":
            // launchhistory: Launch Time's Earlier Runs, open; snapsheet draws it.
            guard let w = (NSApp.delegate as? AppDelegate)?.launchWindow else { return "no launch window" }
            w.show()
            w.showHistoryForDrive()
            return "launch history"
        case "launchkeep":
            // launchkeep: Launch Time's Keep a Spare, for the kind chosen.
            guard let w = (NSApp.delegate as? AppDelegate)?.launchWindow else { return "no launch window" }
            w.keepSpareForDrive()
            return "keeping a spare"
        case "snapsheet":
            // snapsheet TITLE PATH: the sheet open over that window
            let w2 = arg.split(separator: " ", maxSplits: 1).map(String.init)
            guard w2.count == 2, let w = NSApp.windows.first(where: { $0.title.localizedCaseInsensitiveContains(w2[0]) }),
                  let v = w.attachedSheet?.contentView, let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else { return "no sheet \(arg)" }
            v.cacheDisplay(in: v.bounds, to: rep)
            try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: w2[1]))
            return "snapped \(w2[1])"
        case "snapwin":
            // snapwin TITLE PATH: the window whose title has TITLE in it
            let w2 = arg.split(separator: " ", maxSplits: 1).map(String.init)
            guard w2.count == 2, let w = NSApp.windows.first(where: { $0.title.localizedCaseInsensitiveContains(w2[0]) }), let v = w.contentView,
                  let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else {
                return "no window \(arg); windows: " + NSApp.windows.map { "\($0.title)(\($0.isVisible))" }.joined(separator: ", ")
            }
            v.cacheDisplay(in: v.bounds, to: rep)
            try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: w2[1]))
            return "snapped \(w2[1])"
        case "sizewin":
            // sizewin TITLE W H: the window whose title has TITLE in it, at W×H
            let w3 = arg.split(separator: " ").map(String.init)
            guard w3.count == 3, let w = NSApp.windows.first(where: { $0.title.localizedCaseInsensitiveContains(w3[0]) }),
                  let wd = Double(w3[1]), let ht = Double(w3[2]) else { return "sizewin TITLE W H" }
            var f = w.frame
            f.origin.y += f.height - ht
            f.size = CGSize(width: wd, height: ht)
            w.setFrame(f, display: true)
            return "sized \(w.title) \(Int(wd))x\(Int(ht))"
        case "scrollwin":
            // scrollwin TITLE: the tallest scroll view in that window, to its end
            let w4 = arg.split(separator: " ").map(String.init)
            guard let t = w4.first, let w = NSApp.windows.first(where: { $0.title.localizedCaseInsensitiveContains(t) }), let v = w.contentView else { return "scrollwin TITLE" }
            func scrolls(_ v: NSView) -> [NSScrollView] { (v as? NSScrollView).map { [$0] } ?? [] + v.subviews.flatMap(scrolls) }
            guard let sv = scrolls(v).max(by: { ($0.documentView?.frame.height ?? 0) < ($1.documentView?.frame.height ?? 0) }), let d = sv.documentView else { return "no scroll view" }
            d.scroll(NSPoint(x: 0, y: d.isFlipped ? d.frame.height - sv.contentSize.height : 0))
            return "scrolled \(w.title)"
        case "showlog":
            // showlog: a Chat session's terminal, conch chat's log (⋯ → Show Its Log)
            guard let f = store.layout.focused else { return "nothing focused" }
            if store.chatTerminals.contains(f) { store.chatTerminals.remove(f) } else { store.chatTerminals.insert(f) }
            return "log \(store.chatTerminals.contains(f) ? "shown" : "hidden")"
        case "termtext":
            // termtext [PANE]: what the pane's terminal view holds in view
            // now — the window's drawing, not the server's screen — so a
            // pane that has not drawn shows as empty.
            let k = arg.isEmpty ? (store.layout.focused ?? "") : arg
            guard let t = store.terminalsByKey[k] else { return "no terminal view for \(k)" }
            #if GHOSTTY
            if let g = t.view as? GhosttyPaneView { return "ghostty:\n" + (g.viewportText() ?? "(none)") }
            #endif
            if let v = t.view as? LocalProcessTerminalView {
                let term = v.getTerminal()
                var lines: [String] = []
                for r in 0..<term.rows { lines.append(term.getLine(row: r)?.translateToString(trimRight: true) ?? "") }
                return "swiftterm \(term.cols)x\(term.rows):\n" + lines.joined(separator: "\n")
            }
            return "terminal view of another kind"
        case "engine":
            #if GHOSTTY
            return "ghostty app=\(GhosttyRuntime.shared.app != nil) failure=\(GhosttyRuntime.shared.failure ?? "-")"
            #else
            return "built without ghostty"
            #endif
        case "launchkeep":
            // launchkeep: Launch Time's Keep a Spare, for the kind chosen.
            guard let w = (NSApp.delegate as? AppDelegate)?.launchWindow else { return "no launch window" }
            w.keepSpareForDrive()
            return "keeping a spare"
        case "snapsheet":
            // snapsheet PATH: the sheet open over the window, drawn the same way
            guard let w = NSApp.windows.first(where: { $0.isVisible && $0.isSheet }), let v = w.contentView,
                  let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else { return "no sheet" }
            v.cacheDisplay(in: v.bounds, to: rep)
            try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: arg))
            return "snapped \(arg)"
        case "switch":
            // switch AGENT: the composer's agent pill, choosing AGENT
            guard let chat else { return "no chat" }
            chat.switchTo(arg)
            return "switching to \(arg): move \(String(describing: chat.move))"
        case "git":
            // git open|close|changes|pr|turn N|branch|rebase|merge|continue|abort|resolve|conflict FILE|take N ours|theirs|both
            // A Terminal session's panel is the same chat model's.
            guard let chat = chat ?? store.layout.focused.map({ store.agentChat(for: $0) }) else { return "no chat" }
            let g = chat.git
            let w = arg.split(separator: " ").map(String.init)
            switch w.first ?? "" {
            case "open": chat.gitOpen = true
            case "close": chat.gitOpen = false
            case "changes": g.tab = .changes
            case "pr": g.tab = .pr
            case "turn": g.scope = .turn; g.loadTurn(Int(w.dropFirst().first ?? "") ?? g.latestTurn(chat.t.list))
            case "branch": g.scope = .branch
            case "wide": g.wide.toggle()
            case "note":
                // note LINE TEXT: a note on that line of the turn's selected file
                guard w.count > 2, let n = Int(w[1]), let l = g.turnLines.first(where: { $0.new == n }) else { return "note LINE TEXT" }
                g.note(on: l)
                g.noteDraft = w.dropFirst(2).joined(separator: " ")
                g.saveNote()
            case "sendnotes": g.sendNotes()
            case "fix": g.fixChecks()
            case "message": g.changes?.message = w.dropFirst().joined(separator: " ")
            case "ship":
                guard let m = g.changes else { return "no changes model" }
                let d = chatPRDraft(message: m.message, asked: chat.t.list.filter { $0.kind == "user" }.compactMap(\.text),
                                    files: (m.changes?.files ?? []) + (m.changes?.committedFiles ?? []))
                m.commitPushPR(title: d.title, body: d.body)
                return "ship: \(d.title) | \(d.body.prefix(160))"
            case "rebase": g.rebase()
            case "merge": g.mergeBase()
            case "continue": g.continueOp()
            case "abort": g.abortOp()
            case "resolve": g.resolveWithAgent()
            case "conflict": g.openConflict(w.dropFirst().joined(separator: " "))
            case "take":
                let pick: ConflictPick = w.count > 2 && w[2] == "theirs" ? .theirs : w.count > 2 && w[2] == "both" ? .both : .ours
                g.take(Int(w.count > 1 ? w[1] : "0") ?? 0, pick)
            default: return "git what?"
            }
            return "git \(arg): badge \(g.badge.text) · conflicts \(g.conflicts) · op \(g.operation ?? "-") · turn \(g.turn) files \(g.turnFiles.map(\.path)) · moved \(g.baseMoved) · said \(g.said ?? "")"
        case "size":
            let wh = arg.split(separator: " ").compactMap { Double($0) }
            if wh.count == 2, let w = NSApp.windows.first(where: { $0.isVisible && $0.title == "conch" }) {
                w.setContentSize(NSSize(width: wh[0], height: wh[1]))
            }
            return "size \(arg)"
        default:
            return "? \(line)"
        }
    }
}
#endif

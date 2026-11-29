#if DEBUG
import AppKit
import ConchKit
import SwiftUI

// `Conch --render-chat DIR` (debug builds only): a Chat session drawn from
// fixtures into DIR/chat-*.png, with no server and no window on screen —
// how the chat is checked against the mock from a session that cannot
// take screenshots. Each fixture is one of the mock's states.

@MainActor
enum RenderChat {
    static func run(_ dir: String) {
        NSApp.setActivationPolicy(.prohibited)
        let store = Store(windowID: "render")
        let t0 = Date().addingTimeInterval(-600)
        func tool(_ id: String, _ kind: String, _ title: String, _ s: Double, _ e: Double, out: String? = nil, status: String = "completed") -> ChatItem {
            ChatItem(id: id, turn: 1, kind: "tool", tool: ChatToolCall(name: title.components(separatedBy: " ").first, title: title, kind: kind,
                                                                     output: out, status: status, started: t0 + s, ended: status == "running" ? nil : t0 + e))
        }
        var base: [ChatItem] = [
            ChatItem(id: "u1", turn: 1, kind: "user", text: "The login test is flaky on CI — find out why and fix it."),
            ChatItem(id: "r1", turn: 1, kind: "reasoning", text: "Look at the test and the retry helper first."),
            tool("t1", "read", "Read internal/auth/login_test.go", 0, 3),
            tool("t2", "read", "Read internal/auth/retry.go", 3, 6),
            tool("t3", "search", "Grep time.Sleep", 6, 9),
            tool("t4", "execute", "Bash go test -race -count=20 ./internal/auth/", 9, 192, out: "--- FAIL: TestLoginRetry (0.21s)\n    login_test.go:88: got 2 attempts, want 3\nFAIL"),
            ChatItem(id: "d1", turn: 1, kind: "diff", diff: ChatFileDiff(path: "internal/auth/retry.go", added: 4, removed: 2, hunks: [
                "@@ -40,7 +40,9 @@ func (r *Retrier) Do(ctx context.Context, f func() error) error {\n \tfor i := 0; i < r.max; i++ {\n-\t\ttime.Sleep(r.wait)\n-\t\tif err := f(); err == nil {\n+\t\tif err := f(); err == nil {\n \t\t\treturn nil\n \t\t}\n+\t\tselect {\n+\t\tcase <-r.clock.After(r.wait):\n+\t\tcase <-ctx.Done():\n+\t\t}\n",
                "@@ -88,3 +90,3 @@\n-\twait time.Duration\n+\twait  time.Duration\n"])),
            ChatItem(id: "td", turn: 1, kind: "todos", todos: [ChatTodo(text: "Reproduce the flake", status: "completed"),
                                                              ChatTodo(text: "Wait on a clock the test controls", status: "completed"),
                                                              ChatTodo(text: "Run it 200 times under -race", status: "in_progress")]),
            ChatItem(id: "a1", turn: 1, kind: "assistant", text: "The retry slept **before** its first try, on the real clock, so a slow CI machine ran out of attempts. It now waits on the injected clock, after a failure, and stops when the context does.\n\n- `retry.go`: wait after a failure, on `r.clock`\n- `login_test.go`: a fake clock, no sleeps"),
            ChatItem(id: "e1", turn: 1, kind: "turn", end: ChatTurnEnd(durationMs: 204_000, cost: 0.38, files: 2, stop: "done")),
        ]
        var state = ChatSessionState(state: "idle", caps: ChatCaps(steer: true, plan: true, setModel: true, models: ["opus", "sonnet"],
                                                                   permissions: ["ask", "accept_edits", "auto", "full"]))
        state.agent = "claude"
        state.label = "Claude Code"
        state.model = "opus"
        state.permission = "ask"
        state.attached = true
        state.context = 0.31
        shot(store, dir, "1-turn", base, state)

        // Working, a follow-up queued, an approval waiting.
        var working = state
        working.state = "blocked"
        base.append(ChatItem(id: "u2", turn: 2, kind: "user", text: "Now run the whole suite."))
        base.append(tool("t5", "execute", "Bash go test -race ./...", 300, 300, status: "running"))
        base.append(ChatItem(id: "ask1", turn: 2, kind: "approval", approval: ChatApprovalAsk(
            title: "Bash go test -race ./...", detail: "go test -race ./...", why: "no rule allows Bash in ask mode",
            options: [ChatOption(id: "allow", label: "Allow once", kind: "allow_once"),
                      ChatOption(id: "always", label: "Always allow", kind: "allow_always", rule: "Bash(go test:*)"),
                      ChatOption(id: "deny", label: "Deny", kind: "reject_once")])))
        shot(store, dir, "2-approval", base, working, queue: [ChatQueued(id: "q1", text: "Then open the pull request", by: "iPhone")])

        // A question.
        var q = base.filter { $0.id != "ask1" }
        q.append(ChatItem(id: "ask2", turn: 2, kind: "question", question: ChatQuestionAsk(questions: [
            ChatAsk(header: "Scope", question: "Fix only the auth package, or every retry in the repo?", options: [
                ChatChoice(label: "Only auth", description: "The flake that fails CI; one package"),
                ChatChoice(label: "Every retry", description: "Five more call sites share the helper")]),
            ChatAsk(header: "Tests", question: "Which suites should run before I push?", multi: true, options: [
                ChatChoice(label: "Unit"), ChatChoice(label: "Race"), ChatChoice(label: "End to end")])])))
        shot(store, dir, "3-question", q, working)

        // Plan mode: a proposed plan.
        var planning = state
        planning.state = "blocked"
        planning.plan = true
        var p = Array(base.prefix(1))
        var plan = ChatItem(id: "plan1", turn: 1, kind: "plan", text: "## Plan\n\n1. Inject a clock into `Retrier`\n2. Wait after a failure, not before the first try\n3. Replace the sleeps in `login_test.go` with a fake clock\n4. Run the test 200 times under `-race`")
        plan.approval = ChatApprovalAsk(title: "Build this plan?", options: chatPlanBuild.map { ChatOption(id: $0.id, label: $0.label, kind: "allow_once") }
                                        + [ChatOption(id: chatPlanKeep, label: "Keep planning", kind: "reject_once")])
        p.append(plan)
        shot(store, dir, "4-plan", p, planning)

        // Stopped with the queue paused, then the agent ended.
        var paused = state
        paused.paused = true
        paused.pausedWhy = "stopped"
        var stopped = Array(base.prefix(10))
        stopped.append(ChatItem(id: "e2", turn: 2, kind: "turn", end: ChatTurnEnd(durationMs: 12_000, stop: "interrupted")))
        shot(store, dir, "5-paused", stopped, paused, queue: [ChatQueued(id: "q1", text: "Then open the pull request", by: "iPhone"),
                                                             ChatQueued(id: "q2", text: "And tag the reviewer")])
        // Working: three agents out, one done, and the task list pinned.
        var busy = state
        busy.state = "working"
        busy.turn = 2
        func sub(_ id: String, _ text: String, _ status: String, _ s: Double, _ e: Double? = nil) -> ChatItem {
            ChatItem(id: id, turn: 2, kind: "subagent", text: text, tool: ChatToolCall(name: "Task", title: "Task " + text, kind: "subagent",
                                                                                       status: status, started: Date().addingTimeInterval(-s), ended: e.map { Date().addingTimeInterval(-$0) }))
        }
        func step(_ id: String, _ parent: String, _ kind: String, _ title: String, _ status: String) -> ChatItem {
            var it = ChatItem(id: id, turn: 2, kind: "tool", tool: ChatToolCall(name: title.components(separatedBy: " ").first, title: title, kind: kind, status: status))
            it.parent = parent
            return it
        }
        var live = Array(base.prefix(9)).filter { $0.kind != "todos" }
        var u2 = ChatItem(id: "u2", turn: 2, kind: "user", text: "Why does it still fail on CI? Check the logs and the other tests too.")
        u2.time = Date().addingTimeInterval(-102)
        live += [u2,
                 sub("s1", "Find where login retries", "completed", 100, 52), step("c1", "s1", "search", "Grep time.Sleep", "completed"),
                 sub("s2", "Read CI logs of the last 20 runs", "running", 65),
                 step("c2", "s2", "execute", "Bash gh run list --limit 20", "completed"), step("c3", "s2", "execute", "Bash gh run view 4412 --log-failed", "running"),
                 sub("s3", "Check other tests for real sleeps", "running", 31), step("c4", "s3", "search", "Grep time.Sleep in *_test.go", "running"),
                 ChatItem(id: "a2", turn: 2, kind: "assistant", text: "The retry waits on the real clock before its first attempt. I'm fixing it, then running the test 200 times under -race."),
                 { var t = tool("t9", "execute", "Bash go test -race -count=200 ./internal/auth", 500, 500,
                                out: "=== RUN   TestLoginRetry\n--- PASS: TestLoginRetry (0.21s)\n=== RUN   TestLoginRetry\n--- PASS: TestLoginRetry (0.20s)\n\u{1B}[32mok\u{1B}[0m  internal/auth  run 137 of 200\r", status: "running"); t.turn = 2; return t }(),
                 ChatItem(id: "td2", turn: 2, kind: "todos", todos: [ChatTodo(text: "Reproduce the flake", status: "completed"),
                                                                    ChatTodo(text: "Wait on a clock the test controls", status: "completed"),
                                                                    ChatTodo(text: "Run it 200 times under -race", status: "in_progress"),
                                                                    ChatTodo(text: "Check the other tests that sleep", status: "pending")])]
        shot(store, dir, "7-working", live, busy)
        // The same turn ended: the agents one line, the tasks on its line.
        var after = live.map { it -> ChatItem in
            var it = it
            if it.tool?.status == "running" { it.tool?.status = "completed"; it.tool?.ended = Date() }
            return it
        }
        after.append(ChatItem(id: "e2", turn: 2, kind: "turn", end: ChatTurnEnd(durationMs: 204_000, files: 2, stop: "done")))
        var rested = state
        rested.turn = 2
        rested.context = 0.84 // the window filling: the warning over the box
        rested.caps?.commands = ["compact"]
        shot(store, dir, "8-done", after, rested)

        // The characters that carry a switch, smooth and in pixels, mid-way.
        let grid = VStack(spacing: 10) {
            ForEach([false, true], id: \.self) { px in
                HStack(spacing: 10) {
                    ForEach(ChatCharacter.allCases, id: \.self) { c in
                        VStack(spacing: 4) {
                            MoveScene(character: c, from: Color(red: 0.85, green: 0.47, blue: 0.34), to: Color(red: 0.06, green: 0.64, blue: 0.5), pixel: px, still: !px)
                                .frame(width: 300, height: 150)
                            Text(c.title + (px ? " · pixel" : "")).font(.system(size: 12)).foregroundStyle(.white)
                        }
                    }
                }
            }
        }
        .padding(12).background(Color.black)
        shotView(dir, "11-characters", AnyView(grid), CGSize(width: 1900, height: 400))

        var ended = state
        ended.state = "ended"
        ended.stop = "agent_ended"
        ended.error = "the agent exited (exit status 1): API Error: 529 overloaded"
        shot(store, dir, "6-ended", Array(base.prefix(10)), ended)
        exit(0)
    }

    static func shotView(_ dir: String, _ name: String, _ view: AnyView, _ size: CGSize) {
        let host = NSHostingView(rootView: view.noFocusRings())
        host.frame = NSRect(origin: .zero, size: size)
        let w = NSWindow(contentRect: host.frame, styleMask: [.borderless], backing: .buffered, defer: false)
        w.contentView = host
        host.layoutSubtreeIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.8))
        guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { return }
        host.cacheDisplay(in: host.bounds, to: rep)
        let path = (dir as NSString).appendingPathComponent("chat-\(name).png")
        try? rep.representation(using: NSBitmapImageRep.FileType.png, properties: [:])?.write(to: URL(fileURLWithPath: path))
        print(path)
    }

    static func shot(_ store: Store, _ dir: String, _ name: String, _ items: [ChatItem], _ state: ChatSessionState, queue: [ChatQueued] = []) {
        let s = AgentChatSession(key: "local|p1", store: store)
        s.offline = true
        s.apply(ChatBatch(id: "p1", epoch: "e", seq: Int64(items.count), reset: true, items: items, state: state, queue: queue, queueSet: true))
        let view = AgentChatView(store: store, model: s).frame(width: 1000, height: 860).environment(\.conchTheme, store.theme.id)
        let host = NSHostingView(rootView: view.noFocusRings())
        host.frame = NSRect(x: 0, y: 0, width: 1000, height: 860)
        let w = NSWindow(contentRect: host.frame, styleMask: [.borderless], backing: .buffered, defer: false)
        w.contentView = host
        w.appearance = NSAppearance(named: store.theme.light ? .aqua : .darkAqua)
        host.layoutSubtreeIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.6))
        host.layoutSubtreeIfNeeded()
        guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { return }
        host.cacheDisplay(in: host.bounds, to: rep)
        let path = (dir as NSString).appendingPathComponent("chat-\(name).png")
        try? rep.representation(using: NSBitmapImageRep.FileType.png, properties: [:])?.write(to: URL(fileURLWithPath: path))
        print(path)
    }
}
#endif

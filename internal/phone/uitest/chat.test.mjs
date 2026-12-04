import test from "node:test"
import assert from "node:assert/strict"
import { chatApply, chatRows, chatWorkLine, chatTurnLine, chatNow, chatWaiting, chatMarkdown } from "../ui/lib.mjs"

const it = (id, turn, kind, extra = {}) => ({ id, turn, kind, ver: 1, ...extra })

test("a chat's items arrive, are replaced when newer, and start again on a reset", () => {
  let c = chatApply(null, { epoch: "e1", seq: 3, items: [it("u1", 1, "user", { text: "hi" }), it("a1", 1, "assistant", { text: "h" })], state: { state: "working" }, queue: [] })
  assert.deepEqual(c.order, ["u1", "a1"])
  c = chatApply(c, { epoch: "e1", seq: 4, items: [{ ...it("a1", 1, "assistant", { text: "hello" }), ver: 2 }, it("e1", 1, "turn")], queue: [] })
  assert.equal(c.items.a1.text, "hello")
  assert.deepEqual(c.order, ["u1", "a1", "e1"])
  assert.equal(c.state.state, "working") // no state in the batch: kept
  // An older version does not win.
  c = chatApply(c, { epoch: "e1", seq: 5, items: [{ ...it("a1", 1, "assistant", { text: "stale" }), ver: 1 }], queue: [] })
  assert.equal(c.items.a1.text, "hello")
  // Another epoch, or a reset: everything again.
  c = chatApply(c, { epoch: "e2", seq: 1, reset: true, items: [it("x", 1, "user", { text: "new" })], queue: [] })
  assert.deepEqual(c.order, ["x"])
  assert.equal(c.seq, 1)
})

test("rows: messages, a line per run of work, diffs, the turn's line, notes", () => {
  const items = [
    it("u1", 1, "user", { text: "fix it" }),
    it("r1", 1, "reasoning"), it("t1", 1, "tool", { tool: { kind: "read", title: "Read a.go" } }), it("t2", 1, "tool", { tool: { kind: "execute", title: "go test" } }),
    it("d1", 1, "diff", { diff: { path: "a.go", added: 4, removed: 2 } }),
    it("todo", 1, "todos", { todos: [] }),
    it("a1", 1, "assistant", { text: "done" }),
    it("e1", 1, "turn", { end: { duration_ms: 72000, stop: "done", context: 0.18, checkpoint: "refs/x" } }),
    it("n1", 1, "note", { text: "Switched from Claude Code to Codex" }),
    it("q1", 2, "approval", { approval: { title: "Run it?", options: [] } }),
  ]
  const rows = chatRows(items)
  assert.deepEqual(rows.map((r) => r.kind), ["user", "work", "diff", "answer", "end", "note"])
  assert.equal(rows[1].line, "read 1 file · ran 1 command · thought once")
  assert.equal(rows[4].line, "Worked for 1m 12s · 18% of context · ◆ checkpoint")
  // What waits is pinned, not a row; once answered it is one.
  assert.deepEqual(chatWaiting(items).map((i) => i.id), ["q1"])
  const answered = items.map((i) => i.id === "q1" ? { ...i, answer: { option: "allow" } } : i)
  assert.deepEqual(chatWaiting(answered), [])
  assert.equal(chatRows(answered).at(-1).kind, "work")
  assert.equal(chatRows(answered).at(-1).line, "asked once")
})

test("the turn's line says how it ended", () => {
  assert.equal(chatTurnLine({ duration_ms: 4000, stop: "failed", error: "Quota exceeded" }), "Failed after 4s: Quota exceeded")
  assert.equal(chatTurnLine({ duration_ms: 12000, stop: "interrupted" }), "Interrupted after 12s")
  assert.equal(chatTurnLine({ stop: "done" }), "Done")
  assert.equal(chatTurnLine({ duration_ms: 3_725_000, stop: "done", cost: 0.4 }), "Worked for 1h 2m · $0.40")
  assert.equal(chatWorkLine([]), "")
})

test("what it is doing now: the running command and its newest lines, or thinking, and its tasks", () => {
  const items = [
    it("u2", 2, "user", { text: "go" }),
    it("t3", 2, "tool", { tool: { kind: "execute", title: "Bash go test -count=200", status: "running", output: "a\nb\nc\nd\ne\nf\ng\nok  auth  run 137 of 200\n" } }),
    it("td", 2, "todos", { todos: [{ text: "Reproduce", status: "completed" }, { text: "Run 200 times", status: "in_progress" }] }),
  ]
  const now = chatNow(items, { state: "working", turn: 2 })
  assert.equal(now.doing, "Running go test -count=200")
  assert.deepEqual(now.tail, ["c", "d", "e", "f", "g", "ok  auth  run 137 of 200"])
  assert.equal(now.todos.length, 2)
  assert.equal(chatNow([it("u", 1, "user")], { state: "working", turn: 1 }).doing, "Thinking")
  assert.equal(chatNow([it("u", 1, "user"), it("a", 1, "assistant", { text: "x", partial: true })], { state: "working", turn: 1 }).doing, "Writing")
  assert.equal(chatNow(items, { state: "idle", turn: 2 }), null)
})

test("an answer's Markdown, as blocks and runs, never HTML", () => {
  const b = chatMarkdown("**bold** and `code` <b>no</b>\n\n```go\nx := 1 < 2\n```\n- one\n- [two](https://example.com/x)")
  assert.deepEqual(b[0], { t: "p", runs: [{ t: "strong", text: "bold" }, { t: "text", text: " and " }, { t: "code", text: "code" }, { t: "text", text: " <b>no</b>" }] })
  assert.deepEqual(b[1], { t: "pre", text: "x := 1 < 2" })
  assert.deepEqual(b[2], { t: "ul", items: [[{ t: "text", text: "one" }], [{ t: "a", text: "two", href: "https://example.com/x" }]] })
  // Only http(s) is a link.
  assert.deepEqual(chatMarkdown("[x](javascript:alert(1))")[0].runs, [{ t: "text", text: "[x](javascript:alert(1))" }])
  assert.deepEqual(chatMarkdown(""), [])
})

test("a lone call of another kind is named, and settled asks fold into the work", () => {
  const items = [
    it("t1", 1, "tool", { tool: { kind: "other", title: "mcp__claude_ai_Claude_Docs__update" } }),
    it("p1", 1, "approval", { approval: { title: "Docs update", options: [] }, answer: { option: "a" } }),
    it("t2", 1, "tool", { tool: { kind: "other", title: "mcp__claude_ai_Claude_Docs__update" } }),
    it("p2", 1, "approval", { approval: { title: "Docs update", options: [] }, ended_as: "turn_ended" }),
    it("a1", 1, "assistant", { text: "done" }),
  ]
  const rows = chatRows(items)
  assert.deepEqual(rows.map((r) => r.kind), ["work", "answer"])
  assert.equal(rows[0].line, "2 other calls · asked 2 times")
  assert.equal(chatWorkLine([it("x", 1, "tool", { tool: { kind: "other", title: "mcp__claude_ai_Claude_Docs__update" } })]), "Claude Docs update")
  assert.equal(chatWorkLine([it("x", 1, "tool", { tool: { kind: "other", name: "WebSearch" } })]), "WebSearch")
  // A question answered stays a row of its own: what was chosen matters.
  const q = [it("q", 1, "question", { question: { questions: [{ question: "Which?" }] }, answer: { answers: [{ choices: ["A"] }] } })]
  assert.equal(chatRows(q)[0].kind, "ask")
})

test("the pictures a reply names: files of the kinds a phone shows, as written, once each", async () => {
  const { chatPictures } = await import("../ui/lib.mjs")
  const text = "Saved `out/chart.png` and ./shots/a.JPG; see ![plot](plot.webp) and /tmp/x.gif.\n" +
    "Not https://example.com/logo.png, not notes.txt, not icon.svg, chart.png again, and out/chart.png once."
  assert.deepEqual(chatPictures(text), ["out/chart.png", "./shots/a.JPG", "plot.webp", "/tmp/x.gif", "chart.png"])
  assert.deepEqual(chatPictures(""), [])
  assert.deepEqual(chatPictures(undefined), [])
  // An attachment's path is named whole.
  assert.deepEqual(chatPictures("", ["/Users/me/Desktop/shot 1.png", "/a/b.txt"]), ["/Users/me/Desktop/shot 1.png"])
})

test("a model as a person reads it", async () => {
  const { modelName } = await import("../ui/lib.mjs")
  assert.equal(modelName("claude-haiku-5-5"), "Haiku 5.5")
  assert.equal(modelName("claude-opus-5-5-20261101"), "Opus 5.5")
  assert.equal(modelName("sonnet"), "Sonnet")
  assert.equal(modelName("gpt-5.1-codex"), "gpt-5.1-codex")
  assert.equal(modelName("claude-sonnet-5"), "Sonnet 5")
  assert.equal(modelName("claude-haiku-4-5-20251001"), "Haiku 4.5")
  assert.equal(modelName("default"), "Default")
  assert.equal(modelName(""), "Default")
  assert.equal(modelName(undefined), "Default")
})

test("which of the agent's models a chat is on: the id, else the alias it is", async () => {
  const { modelInUse } = await import("../ui/lib.mjs")
  const list = ["default", "opus", "sonnet", "haiku", "claude-haiku-4-5-20251001", "claude-sonnet-5"]
  assert.equal(modelInUse(list, "claude-haiku-5-5"), "haiku")
  assert.equal(modelInUse(list, "claude-sonnet-5"), "claude-sonnet-5")
  assert.equal(modelInUse(list, "opus"), "opus")
  assert.equal(modelInUse(list, ""), "")
  assert.equal(modelInUse(["gpt-5"], "o3"), "")
})

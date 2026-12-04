package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Amitgb14/conch/internal/proto"
)

func lastText(evs []Event) string {
	var out string
	for _, it := range finalItems(evs, proto.ChatKindAssistant) {
		out = it.Text
	}
	return out
}

func lastEnd(evs []Event) proto.ChatTurnEnd {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Ended != nil {
			return *evs[i].Ended
		}
	}
	return proto.ChatTurnEnd{}
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(path)
	return string(b)
}

// ---- claude ----

func startClaudeFake(t *testing.T, o Options) (Session, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "claude.log")
	o.Argv = []string{fakes["claudefake"]}
	o.Env = append(o.Env, "CLAUDEFAKE_LOG="+log)
	return startFake(t, "claude", o), log
}

func TestClaudeStartsWithTheProtocolsFlags(t *testing.T) {
	s, log := startClaudeFake(t, Options{Model: "opus", Permission: proto.ChatPermAcceptEdits})
	info := s.Info()
	if info.Session == "" || info.Version != "2.1.400" || info.Caps == nil || !info.Caps.Steer || !info.Caps.Plan {
		t.Fatalf("info %+v", info)
	}
	if strings.Join(info.Caps.Models, ",") != "opus,sonnet" || strings.Join(info.Caps.Commands, ",") != "compact,review" {
		t.Fatalf("caps %+v", info.Caps)
	}
	l := readLog(t, log)
	for _, want := range []string{"-p --input-format stream-json --output-format stream-json --verbose --include-partial-messages --permission-prompts host --permission-prompt-tool stdio --replay-user-messages",
		"--session-id " + info.Session, "--model opus", "--permission-mode acceptEdits", `"subtype":"initialize"`,
		// Full Access a choice for later, not what it starts in.
		"--allow-dangerously-skip-permissions"} {
		if !strings.Contains(l, want) {
			t.Errorf("no %q in\n%s", want, l)
		}
	}
}

func TestClaudeResumesTheSameSession(t *testing.T) {
	s, log := startClaudeFake(t, Options{Resume: "sess-42", Plan: true})
	if s.Info().Session != "sess-42" || !*s.Info().Plan {
		t.Fatal(s.Info())
	}
	l := readLog(t, log)
	if !strings.Contains(l, "--resume sess-42") || strings.Contains(l, "--session-id") || !strings.Contains(l, "--permission-mode plan") {
		t.Fatal(l)
	}
}

func TestClaudeTooOldFallsBack(t *testing.T) {
	_, err := Start(context.Background(), "claude", Options{Argv: []string{fakes["claudefake"]},
		Env: append(os.Environ(), "CLAUDEFAKE_VERSION=2.0.1"), Dir: t.TempDir()})
	var old *ErrTooOld
	if !errors.As(err, &old) || old.Have != "2.0.1" || !strings.Contains(err.Error(), "Terminal") {
		t.Fatalf("err %v", err)
	}
	// A program that says no version at all is not taken for a new one.
	_, err = Start(context.Background(), "claude", Options{Argv: []string{"/bin/echo"}, Dir: t.TempDir()})
	if !errors.As(err, &old) {
		t.Fatalf("err %v", err)
	}
}

func TestVersionOK(t *testing.T) {
	for _, c := range []struct {
		have, want string
		ok         bool
	}{{"2.1.332", "2.1.332", true}, {"2.1.400", "2.1.332", true}, {"2.10.0", "2.9.9", true}, {"2.1.33", "2.1.332", false}, {"3", "2.1.332", true}, {"2.1", "2.1.1", false}} {
		if versionOK(c.have, c.want) != c.ok {
			t.Errorf("%s ≥ %s: %v", c.have, c.want, !c.ok)
		}
	}
}

func TestClaudeStreamsAndEnds(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	if err := s.Send("hello", nil); err != nil {
		t.Fatal(err)
	}
	evs := collect(t, s, ended)
	msgs := finalItems(evs, proto.ChatKindAssistant)
	if len(msgs) != 1 || msgs[0].Text != "Hello" {
		t.Fatalf("%s", dump(evs))
	}
	// The streamed pieces and the whole message are one item.
	for _, e := range evs {
		if e.Item != nil && e.Item.Partial && e.Item.ID != msgs[0].ID {
			t.Fatalf("streamed into another item: %s", dump(evs))
		}
	}
	end := lastEnd(evs)
	if end.Stop != proto.ChatStopDone || end.DurationMS != 1234 || end.Cost != 0.0123 {
		t.Fatalf("end %+v", end)
	}
	// How full the context is as the turn ends: the last call's input,
	// 40,000 of a 200,000 window.
	var ctx float64
	for _, e := range evs {
		if e.Info != nil && e.Info.Context > 0 {
			ctx = e.Info.Context
		}
	}
	if ctx != 0.2 {
		t.Fatalf("context %v, want 0.2", ctx)
	}
}

// A turn's cost is what it would cost at API prices, which is money spent
// only on an API key: signed in to a plan, Claude Code still reports it,
// and the chat says nothing of it.
func TestClaudeCostOnlyOnAnAPIKey(t *testing.T) {
	for src, want := range map[string]float64{"ANTHROPIC_API_KEY": 0.0123, "none": 0} {
		s, _ := startClaudeFake(t, Options{Env: []string{"CLAUDEFAKE_KEY_SOURCE=" + src}})
		s.Send("hello", nil)
		end := lastEnd(collect(t, s, ended))
		if end.Stop != proto.ChatStopDone || end.Cost != want {
			t.Errorf("%s: end %+v", src, end)
		}
		s.Close()
	}
}

func TestClaudeApprovalAllowAlways(t *testing.T) {
	s, log := startClaudeFake(t, Options{})
	s.Send("bash", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindApproval) != nil })
	ask := firstItem(evs, proto.ChatKindApproval)
	a := ask.Approval
	if a.Detail != "go test ./..." || len(a.Options) != 3 || a.Options[1].Rule != "Bash(go test:*)" || a.Why == "" {
		t.Fatalf("approval %+v", a)
	}
	if tool := firstItem(evs, proto.ChatKindTool); tool == nil || tool.Tool.Kind != "execute" || tool.Tool.Title != "Bash go test ./..." {
		t.Fatalf("%s", dump(evs))
	}
	if err := s.Answer(ask.ID, proto.ChatAnswer{Option: "always"}); err != nil {
		t.Fatal(err)
	}
	evs = collect(t, s, ended)
	if lastText(evs) != "ran it (always=true)" {
		t.Fatalf("%s\n%s", dump(evs), readLog(t, log))
	}
	var tool *proto.ChatItem
	for _, it := range finalItems(evs, proto.ChatKindTool) {
		tool = &it
	}
	if tool == nil || tool.Tool.Status != "completed" || !strings.Contains(tool.Tool.Output, "all passed") {
		t.Fatalf("%s", dump(evs))
	}
}

func TestClaudeDenyWithReason(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	s.Send("bash", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindApproval) != nil })
	s.Answer(firstItem(evs, proto.ChatKindApproval).ID, proto.ChatAnswer{Option: "deny", Reason: "use make test"})
	evs = collect(t, s, ended)
	if !strings.Contains(lastText(evs), "use make test") {
		t.Fatalf("%s", dump(evs))
	}
	var failed bool
	for _, it := range finalItems(evs, proto.ChatKindTool) {
		failed = it.Tool.Status == "failed"
	}
	if !failed {
		t.Fatalf("%s", dump(evs))
	}
}

func TestClaudeQuestion(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	s.Send("ask", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindQuestion) != nil })
	q := firstItem(evs, proto.ChatKindQuestion)
	if len(q.Question.Questions) != 2 || !q.Question.Questions[1].Multi || q.Question.Questions[0].Options[1].Description != "cool" {
		t.Fatalf("%+v", q.Question)
	}
	s.Answer(q.ID, proto.ChatAnswer{Answers: []proto.ChatAskAnswer{{Choices: []string{"Blue"}}, {Choices: []string{"S", "M"}, Text: "XL too"}}})
	evs = collect(t, s, ended)
	got := lastText(evs)
	if !strings.HasPrefix(got, "allow") || !strings.Contains(got, `"Which colour?":"Blue"`) || !strings.Contains(got, `"Which sizes?":"S, M, XL too"`) {
		t.Fatal(got)
	}
}

func TestClaudeQuestionSkipped(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	s.Send("ask", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindQuestion) != nil })
	s.Answer(firstItem(evs, proto.ChatKindQuestion).ID, proto.ChatAnswer{Skipped: true})
	if got := lastText(collect(t, s, ended)); !strings.HasPrefix(got, "deny") {
		t.Fatal(got)
	}
}

func TestClaudePlanBuildIt(t *testing.T) {
	s, log := startClaudeFake(t, Options{Plan: true})
	s.Send("plan", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindPlan) != nil })
	p := firstItem(evs, proto.ChatKindPlan)
	if !strings.Contains(p.Text, "# Plan") || p.Approval == nil || len(p.Approval.Options) != 4 {
		t.Fatalf("%+v", p)
	}
	s.Answer(p.ID, proto.ChatAnswer{Option: PlanBuildEdits})
	evs = collect(t, s, ended)
	if !strings.HasPrefix(lastText(evs), "plan allow") {
		t.Fatal(dump(evs))
	}
	// Building leaves plan mode for the permission chosen.
	before := evs
	collect(t, s, func(evs []Event) bool {
		for _, e := range append(before, evs...) {
			if e.Info != nil && e.Info.Plan != nil && !*e.Info.Plan && e.Info.Permission == proto.ChatPermAcceptEdits {
				return true
			}
		}
		return false
	})
	if !strings.Contains(readLog(t, log), `"mode":"acceptEdits"`) {
		t.Fatal(readLog(t, log))
	}
}

func TestClaudePlanKeepPlanning(t *testing.T) {
	s, _ := startClaudeFake(t, Options{Plan: true})
	s.Send("plan", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindPlan) != nil })
	s.Answer(firstItem(evs, proto.ChatKindPlan).ID, proto.ChatAnswer{Option: PlanKeep, Reason: "add a step"})
	if got := lastText(collect(t, s, ended)); got != "plan deny Keep planning. add a step" {
		t.Fatal(got)
	}
}

func TestClaudeEditTodosAndFiles(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	s.Send("edit", nil)
	evs := collect(t, s, ended)
	d := firstItem(evs, proto.ChatKindDiff)
	if d == nil || d.Diff.Path != "a.go" || d.Diff.Added != 2 || d.Diff.Removed != 1 || !strings.HasPrefix(d.Parent, "toolu_e") {
		t.Fatalf("%s", dump(evs))
	}
	td := firstItem(evs, proto.ChatKindTodos)
	if td == nil || len(td.Todos) != 2 || td.Todos[1].Status != "in_progress" {
		t.Fatalf("%s", dump(evs))
	}
	for _, it := range finalItems(evs, proto.ChatKindTool) {
		if it.Tool.Name == "TodoWrite" {
			t.Fatal("the todo list drawn as a tool call too")
		}
	}
	if lastEnd(evs).Files != 1 {
		t.Fatal(lastEnd(evs))
	}
}

func TestClaudeSteerAndInterrupt(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	if err := s.Steer("x"); err == nil {
		t.Fatal("steered with no turn running")
	}
	s.Send("slow", nil)
	collect(t, s, func(evs []Event) bool { return len(evs) > 1 })
	if err := s.Send("again", nil); err == nil {
		t.Fatal("a second turn while one runs")
	}
	if err := s.Steer("look at b.go"); err != nil {
		t.Fatal(err)
	}
	evs := collect(t, s, ended)
	if lastText(evs) != "heard: look at b.go" || lastEnd(evs).Stop != proto.ChatStopDone {
		t.Fatal(dump(evs))
	}
	s.Send("slow", nil)
	collect(t, s, func(evs []Event) bool { return len(evs) > 1 })
	if err := s.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if end := lastEnd(collect(t, s, ended)); end.Stop != proto.ChatStopInterrupted {
		t.Fatal(end)
	}
}

func TestClaudeFailsAndExits(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	s.Send("fail", nil)
	if end := lastEnd(collect(t, s, ended)); end.Stop != proto.ChatStopFailed || end.Error != "too many turns" {
		t.Fatal(end)
	}
	s.Send("exit", nil)
	end := lastEnd(collect(t, s, ended))
	if end.Stop != proto.ChatStopAgentEnded {
		t.Fatal(end)
	}
	<-s.Done()
	if !strings.Contains(s.Why(), "boom") {
		t.Fatal(s.Why())
	}
}

func TestClaudeSet(t *testing.T) {
	s, log := startClaudeFake(t, Options{})
	if err := s.Set(proto.ChatSetParams{Model: "sonnet"}); err != nil || s.Info().Model != "sonnet" {
		t.Fatal(err, s.Info())
	}
	if err := s.Set(proto.ChatSetParams{Permission: proto.ChatPermFull}); err != nil || s.Info().Permission != proto.ChatPermFull {
		t.Fatal(err)
	}
	if err := s.Set(proto.ChatSetParams{PlanSet: true, Plan: true}); err != nil || !*s.Info().Plan {
		t.Fatal(err)
	}
	if s.Set(proto.ChatSetParams{Effort: "high"}) == nil {
		t.Fatal("effort set")
	}
	if s.Set(proto.ChatSetParams{Permission: "anything"}) == nil {
		t.Fatal("a permission that is none")
	}
	l := readLog(t, log)
	for _, want := range []string{`"model":"sonnet"`, `"mode":"bypassPermissions"`, `"mode":"plan"`} {
		if !strings.Contains(l, want) {
			t.Errorf("no %s", want)
		}
	}
}

// ---- codex ----

func startCodexFake(t *testing.T, o Options) (Session, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "codex.log")
	o.Argv = append([]string{fakes["codexfake"]}, o.Argv...)
	o.Env = append(o.Env, "CODEXFAKE_LOG="+log)
	return startFake(t, "codex", o), log
}

func TestCodexStartsAThread(t *testing.T) {
	// conch's own flags for Codex go after the subcommand.
	s, log := startCodexFake(t, Options{Permission: proto.ChatPermAuto, Argv: []string{"-c", "hooks={}"}})
	info := s.Info()
	if !strings.HasPrefix(info.Session, "thr-") || info.Model != "gpt-fake" || info.Effort != "medium" || !info.Caps.Steer || info.Caps.Plan || info.Caps.Why["plan"] == "" {
		t.Fatalf("%+v", info)
	}
	l := readLog(t, log)
	if !strings.Contains(l, "argv app-server -c hooks={}") || !strings.Contains(l, `"method":"initialize"`) || !strings.Contains(l, `"approvalPolicy":"never"`) || strings.Contains(l, "jsonrpc") {
		t.Fatal(l)
	}
	if _, err := Start(context.Background(), "codex", Options{Argv: []string{fakes["codexfake"]}, Dir: t.TempDir(),
		Env: append(os.Environ(), "CODEXFAKE_VERSION=0.100.0")}); err == nil {
		t.Fatal("an old codex started")
	}
}

func TestCodexStreamsAndEnds(t *testing.T) {
	s, _ := startCodexFake(t, Options{})
	s.Send("hello", nil)
	evs := collect(t, s, ended)
	if lastText(evs) != "Hello" || lastEnd(evs).Stop != proto.ChatStopDone || lastEnd(evs).DurationMS != 900 {
		t.Fatal(dump(evs))
	}
}

func TestCodexApprovalAndOutput(t *testing.T) {
	s, _ := startCodexFake(t, Options{})
	s.Send("cmd", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindApproval) != nil })
	ask := firstItem(evs, proto.ChatKindApproval)
	if ask.Approval.Detail != "go test ./..." || ask.Approval.Why != "it writes outside the sandbox" || ask.Parent != "c1" {
		t.Fatalf("%+v", ask.Approval)
	}
	s.Answer(ask.ID, proto.ChatAnswer{Option: "always"})
	evs = collect(t, s, ended)
	if lastText(evs) != "decision=acceptForSession" {
		t.Fatal(dump(evs))
	}
	var tool proto.ChatItem
	for _, it := range finalItems(evs, proto.ChatKindTool) {
		tool = it
	}
	if tool.Tool == nil || tool.Tool.Status != "completed" || tool.Tool.Output != "ok\n" {
		t.Fatal(dump(evs))
	}
}

func TestCodexQuestion(t *testing.T) {
	s, _ := startCodexFake(t, Options{})
	s.Send("ask", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindQuestion) != nil })
	q := firstItem(evs, proto.ChatKindQuestion)
	if len(q.Question.Questions) != 2 || q.Question.Questions[0].ID != "colour" {
		t.Fatal(q.Question)
	}
	s.Answer(q.ID, proto.ChatAnswer{Answers: []proto.ChatAskAnswer{{Choices: []string{"Red"}}, {Text: "Ada"}}})
	got := lastText(collect(t, s, ended))
	if got != `answers {"colour":{"answers":["Red"]},"name":{"answers":["Ada"]}}` {
		t.Fatal(got)
	}
}

func TestCodexEditAndPlan(t *testing.T) {
	s, _ := startCodexFake(t, Options{})
	s.Send("edit", nil)
	evs := collect(t, s, ended)
	d := firstItem(evs, proto.ChatKindDiff)
	if d == nil || d.Diff.Added != 2 || d.Diff.Removed != 1 || len(d.Diff.Hunks) != 1 || !strings.HasPrefix(d.Diff.Hunks[0], "@@ -1,2 +1,3 @@") {
		t.Fatal(dump(evs))
	}
	td := firstItem(evs, proto.ChatKindTodos)
	if td == nil || td.Todos[1].Status != "in_progress" || td.Todos[0].Status != "completed" {
		t.Fatal(dump(evs))
	}
	if lastEnd(evs).Files != 1 {
		t.Fatal(lastEnd(evs))
	}
}

func TestCodexSteerInterruptAndSet(t *testing.T) {
	s, log := startCodexFake(t, Options{})
	if s.Steer("x") == nil || s.Interrupt() == nil {
		t.Fatal("steered or interrupted with no turn")
	}
	s.Send("slow", nil)
	collect(t, s, func(evs []Event) bool { return len(evs) > 0 })
	if err := s.Steer("and b.go"); err != nil {
		t.Fatal(err)
	}
	if got := lastText(collect(t, s, ended)); got != "heard: and b.go" {
		t.Fatal(got)
	}
	s.Send("slow", nil)
	collect(t, s, func(evs []Event) bool { return len(evs) > 0 })
	if err := s.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if end := lastEnd(collect(t, s, ended)); end.Stop != proto.ChatStopInterrupted {
		t.Fatal(end)
	}
	if err := s.Set(proto.ChatSetParams{Model: "gpt-x", Effort: "high", Permission: proto.ChatPermFull}); err != nil {
		t.Fatal(err)
	}
	if s.Set(proto.ChatSetParams{PlanSet: true}) == nil || s.Set(proto.ChatSetParams{Permission: "x"}) == nil {
		t.Fatal("refusals")
	}
	s.Send("hi", nil)
	collect(t, s, ended)
	l := readLog(t, log)
	if !strings.Contains(l, `"model":"gpt-x"`) || !strings.Contains(l, `"effort":"high"`) || !strings.Contains(l, `"dangerFullAccess"`) {
		t.Fatal(l)
	}
}

func TestCodexResume(t *testing.T) {
	quiet, _ := startCodexFake(t, Options{Resume: "thr-9"})
	if quiet.Info().Session != "thr-9" {
		t.Fatal(quiet.Info())
	}
	loud, _ := startCodexFake(t, Options{Resume: "thr-9", Replay: true})
	evs := collect(t, loud, func(evs []Event) bool { return len(finalItems(evs, proto.ChatKindAssistant)) > 0 })
	if u := finalItems(evs, proto.ChatKindUser); len(u) != 1 || u[0].Text != "earlier" {
		t.Fatal(dump(evs))
	}
	if _, err := Start(context.Background(), "codex", Options{Argv: []string{fakes["codexfake"]}, Dir: t.TempDir(), Env: os.Environ(), Resume: "missing"}); err == nil {
		t.Fatal("reopened a thread that is not there")
	}
}

func TestCodexExitsMidTurn(t *testing.T) {
	s, _ := startCodexFake(t, Options{})
	s.Send("exit", nil)
	end := lastEnd(collect(t, s, ended))
	if end.Stop != proto.ChatStopAgentEnded && end.Stop != proto.ChatStopFailed {
		t.Fatal(end)
	}
	<-s.Done()
	if !strings.Contains(s.Why(), "boom") {
		t.Fatal(s.Why())
	}
}

func TestUnifiedDiff(t *testing.T) {
	d := unifiedDiff("x", "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n@@ -9,2 +9,2 @@\n c\n-d\n+e\n")
	if d.Added != 2 || d.Removed != 2 || len(d.Hunks) != 2 || d.Hunks[1] != "@@ -9,2 +9,2 @@\n c\n-d\n+e\n" {
		t.Fatalf("%+v %q", d, d.Hunks)
	}
	if e := unifiedDiff("x", ""); len(e.Hunks) != 0 {
		t.Fatal(e)
	}
}

func TestCodexTurnRefRewindAndFork(t *testing.T) {
	s, log := startCodexFake(t, Options{})
	if c := s.Info().Caps; !c.Rewind || !c.Fork || c.ForkLatest {
		t.Fatalf("%+v", c)
	}
	s.Send("hello", nil)
	end := lastEnd(collect(t, s, ended))
	if end.Ref != "turn-1" {
		t.Fatalf("ref %+v", end)
	}
	if err := s.Rewind(""); err == nil {
		t.Fatal("rewound to a turn with no name")
	}
	if err := s.Rewind("turn-1"); err != nil {
		t.Fatal(err)
	}
	if l := readLog(t, log); !strings.Contains(l, `"method":"thread/revert"`) || !strings.Contains(l, `"beforeTurnId":"turn-1"`) {
		t.Fatal(l)
	}
	f, flog := startCodexFake(t, Options{Resume: "thr-1", Fork: true, ForkAt: "turn-1"})
	if f.Info().Session != "thr-1-fork-turn-1" {
		t.Fatal(f.Info())
	}
	if l := readLog(t, flog); !strings.Contains(l, `"method":"thread/fork"`) || !strings.Contains(l, `"lastTurnId":"turn-1"`) || strings.Contains(l, "thread/resume") {
		t.Fatal(l)
	}
}

func TestClaudeCannotRewindAndForksOnlyByCopy(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	c := s.Info().Caps
	if c.Rewind || !c.Fork || !c.ForkLatest || c.Why["rewind"] == "" || c.Why["fork_latest"] == "" {
		t.Fatalf("%+v", c)
	}
	if err := s.Rewind("x"); err == nil {
		t.Fatal("Claude rewound")
	}
	if _, err := Start(context.Background(), "claude", Options{Argv: []string{fakes["claudefake"]}, Env: os.Environ(), Dir: t.TempDir(), Resume: "s", Fork: true}); err == nil {
		t.Fatal("the backend forked Claude")
	}
}

func TestClaudeSubagentTokens(t *testing.T) {
	s, _ := startClaudeFake(t, Options{})
	s.Send("agents", nil)
	evs := collect(t, s, ended)
	// Each update of the subagent's item, in order: begun with none, its
	// message's usage added up (2+9000+900+98), then Claude Code's total.
	var seen []int64
	for _, e := range evs {
		if e.Item != nil && e.Item.Kind == proto.ChatKindSubagent && e.Item.Tool != nil {
			seen = append(seen, e.Item.Tool.Tokens)
		}
	}
	if len(seen) != 3 || seen[0] != 0 || seen[1] != 10000 || seen[2] != 23126 {
		t.Fatalf("tokens %v\n%s", seen, dump(evs))
	}
	all := finalItems(evs, proto.ChatKindSubagent)
	if last := all[len(all)-1]; last.Tool.Status != "completed" || last.Tool.Output != "Found time.Sleep in retry.go:41" {
		t.Fatalf("%s", dump(evs))
	}
}

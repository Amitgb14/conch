package chat

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// fakes are the fake agents in internal/tools, built once for the
// package: no test reaches a real agent or a model.
var fakes = map[string]string{}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "chatfakes")
	if err != nil {
		panic(err)
	}
	_, file, _, _ := runtime.Caller(0)
	for _, name := range []string{"acpfake", "claudefake", "codexfake"} {
		out := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", out, ".")
		cmd.Dir = filepath.Join(filepath.Dir(file), "..", "tools", name)
		if b, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "build %s: %v\n%s", name, err, b)
			os.Exit(1)
		}
		fakes[name] = out
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// collect reads a session's events until ok says enough, or fails.
func collect(t *testing.T, s Session, ok func([]Event) bool) []Event {
	t.Helper()
	var got []Event
	deadline := time.After(15 * time.Second)
	for !ok(got) {
		select {
		case ev := <-s.Events():
			got = append(got, ev)
		case <-deadline:
			t.Fatalf("timed out; got %s", dump(got))
		}
	}
	return got
}

func dump(evs []Event) string {
	var b strings.Builder
	for _, e := range evs {
		switch {
		case e.Item != nil:
			fmt.Fprintf(&b, "\n item %s %s %q partial=%v", e.Item.ID, e.Item.Kind, e.Item.Text, e.Item.Partial)
			if e.Item.Tool != nil {
				fmt.Fprintf(&b, " tool=%+v", *e.Item.Tool)
			}
		case e.Ended != nil:
			fmt.Fprintf(&b, "\n ended %+v", *e.Ended)
		case e.Started:
			b.WriteString("\n started")
		case e.Info != nil:
			fmt.Fprintf(&b, "\n info %+v", *e.Info)
		case e.Problem != "":
			fmt.Fprintf(&b, "\n problem %s", e.Problem)
		}
	}
	return b.String()
}

func ended(evs []Event) bool {
	for _, e := range evs {
		if e.Ended != nil {
			return true
		}
	}
	return false
}

func finalItems(evs []Event, kind string) []proto.ChatItem {
	var out []proto.ChatItem
	for _, e := range evs {
		if e.Item != nil && e.Item.Kind == kind && !e.Item.Partial {
			out = append(out, *e.Item)
		}
	}
	return out
}

func firstItem(evs []Event, kind string) *proto.ChatItem {
	for _, e := range evs {
		if e.Item != nil && e.Item.Kind == kind {
			return e.Item
		}
	}
	return nil
}

func startFake(t *testing.T, backend string, o Options) Session {
	t.Helper()
	if o.Dir == "" {
		o.Dir = t.TempDir()
	}
	o.Env = append(os.Environ(), o.Env...)
	ctx, cancel := context.WithCancel(context.Background())
	s, err := Start(ctx, backend, o)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		cancel()
		select {
		case <-s.Done():
		case <-time.After(10 * time.Second):
			t.Error("the agent never ended")
		}
	})
	return s
}

func TestStartUnknownBackend(t *testing.T) {
	if _, err := Start(context.Background(), "nope", Options{Argv: []string{"x"}}); err == nil {
		t.Fatal("an unknown backend started")
	}
	if _, err := Start(context.Background(), "acp", Options{}); err == nil {
		t.Fatal("started with no command")
	}
	if got := strings.Join(Backends(), ","); got != "acp,claude,codex" {
		t.Fatal(got)
	}
}

func TestACPTurnStreamsAndEnds(t *testing.T) {
	s := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}})
	info := s.Info()
	if info.Session == "" || info.Caps == nil || !info.Caps.Interrupt || info.Caps.Steer || info.Caps.Why["steer"] == "" {
		t.Fatalf("info %+v", info)
	}
	if err := s.Send("hello", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Send("again", nil); err == nil {
		t.Fatal("a second turn started while one runs")
	}
	evs := collect(t, s, ended)
	msgs := finalItems(evs, proto.ChatKindAssistant)
	if len(msgs) != 1 || msgs[0].Text == "" {
		t.Fatalf("messages %s", dump(evs))
	}
	var partial bool
	for _, e := range evs {
		partial = partial || e.Item != nil && e.Item.Partial
	}
	if !partial {
		t.Fatal("nothing streamed")
	}
	if e := evs[len(evs)-1].Ended; e.Stop != proto.ChatStopDone {
		t.Fatalf("stop %+v", e)
	}
	if err := s.Steer("x"); err == nil {
		t.Fatal("steered over ACP")
	}
	for _, p := range []proto.ChatSetParams{{Model: "m"}, {PlanSet: true}, {Effort: "high"}, {Permission: "auto"}} {
		if s.Set(p) == nil {
			t.Fatalf("set %+v was taken", p)
		}
	}
}

func TestACPPermissionIsAnApproval(t *testing.T) {
	s := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}})
	s.Send("perm", nil)
	evs := collect(t, s, func(evs []Event) bool { return firstItem(evs, proto.ChatKindApproval) != nil })
	ask := firstItem(evs, proto.ChatKindApproval)
	if ask.Approval == nil || len(ask.Approval.Options) != 3 || ask.Approval.Options[1].Kind != proto.ChatAllowAlways || ask.Parent != "t1" {
		t.Fatalf("approval %+v", ask)
	}
	if tool := firstItem(evs, proto.ChatKindTool); tool == nil || tool.Tool.Status != "running" {
		t.Fatalf("tool %s", dump(evs))
	}
	if err := s.Answer("nope", proto.ChatAnswer{Option: "allow"}); err == nil {
		t.Fatal("answered an item that asks nothing")
	}
	if err := s.Answer(ask.ID, proto.ChatAnswer{Option: "always"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Answer(ask.ID, proto.ChatAnswer{Option: "allow"}); err == nil {
		t.Fatal("answered twice")
	}
	evs = collect(t, s, ended)
	text := ""
	for _, m := range finalItems(evs, proto.ChatKindAssistant) {
		text += m.Text
	}
	if !strings.Contains(text, "always") {
		t.Fatalf("the agent was not told the answer: %s", dump(evs))
	}
	var done bool
	for _, it := range finalItems(evs, proto.ChatKindTool) {
		done = done || it.Tool.Status == "completed"
	}
	if !done {
		t.Fatalf("tool never completed: %s", dump(evs))
	}
}

func TestACPInterrupt(t *testing.T) {
	s := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}})
	s.Send("slow", nil)
	collect(t, s, func(evs []Event) bool { return len(evs) > 0 })
	if err := s.Interrupt(); err != nil {
		t.Fatal(err)
	}
	evs := collect(t, s, ended)
	if e := evs[len(evs)-1].Ended; e.Stop != proto.ChatStopInterrupted {
		t.Fatalf("stop %+v", e)
	}
}

func TestACPEditIsADiffAndPlanIsTodos(t *testing.T) {
	dir := t.TempDir()
	s := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}, Dir: dir})
	s.Send("edit notes.txt hello there", nil)
	evs := collect(t, s, ended)
	d := firstItem(evs, proto.ChatKindDiff)
	if d == nil || d.Diff == nil || !strings.HasSuffix(d.Diff.Path, "notes.txt") || d.Diff.Added == 0 || len(d.Diff.Hunks) == 0 {
		t.Fatalf("diff %s", dump(evs))
	}
	s.Send("plan", nil)
	evs = collect(t, s, ended)
	td := firstItem(evs, proto.ChatKindTodos)
	if td == nil || len(td.Todos) == 0 {
		t.Fatalf("todos %s", dump(evs))
	}
}

func TestACPResumeReplaysOnlyWhenAsked(t *testing.T) {
	store := t.TempDir()
	env := []string{"ACPFAKE_DIR=" + store}
	dir := t.TempDir()
	s := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}, Env: env, Dir: dir})
	s.Send("hello", nil)
	collect(t, s, ended)
	id := s.Info().Session
	s.Close()
	<-s.Done()

	quiet := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}, Env: env, Dir: dir, Resume: id})
	if quiet.Info().Session != id {
		t.Fatal(quiet.Info())
	}
	select {
	case ev := <-quiet.Events():
		t.Fatalf("history given to a chat that has it: %s", dump([]Event{ev}))
	case <-time.After(300 * time.Millisecond):
	}
	loud := startFake(t, "acp", Options{Argv: []string{fakes["acpfake"]}, Env: env, Dir: dir, Resume: id, Replay: true})
	evs := collect(t, loud, func(evs []Event) bool { return len(finalItems(evs, proto.ChatKindUser)) > 0 })
	if u := finalItems(evs, proto.ChatKindUser); u[0].Text != "hello" {
		t.Fatalf("%s", dump(evs))
	}
	if _, err := Start(context.Background(), "acp", Options{Argv: []string{fakes["acpfake"]}, Env: append(os.Environ(), env...), Dir: dir, Resume: "missing"}); err == nil {
		t.Fatal("a session that is not there was reopened")
	}
}

func TestACPAgentExits(t *testing.T) {
	_, err := Start(context.Background(), "acp", Options{Argv: []string{fakes["acpfake"]}, Env: append(os.Environ(), "ACPFAKE_MODE=exit-init"), Dir: t.TempDir()})
	if err == nil {
		t.Fatal("started an agent that died")
	}
}

func TestDiff(t *testing.T) {
	d := Diff("a.go", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "1\n2\nthree\n4\n5\n6\n7\n8\n9\n10\neleven\n12\n13\n", false)
	if d.Added != 3 || d.Removed != 2 || len(d.Hunks) != 2 {
		t.Fatalf("%+v", d)
	}
	if !strings.HasPrefix(d.Hunks[0], "@@ -1,6 +1,6 @@\n 1\n 2\n-3\n+three\n") {
		t.Fatalf("%q", d.Hunks[0])
	}
	if !strings.Contains(d.Hunks[1], "+13\n") {
		t.Fatalf("%q", d.Hunks[1])
	}
	created := Diff("n.txt", "", "a\nb\n", true)
	if !created.Created || created.Added != 2 || created.Removed != 0 || created.Hunks[0] != "@@ -0,0 +1,2 @@\n+a\n+b\n" {
		t.Fatalf("%+v %q", created, created.Hunks)
	}
	if same := Diff("x", "a\n", "a\n", false); len(same.Hunks) != 0 || same.Added+same.Removed != 0 {
		t.Fatal(same)
	}
	// Close changes share a hunk.
	near := Diff("x", "a\nb\nc\nd\ne\n", "A\nb\nc\nd\nE\n", false)
	if len(near.Hunks) != 1 {
		t.Fatalf("%q", near.Hunks)
	}
}

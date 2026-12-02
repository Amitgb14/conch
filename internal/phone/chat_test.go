package phone

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// A Chat session on the phone: read through the gateway, sent to, its
// approval answered and its turn stopped, as Conch.app does — through the
// pane's own server. A device that may only look cannot send; a terminal
// pane is no chat.
func TestChatThroughTheGateway(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "acpfake")
	if out, err := exec.Command("go", "build", "-o", fake, "../tools/acpfake").CombinedOutput(); err != nil {
		t.Fatalf("building acpfake: %v\n%s", err, out)
	}
	data := t.TempDir()
	f := newFixtureAgents(t, map[string]string{
		"fake": fmt.Sprintf("agent = \"fake\"\nlabel = \"Fake ACP\"\n[acp]\ncommand = %q\nenv = [\"ACPFAKE_DIR=%s\"]\n", fake, data),
	})
	p := f.pair(PermReply)
	viewer := f.pair(PermView)

	var info proto.PaneInfo
	f.call(proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "fake", Chat: true, Cwd: f.dir, Cols: 80, Rows: 24}, &info)
	ref := "local:" + info.ID
	view := func() ChatView {
		var v ChatView
		if status := p.get("/api/chat?pane="+ref, &v); status != 200 {
			t.Fatalf("GET /api/chat: %d", status)
		}
		return v
	}
	until := func(what string, ok func(ChatView) bool) ChatView {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if v := view(); ok(v) {
				return v
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s: %+v", what, view())
		return ChatView{}
	}
	has := func(v ChatView, kind, prefix string) (proto.ChatItem, bool) {
		for _, it := range v.Items {
			if it.Kind == kind && strings.HasPrefix(it.Text, prefix) {
				return it, true
			}
		}
		return proto.ChatItem{}, false
	}
	v := until("the chat ready", func(v ChatView) bool { return v.State != nil && v.State.Attached && v.State.State == proto.ChatIdle })
	if v.Pane != ref || v.Items == nil || v.Queue == nil {
		t.Fatalf("%+v", v)
	}

	// A message, its answer.
	var sent ChatSendResult
	if status, aerr := p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "hello"}, &sent); status != 200 || sent.Done != "sent" || sent.Pane != ref {
		t.Fatalf("send: %d %v %+v", status, aerr, sent)
	}
	until("the answer", func(v ChatView) bool { _, ok := has(v, proto.ChatKindAssistant, "Hello, world"); return ok })

	// An approval, answered from the phone.
	p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "perm"}, nil)
	v = until("the approval", func(v ChatView) bool { return v.State != nil && v.State.State == proto.ChatBlocked })
	var ask proto.ChatItem
	for _, it := range v.Items {
		if it.Kind == proto.ChatKindApproval && it.Answer == nil {
			ask = it
		}
	}
	if status, aerr := p.post("/api/chat/answer", ChatAnswerRequest{Pane: ref, Item: ask.ID, Ver: ask.Ver, Option: "allow"}, nil); status != 204 && status != 200 {
		t.Fatalf("answer: %d %v", status, aerr)
	}
	until("the answer taken", func(v ChatView) bool { _, ok := has(v, proto.ChatKindAssistant, "chose:allow"); return ok })

	// A turn stopped from the phone.
	until("idle again", func(v ChatView) bool { return v.State != nil && v.State.State == proto.ChatIdle })
	p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "slow"}, nil)
	until("working", func(v ChatView) bool { return v.State != nil && v.State.State == proto.ChatWorking })
	if status, aerr := p.post("/api/chat/stop", ChatStopRequest{Pane: ref}, nil); status != 204 && status != 200 {
		t.Fatalf("stop: %d %v", status, aerr)
	}
	until("stopped", func(v ChatView) bool {
		return v.State != nil && v.State.State == proto.ChatIdle && v.State.Stop == proto.ChatStopInterrupted
	})

	// A message queued while it works, changed and then dropped.
	p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "slow"}, nil)
	until("working again", func(v ChatView) bool { return v.State != nil && v.State.State == proto.ChatWorking })
	if status, aerr := p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "then this", Dispatch: proto.ChatDispatchQueue}, &sent); status != 200 || sent.Done != "queued" {
		t.Fatalf("queue: %d %v %+v", status, aerr, sent)
	}
	q := until("the queue", func(v ChatView) bool { return len(v.Queue) == 1 }).Queue[0]
	if status, aerr := p.post("/api/chat/queue", ChatQueueRequest{Pane: ref, Item: q.ID, Text: "then that"}, nil); status != 204 && status != 200 {
		t.Fatalf("edit: %d %v", status, aerr)
	}
	until("the edit", func(v ChatView) bool { return len(v.Queue) == 1 && v.Queue[0].Text == "then that" })
	if status, _ := p.post("/api/chat/queue", ChatQueueRequest{Pane: ref, Item: q.ID, Action: "shuffle"}, nil); status != 400 {
		t.Fatalf("an action that is none: %d", status)
	}
	if status, aerr := p.post("/api/chat/queue", ChatQueueRequest{Pane: ref, Item: q.ID, Action: "drop"}, nil); status != 204 && status != 200 {
		t.Fatalf("drop: %d %v", status, aerr)
	}
	until("dropped", func(v ChatView) bool { return len(v.Queue) == 0 })
	p.post("/api/chat/stop", ChatStopRequest{Pane: ref}, nil)
	until("stopped again", func(v ChatView) bool { return v.State != nil && v.State.State == proto.ChatIdle })

	// Waiting, a chat's question on the agent list is the chat's own —
	// the approval and its options, not a menu read off the host's screen —
	// and answering it there answers the chat.
	p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "perm"}, nil)
	q2 := p.waiting(info.ID, func(q *Question) bool { return len(q.Choices) == 3 })
	if q2.Text != "Write notes.txt" || q2.Choices[0].Label != "Allow once" || q2.Choices[2].Label != "Reject" || q2.Choices[1].Choice != "2" {
		t.Fatalf("the chat's question on the list: %+v", q2)
	}
	// The pane list, which the app's home screen draws, says the same.
	var panes PaneList
	p.get("/api/panes", &panes)
	if i := slices.IndexFunc(panes.Panes, func(x Pane) bool { return x.Pane == ref }); i < 0 || panes.Panes[i].Question == nil || panes.Panes[i].Question.ID != q2.ID {
		t.Fatalf("the pane list's question: %+v", panes.Panes)
	}
	if status, aerr := p.post("/api/answer", AnswerRequest{Pane: ref, QuestionID: "q_stale", Choice: "3"}, nil); status != 409 || aerr.Code != CodeQuestionChanged {
		t.Fatalf("a stale question answered: %d %v", status, aerr)
	}
	var ans AnswerResponse
	if status, aerr := p.post("/api/answer", AnswerRequest{Pane: ref, QuestionID: q2.ID, Choice: "3"}, &ans); status != 200 || !ans.Sent {
		t.Fatalf("answer from the list: %d %v", status, aerr)
	}
	v = until("the rejection taken", func(v ChatView) bool { _, ok := has(v, proto.ChatKindAssistant, "chose:reject"); return ok })
	for _, it := range v.Items {
		if it.Kind == proto.ChatKindApproval && it.Answer != nil && it.Answer.Option == "reject" && it.AnsweredBy != "phone" {
			t.Errorf("answered by %q", it.AnsweredBy)
		}
	}
	until("idle after it", func(v ChatView) bool { return v.State != nil && v.State.State == proto.ChatIdle })

	// What changed since: only that.
	full := view()
	var since ChatView
	viewer.get(fmt.Sprintf("/api/chat?pane=%s&epoch=%s&seq=%d", ref, full.Epoch, full.Seq), &since)
	if len(since.Items) != 0 || since.Seq != full.Seq {
		t.Fatalf("nothing new since %d, got %d items at %d", full.Seq, len(since.Items), since.Seq)
	}

	// Looking only: read, not send.
	if status, _ := viewer.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "hi"}, nil); status != 403 {
		t.Fatalf("a viewer sent: %d", status)
	}
	// Refused before reaching the server.
	if status, _ := p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "  "}, nil); status != 400 {
		t.Fatalf("an empty message: %d", status)
	}
	if status, _ := p.post("/api/chat/send", ChatSendRequest{Pane: ref, Text: "x", Dispatch: "later"}, nil); status != 400 {
		t.Fatalf("a dispatch that is none: %d", status)
	}
	if status, _ := p.post("/api/chat/answer", ChatAnswerRequest{Pane: ref}, nil); status != 400 {
		t.Fatalf("an answer to nothing: %d", status)
	}
	if status, b := p.do("GET", "/api/chat", nil); status != 400 || !strings.Contains(string(b), CodeBadRequest) {
		t.Fatalf("no pane: %d %s", status, b)
	}
	// A terminal pane is no chat: the server says so.
	var term proto.PaneInfo
	f.call(proto.MethodPaneCreate, proto.PaneCreateParams{Command: []string{"/bin/cat"}, Cwd: f.dir, Cols: 80, Rows: 24}, &term)
	if status, b := p.do("GET", "/api/chat?pane=local:"+term.ID, nil); status == 200 || !strings.Contains(string(b), "Chat") {
		t.Fatalf("a terminal pane read as a chat: %d %s", status, b)
	}
}

// The phone knows which panes are chats, and a chat is an agent's from
// its start, before its agent is seen.
func TestPaneSaysChat(t *testing.T) {
	p := buildPane("local", proto.PaneInfo{ID: "p1", Name: "fix", Chat: true, Agent: &proto.AgentStatus{Name: "claude", State: proto.AgentIdle}}, nil, nil)
	if !p.Chat || p.Kind != KindAgent {
		t.Fatalf("%+v", p)
	}
	early := buildPane("local", proto.PaneInfo{ID: "p2", Name: "new", Chat: true}, nil, nil)
	if !early.Chat || early.Kind != KindAgent {
		t.Fatalf("a chat before its agent is seen: %+v", early)
	}
	if term := buildPane("local", proto.PaneInfo{ID: "p3", Name: "zsh"}, nil, nil); term.Chat || term.Kind != KindTerminal {
		t.Fatalf("%+v", term)
	}
}

// A picture a reply names comes to the phone, read on the pane's own
// machine; a file the chat never named, one that is no picture, one that
// is not there or too large does not.
func TestChatPicture(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "acpfake")
	if out, err := exec.Command("go", "build", "-o", fake, "../tools/acpfake").CombinedOutput(); err != nil {
		t.Fatalf("building acpfake: %v\n%s", err, out)
	}
	f := newFixtureAgents(t, map[string]string{
		"fake": fmt.Sprintf("agent = \"fake\"\nlabel = \"Fake ACP\"\n[acp]\ncommand = %q\nenv = [\"ACPFAKE_DIR=%s\"]\n", fake, t.TempDir()),
	})
	png := []byte("\x89PNG\r\n\x1a\n not really, but the bytes are what matter")
	os.WriteFile(filepath.Join(f.dir, "chart.png"), png, 0o600)
	os.WriteFile(filepath.Join(f.dir, "secret.png"), png, 0o600)
	os.WriteFile(filepath.Join(f.dir, "notes.txt"), []byte("hi"), 0o600)
	big := make([]byte, maxPicture+1)
	os.WriteFile(filepath.Join(f.dir, "big.png"), big, 0o600)
	p := f.pair(PermView)
	var info proto.PaneInfo
	f.call(proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "fake", Chat: true, Cwd: f.dir, Cols: 80, Rows: 24}, &info)
	ref := "local:" + info.ID
	var item string
	deadline := time.Now().Add(30 * time.Second)
	sent := false
	for item == "" && time.Now().Before(deadline) {
		var v ChatView
		p.get("/api/chat?pane="+ref, &v)
		if !sent && v.State != nil && v.State.Attached && v.State.State == proto.ChatIdle {
			f.call(proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "show chart.png notes.txt gone.png big.png"}, nil)
			sent = true
		}
		for _, it := range v.Items {
			if it.Kind == proto.ChatKindAssistant && strings.Contains(it.Text, "chart.png") {
				item = it.ID
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if item == "" {
		t.Fatal("no reply naming the picture")
	}
	get := func(path string) (int, ChatPicture, string) {
		var pic ChatPicture
		status, b := p.do("GET", "/api/chat/picture?pane="+ref+"&item="+item+"&path="+path, nil)
		json.Unmarshal(b, &pic)
		return status, pic, string(b)
	}
	if status, pic, b := get("chart.png"); status != 200 || string(pic.Data) != string(png) || pic.Type != "image/png" || pic.Path != filepath.Join(f.dir, "chart.png") {
		t.Fatalf("the picture: %d %+v %s", status, pic, b)
	}
	for path, want := range map[string]int{"secret.png": 403, "notes.txt": 400, "gone.png": 404, "big.png": 413} {
		if status, _, b := get(path); status != want {
			t.Errorf("%s: %d, want %d: %s", path, status, want, b)
		}
	}
	if status, _, _ := get(""); status != 400 {
		t.Errorf("no path: %d", status)
	}
}

// A chat's question: an approval's options, one question's choices, and
// no buttons for a question of several parts or answers; a new version
// of the item is a new question.
func TestChatQuestion(t *testing.T) {
	since := time.Unix(100, 0)
	p := proto.PaneInfo{ID: "p1", Chat: true, Agent: &proto.AgentStatus{State: proto.AgentBlocked, Message: "Bash rm x", Since: since}}
	if q := chatQuestion(p, nil); q.Text != "Bash rm x" || len(q.Choices) != 0 {
		t.Fatalf("nothing found waiting: %+v", q)
	}
	one := &proto.ChatItem{ID: "q1", Ver: 3, Question: &proto.ChatQuestionAsk{Questions: []proto.ChatAsk{{Question: "Which?", Options: []proto.ChatChoice{{Label: "A"}, {Label: "B"}}}}}}
	q := chatQuestion(p, one)
	if q.Text != "Which?" || len(q.Choices) != 2 || q.Choices[1] != (Choice{Choice: "2", Label: "B"}) {
		t.Fatalf("one question: %+v", q)
	}
	one.Ver = 4
	if chatQuestion(p, one).ID == q.ID {
		t.Error("a changed item kept its question's ID")
	}
	one.Question.Questions[0].Multi = true
	if q := chatQuestion(p, one); len(q.Choices) != 0 {
		t.Errorf("several answers given buttons: %+v", q)
	}
	two := &proto.ChatItem{ID: "q2", Question: &proto.ChatQuestionAsk{Questions: []proto.ChatAsk{{Question: "First?", Options: []proto.ChatChoice{{Label: "A"}}}, {Question: "Second?"}}}}
	if q := chatQuestion(p, two); q.Text != "First?" || len(q.Choices) != 0 {
		t.Errorf("several questions: %+v", q)
	}
	if chatQuestion(proto.PaneInfo{ID: "p1", Agent: &proto.AgentStatus{State: proto.AgentWorking}}, one) != nil {
		t.Error("a question while it works")
	}
	items := []proto.ChatItem{{ID: "a", Approval: &proto.ChatApprovalAsk{Title: "x"}, Answer: &proto.ChatAnswer{Option: "y"}},
		{ID: "b", Approval: &proto.ChatApprovalAsk{Title: "x"}, EndedAs: proto.ChatEndedTurn}, {ID: "c", Question: two.Question}}
	if w := chatWaiting(items); w == nil || w.ID != "c" {
		t.Errorf("waiting: %+v", w)
	}
}

// A new chat from the phone (board 16): an agent started as a chat, a
// picture attached to it and sent with its first message; a task started
// as a chat; a file attached before anything starts, into the project's
// folder or home; and the machine list saying which machines can.
func TestNewChatFromThePhone(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "acpfake")
	if out, err := exec.Command("go", "build", "-o", fake, "../tools/acpfake").CombinedOutput(); err != nil {
		t.Fatalf("building acpfake: %v\n%s", err, out)
	}
	f := newFixtureAgents(t, map[string]string{
		"fake": fmt.Sprintf("agent = \"fake\"\nlabel = \"Fake ACP\"\n[acp]\ncommand = %q\nenv = [\"ACPFAKE_DIR=%s\"]\n", fake, t.TempDir()),
	})
	p := f.pair(PermFull)
	var ms MachineList
	p.get("/api/machines", &ms)
	if len(ms.Machines) == 0 || !ms.Machines[0].Chat || !ms.Machines[0].ChatTasks {
		t.Fatalf("this computer can start chats: %+v", ms.Machines)
	}

	// An agent as a chat, no first message yet; a picture attached to it;
	// then the message with the picture.
	var np NewPaneResponse
	if status, aerr := p.post("/api/panes", NewPaneRequest{Kind: KindAgent, Agent: "fake", Chat: true}, &np); status != 200 {
		t.Fatalf("new chat: %d %v", status, aerr)
	}
	var list PaneList
	p.get("/api/panes", &list)
	if i := slices.IndexFunc(list.Panes, func(x Pane) bool { return x.Pane == np.Pane }); i < 0 || !list.Panes[i].Chat {
		t.Fatalf("not a chat: %+v", list.Panes)
	}
	var at AttachResponse
	if status, aerr := p.attachFile(np.Pane, "shot.png", []byte("png"), &at); status != 200 || at.Path == "" {
		t.Fatalf("attach: %d %v", status, aerr)
	}
	var sent ChatSendResult
	if status, aerr := p.post("/api/chat/send", ChatSendRequest{Pane: np.Pane, Text: "hello", Files: []string{at.Path}, Dispatch: proto.ChatDispatchQueue}, &sent); status != 200 {
		t.Fatalf("first message: %d %v", status, aerr)
	}
	defer func() {
		if t.Failed() {
			var v ChatView
			p.get("/api/chat?pane="+np.Pane, &v)
			b, _ := json.Marshal(v)
			t.Logf("chat: %s", b)
		}
	}()
	waitChat(t, "the message with its picture", func() bool {
		var v ChatView
		p.get("/api/chat?pane="+np.Pane, &v)
		for _, it := range v.Items {
			if it.Kind == proto.ChatKindUser && slices.Contains(it.Files, at.Path) {
				return true
			}
		}
		return false
	})

	// A file before anything starts: into the project's folder, or home.
	repo := filepath.Join(f.dir, "repo")
	os.MkdirAll(repo, 0o700)
	git := exec.Command("sh", "-c", "git init -q -b main && git -c user.email=t@t -c user.name=t commit -q --allow-empty -m init")
	git.Dir = repo
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var proj proto.ProjectInfo
	f.call(proto.MethodProjectAdd, proto.ProjectAddParams{Path: repo}, &proj)
	var before AttachResponse
	if status, aerr := p.attachTo(url.Values{"project": {proj.ID}, "name": {"spec.txt"}}, []byte("spec"), &before); status != 200 ||
		before.Path != filepath.Join(repo, ".conch/attachments/spec.txt") || before.Pane != "" {
		t.Fatalf("attach into the project: %d %v %+v", status, aerr, before)
	}
	var home AttachResponse
	if status, aerr := p.attachTo(url.Values{"name": {"note.txt"}}, []byte("n"), &home); status != 200 || !strings.HasSuffix(home.Path, "/.conch/attachments/note.txt") {
		t.Fatalf("attach into home: %d %v %+v", status, aerr, home)
	}
	// The web app sends a file as base64, the one way that crosses the
	// relay too (its frames carry text).
	var enc AttachResponse
	if status, aerr := p.attachTo(url.Values{"project": {proj.ID}, "name": {"bin.png"}, "enc": {"base64"}},
		[]byte(base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 0xff, 0x00})), &enc); status != 200 {
		t.Fatalf("base64: %d %v", status, aerr)
	}
	if b, _ := os.ReadFile(enc.Path); string(b) != "\x89P\xff\x00" || enc.Size != 4 {
		t.Fatalf("decoded: %q size %d", b, enc.Size)
	}
	if status, _ := p.attachTo(url.Values{"name": {"x"}, "enc": {"base64"}}, []byte("not base64!"), nil); status != 400 {
		t.Fatalf("bad base64: %d", status)
	}
	if status, _ := p.attachTo(url.Values{"name": {"x"}, "enc": {"hex"}}, []byte("00"), nil); status != 400 {
		t.Fatalf("an encoding that is none: %d", status)
	}
	if status, _ := p.attachTo(url.Values{"project": {"nope"}, "name": {"x"}}, []byte("x"), nil); status != 404 {
		t.Fatalf("an unknown project: %d", status)
	}

	// A task as a chat.
	var task TaskResponse
	if status, aerr := p.post("/api/task", TaskRequest{Project: proj.ID, Prompt: "hello from a task", Agent: "fake", Chat: true}, &task); status != 200 {
		t.Fatalf("task as a chat: %d %v", status, aerr)
	}
	p.get("/api/panes", &list)
	if i := slices.IndexFunc(list.Panes, func(x Pane) bool { return x.Pane == task.Pane }); i < 0 || !list.Panes[i].Chat {
		t.Fatalf("the task is not a chat: %+v", list.Panes)
	}
}

// A chat's model, effort, permission and plan mode from the phone
// (board 17), and the model a new chat starts on. Who may: a device that
// may reply changes the model and plan mode; only one with full control
// changes the permission, since Full Access is the agent asking nobody.
func TestChatSettingsFromThePhone(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "claudefake")
	if out, err := exec.Command("go", "build", "-o", fake, "../tools/claudefake").CombinedOutput(); err != nil {
		t.Fatalf("building claudefake: %v\n%s", err, out)
	}
	f := newFixture(t)
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	b, _ := os.ReadFile(fake)
	os.WriteFile(filepath.Join(bin, "claude"), b, 0o700)
	full, reply, view := f.pair(PermFull), f.pair(PermReply), f.pair(PermView)

	var np NewPaneResponse
	if status, aerr := full.post("/api/panes", NewPaneRequest{Kind: KindAgent, Agent: "claude", Chat: true, ChatModel: "sonnet"}, &np); status != 200 {
		t.Fatalf("new chat: %d %v", status, aerr)
	}
	state := func() *proto.ChatState {
		var v ChatView
		full.get("/api/chat?pane="+np.Pane, &v)
		return v.State
	}
	waitChat(t, "the chat up", func() bool { s := state(); return s != nil && s.Attached && s.State == proto.ChatIdle })
	var info proto.PaneList
	f.call(proto.MethodPaneList, nil, &info)
	if i := slices.IndexFunc(info.Panes, func(p proto.PaneInfo) bool { return "local:"+p.ID == np.Pane }); i < 0 ||
		!strings.Contains(strings.Join(info.Panes[i].Command, " "), "-model sonnet") {
		t.Fatalf("not started on its model: %+v", info.Panes)
	}

	if status, aerr := reply.post("/api/chat/set", ChatSetRequest{Pane: np.Pane, Model: "opus"}, nil); status != 204 && status != 200 {
		t.Fatalf("model: %d %v", status, aerr)
	}
	waitChat(t, "the model changed", func() bool { return state().Model == "opus" })
	plan := true
	if status, aerr := reply.post("/api/chat/set", ChatSetRequest{Pane: np.Pane, Plan: &plan}, nil); status != 204 && status != 200 {
		t.Fatalf("plan: %d %v", status, aerr)
	}
	waitChat(t, "plan mode", func() bool { return state().Plan })
	if status, _ := reply.post("/api/chat/set", ChatSetRequest{Pane: np.Pane, Permission: proto.ChatPermFull}, nil); status != 403 {
		t.Fatalf("a device that may only reply gave Full Access: %d", status)
	}
	if status, _ := view.post("/api/chat/set", ChatSetRequest{Pane: np.Pane, Model: "sonnet"}, nil); status != 403 {
		t.Fatalf("a viewer changed the model: %d", status)
	}
	if status, aerr := full.post("/api/chat/set", ChatSetRequest{Pane: np.Pane, Permission: proto.ChatPermAcceptEdits}, nil); status != 204 && status != 200 {
		t.Fatalf("permission: %d %v", status, aerr)
	}
	waitChat(t, "the permission changed", func() bool { return state().Permission == proto.ChatPermAcceptEdits })
	if status, _ := full.post("/api/chat/set", ChatSetRequest{Pane: np.Pane, Permission: "root"}, nil); status != 400 {
		t.Fatalf("a permission that is none: %d", status)
	}
	if status, _ := full.post("/api/chat/set", ChatSetRequest{Pane: np.Pane}, nil); status != 400 {
		t.Fatalf("nothing to change: %d", status)
	}
}

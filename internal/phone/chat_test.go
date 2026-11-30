package phone

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
		deadline := time.Now().Add(20 * time.Second)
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
	deadline := time.Now().Add(20 * time.Second)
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

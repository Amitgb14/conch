package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// fakeMail is a server that keeps mail as the real one answers.
type fakeMail struct {
	mu   sync.Mutex
	mail []proto.Mail
	// replyAfter replies to a message this many takes into a wait; 0
	// never replies.
	replyAfter int
	takes      int
	// end ends a message instead, with this state.
	end string
}

func (f *fakeMail) handle(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch msg.Method {
	case proto.MethodMailSend:
		var p proto.MailSendParams
		json.Unmarshal(msg.Params, &p)
		if p.To == "p9" {
			return nil, proto.Errorf(proto.ErrOutOfScope, "the claude agent in p1 may not send mail to p9: it did not start it")
		}
		m := proto.Mail{ID: "m" + string(rune('1'+len(f.mail))), FromLabel: "you", To: p.To, Pane: p.To, Text: p.Text,
			State: proto.MailHeld, Why: "waiting for " + p.To + " to finish its turn", Sent: time.Now()}
		if p.WaitSecs > 0 {
			m.WaitUntil = time.Now().Add(time.Duration(p.WaitSecs) * time.Second)
		}
		f.mail = append(f.mail, m)
		return m, nil
	case proto.MethodMailGet:
		var ref proto.MailRef
		json.Unmarshal(msg.Params, &ref)
		for i := range f.mail {
			m := &f.mail[i]
			if m.ID != ref.ID {
				continue
			}
			if ref.Take {
				f.takes++
			}
			if f.end != "" && f.takes >= 1 {
				m.State, m.Why = f.end, "pane p2 has ended"
			}
			if f.replyAfter > 0 && f.takes >= f.replyAfter && m.Open() {
				m.State = proto.MailReplied
				m.Replies = []proto.MailReply{{FromLabel: "ui (claude, p2)", Text: "total, not amount", At: time.Now()}}
			}
			if ref.Take && m.State == proto.MailReplied {
				m.ReplyTaken = true
			}
			return *m, nil
		}
		return nil, proto.Errorf(proto.ErrNotFound, "no message %q", ref.ID)
	case proto.MethodMailReply:
		var p proto.MailReplyParams
		json.Unmarshal(msg.Params, &p)
		for i := range f.mail {
			if f.mail[i].ID == p.ID {
				f.mail[i].State = proto.MailReplied
				f.mail[i].Replies = append(f.mail[i].Replies, proto.MailReply{FromLabel: "you", Text: p.Text})
				return f.mail[i], nil
			}
		}
		return nil, proto.Errorf(proto.ErrNotFound, "no message %q", p.ID)
	case proto.MethodMailList:
		return proto.MailList{Mail: slices.Clone(f.mail)}, nil
	case proto.MethodMailCancel, proto.MethodMailDeliver:
		var ref proto.MailRef
		json.Unmarshal(msg.Params, &ref)
		for i := range f.mail {
			if f.mail[i].ID == ref.ID {
				if f.mail[i].State != proto.MailHeld {
					return nil, proto.Errorf(proto.ErrBadRequest, "%s is %s, not held", ref.ID, f.mail[i].State)
				}
				f.mail[i].State = proto.MailCancelled
				if msg.Method == proto.MethodMailDeliver {
					f.mail[i].State = proto.MailDelivered
				}
				return f.mail[i], nil
			}
		}
		return nil, proto.Errorf(proto.ErrNotFound, "no message %q", ref.ID)
	case proto.MethodPaneList:
		return proto.PaneList{Panes: []proto.PaneInfo{{ID: "p2", Name: "ui", State: proto.PaneRunning}}}, nil
	}
	return nil, proto.Errorf(proto.ErrUnknown, "?")
}

func mailTestPoll(t *testing.T) {
	old := mailPoll
	mailPoll = 10 * time.Millisecond
	t.Cleanup(func() { mailPoll = old })
}

func TestMailCommands(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	f := &fakeMail{}
	srv.setHandle(f.handle)
	run := func(input string, args ...string) (string, error) {
		var err error
		out, _ := a4Capture(t, input, func() { err = runMail(args) })
		return out, err
	}

	out, err := run("", "send", "p2", "which", "field?")
	if err != nil || out != "m1 held: waiting for p2 to finish its turn\n" {
		t.Fatalf("send: %q %v", out, err)
	}
	var sp proto.MailSendParams
	srv.params(t, proto.MethodMailSend, &sp)
	if sp != (proto.MailSendParams{To: "p2", Text: "which field?"}) {
		t.Fatalf("send params %+v", sp)
	}
	// TEXT - is stdin, for anything long or quoted.
	if _, err = run("line one\n\"quoted\" line two\n", "send", "ui", "-"); err != nil {
		t.Fatal(err)
	}
	srv.params(t, proto.MethodMailSend, &sp)
	if sp.Text != "line one\n\"quoted\" line two\n" || sp.To != "ui" {
		t.Fatalf("stdin %+v", sp)
	}
	if out, err = run("", "reply", "m1", "use", "total"); err != nil || !strings.Contains(out, "replied to m1") {
		t.Fatalf("reply: %q %v", out, err)
	}
	if out, err = run("", "ls"); err != nil || !strings.Contains(out, "ID") || !strings.Contains(out, "m2") || !strings.Contains(out, "held: waiting for ui") || !strings.Contains(out, "line one \"quoted\" line two") {
		t.Fatalf("ls: %q %v", out, err)
	}
	if out, err = run("", "ls", "-json"); err != nil || !strings.Contains(out, `"id": "m1"`) {
		t.Fatalf("ls -json: %q %v", out, err)
	}
	if _, err = run("", "ls", "-pane", "ui"); err != nil {
		t.Fatal(err)
	}
	var lp proto.MailListParams
	srv.params(t, proto.MethodMailList, &lp)
	if lp.Pane != "p2" {
		t.Fatalf("ls -pane by name: %+v", lp)
	}
	if out, err = run("", "show", "m1"); err != nil || !strings.Contains(out, "m1 from you to p2 · replied") || !strings.Contains(out, "reply from you") || !strings.Contains(out, "use total") {
		t.Fatalf("show: %q %v", out, err)
	}
	if out, err = run("", "deliver", "m2"); err != nil || out != "m2 delivered\n" {
		t.Fatalf("deliver: %q %v", out, err)
	}
	run("", "send", "p2", "third")
	if out, err = run("", "cancel", "m3"); err != nil || out != "m3 cancelled\n" {
		t.Fatalf("cancel: %q %v", out, err)
	}
	// A refusal is exit 3 (mailRefused), with the server's words.
	var refused mailRefused
	if _, err = run("", "cancel", "m3"); !errors.As(err, &refused) || !strings.Contains(err.Error(), "m3 is cancelled, not held") {
		t.Fatalf("cancel twice: %v", err)
	}
	if _, err = run("", "send", "p9", "x"); !errors.As(err, &refused) || !strings.Contains(err.Error(), "may not send mail to p9") {
		t.Fatalf("out of scope: %v", err)
	}
	for _, args := range [][]string{{"bogus"}, {"send", "p2"}, {"send"}, {"reply", "m1"}, {"show"}, {"wait"}, {"cancel"}, {"deliver", "a", "b"}, {"ls", "x"}, {"send", "-wait", "-1s", "p2", "x"}} {
		if _, err := run("", args...); err == nil {
			t.Errorf("mail %v was taken", args)
		}
	}

	// A server from before mail is named, with what to do.
	srv.setHello(func(int) proto.HelloResult {
		h := currentHello(0)
		h.Capabilities = slices.DeleteFunc(slices.Clone(h.Capabilities), func(c string) bool { return c == proto.CapMail })
		return h
	})
	if _, err := run("", "ls"); err == nil || !strings.Contains(err.Error(), "predates mail") {
		t.Fatalf("old server: %v", err)
	}
	if r := a4MCPOne(t, "mail_inbox", nil); !r.Result.IsError {
		t.Fatal("mail_inbox on an old server")
	}
}

// send -wait prints the reply and takes it, so it is not typed into the
// sender as well.
func TestMailSendWaitsForTheReply(t *testing.T) {
	a4Env(t)
	mailTestPoll(t)
	srv := startA4Server(t, config.SocketPath())
	f := &fakeMail{replyAfter: 3}
	srv.setHandle(f.handle)
	var err error
	out, _ := a4Capture(t, "", func() { err = runMail([]string{"send", "-wait", "1m", "p2", "which?"}) })
	if err != nil || out != "total, not amount\n" {
		t.Fatalf("%q %v", out, err)
	}
	var sp proto.MailSendParams
	srv.params(t, proto.MethodMailSend, &sp)
	if sp.WaitSecs != 60 {
		t.Fatalf("wait %d", sp.WaitSecs)
	}
	var ref proto.MailRef
	srv.params(t, proto.MethodMailGet, &ref)
	if !ref.Take || ref.ID != "m1" {
		t.Fatalf("get %+v", ref)
	}
	if !f.mail[0].ReplyTaken {
		t.Fatal("reply not taken")
	}
}

func TestMailWaitRunsOut(t *testing.T) {
	a4Env(t)
	mailTestPoll(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle((&fakeMail{}).handle)
	var err error
	start := time.Now()
	a4Capture(t, "", func() { err = runMail([]string{"send", "-wait", "200ms", "p2", "which?"}) })
	var over mailWaitOver
	if !errors.As(err, &over) || !strings.Contains(err.Error(), "no reply to m1 yet; it stays open") {
		t.Fatalf("%v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %s", took)
	}
	// wait on its own says the same.
	a4Capture(t, "", func() { err = runMail([]string{"wait", "-timeout", "50ms", "m1"}) })
	if !errors.As(err, &over) {
		t.Fatalf("wait: %v", err)
	}
	a4Capture(t, "", func() { err = runMail([]string{"wait", "m404"}) })
	var refused mailRefused
	if !errors.As(err, &refused) {
		t.Fatalf("wait for nothing: %v", err)
	}
}

// A message that can never be answered ends the wait at once.
func TestMailWaitEndsWhenUndeliverable(t *testing.T) {
	a4Env(t)
	mailTestPoll(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle((&fakeMail{end: proto.MailUndeliverable}).handle)
	var err error
	a4Capture(t, "", func() { err = runMail([]string{"send", "-wait", "1h", "p2", "which?"}) })
	var refused mailRefused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "m1 is undeliverable: pane p2 has ended") {
		t.Fatalf("%v", err)
	}
}

func TestMCPMailTools(t *testing.T) {
	a4Env(t)
	mailTestPoll(t)
	srv := startA4Server(t, config.SocketPath())
	f := &fakeMail{replyAfter: 2}
	srv.setHandle(f.handle)

	r := a4MCPOne(t, "mail_send", map[string]any{"to": "p2", "text": "which?", "wait_seconds": 30})
	if r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "the reply to m1: total, not amount") {
		t.Fatalf("mail_send: %+v", r)
	}
	var sp proto.MailSendParams
	srv.params(t, proto.MethodMailSend, &sp)
	if sp.WaitSecs != 30 {
		t.Fatalf("wait %d", sp.WaitSecs)
	}
	// A wait past the tool's bound is cut to it: a tool call cut off by
	// the agent would lose the reply.
	hour := 3600.0
	if d, err := mcpMailWaitFor(&hour, 0); err != nil || d != mcpMailWaitMax {
		t.Fatalf("bound: %s %v", d, err)
	}
	if r := a4MCPOne(t, "mail_send", map[string]any{"to": "p2", "text": "x", "wait_seconds": -1}); !r.Result.IsError {
		t.Fatal("negative wait taken")
	}
	if r := a4MCPOne(t, "mail_send", map[string]any{"to": "p2", "text": "no wait"}); r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "m2 held") {
		t.Fatalf("no wait: %+v", r)
	}
	if r := a4MCPOne(t, "mail_reply", map[string]any{"id": "m2", "text": "ok"}); r.Result.IsError {
		t.Fatalf("mail_reply: %+v", r)
	}
	r = a4MCPOne(t, "mail_inbox", nil)
	if r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "m1 from you to p2: replied") || !strings.Contains(r.Result.Content[0].Text, "reply from ui (claude, p2): total, not amount") {
		t.Fatalf("mail_inbox: %+v", r)
	}
	if r := a4MCPOne(t, "mail_send", map[string]any{"to": "p9", "text": "x"}); !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "may not send mail to p9") {
		t.Fatalf("refused: %+v", r)
	}

	// No reply in time is not an error: the reply comes later as mail.
	f.mu.Lock()
	f.replyAfter, f.takes = 0, 0
	f.mu.Unlock()
	r = a4MCPOne(t, "mail_wait", map[string]any{"id": "m2", "timeout_seconds": 0.05})
	if r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "the reply to m2: ok") {
		t.Fatalf("mail_wait on a replied message: %+v", r)
	}
	a4MCPOne(t, "mail_send", map[string]any{"to": "p2", "text": "third"})
	r = a4MCPOne(t, "mail_wait", map[string]any{"id": "m3", "timeout_seconds": 0.05})
	if r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "no reply to m3") || !strings.Contains(r.Result.Content[0].Text, "reach you as a message") {
		t.Fatalf("mail_wait running out: %+v", r)
	}
}

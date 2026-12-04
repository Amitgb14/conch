package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// The person, sending from outside any pane.
var person = &client{}

// mailAgent is an agent pane for mail tests: cat with echo off, so a line
// shows on screen only once it was submitted.
func mailAgent(t *testing.T, s *Server, id, work string) *entry {
	t.Helper()
	return agentPane(t, s, id, "claude", work, "stty -echo; exec cat")
}

// mailCapture is an agent pane that writes every byte it is given to a
// file, so a test can count the Enters.
func mailCapture(t *testing.T, s *Server, id, work string) (*entry, func() string) {
	t.Helper()
	got := filepath.Join(work, id+".typed")
	e := agentPane(t, s, id, "claude", work, "stty raw -echo; exec cat > "+got)
	return e, func() string {
		b, _ := os.ReadFile(got)
		return string(b)
	}
}

// startedFrom makes e a pane those panes started, so they may reach it.
func startedFrom(e *entry, by ...string) {
	e.mu.Lock()
	e.lineage = by
	e.mu.Unlock()
}

func mustSend(t *testing.T, s *Server, c *client, p proto.MailSendParams) proto.Mail {
	t.Helper()
	m, perr := s.mailSend(c, p)
	if perr != nil {
		t.Fatalf("send %+v: %v", p, perr)
	}
	return m
}

func mailState(t *testing.T, s *Server, id string) proto.Mail {
	t.Helper()
	m, perr := s.mail.get(id)
	if perr != nil {
		t.Fatal(perr)
	}
	return m
}

// The whole point: held while the agent works, typed in once when its
// turn ends, never again.
func TestMailHeldUntilTheTurnEnds(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	hook(s, e, "UserPromptSubmit")

	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "also check the docs"})
	if m.ID != "m1" || m.State != proto.MailHeld || m.FromLabel != "you" || m.Pane != "p1" {
		t.Fatalf("sent %+v", m)
	}
	s.deliverMail(time.Now())
	if got := mailState(t, s, "m1"); got.State != proto.MailHeld || got.Why != "claude is working" {
		t.Fatalf("while working: %+v", got)
	}
	if n := screenCount(e, "also check the docs"); n != 0 {
		t.Fatalf("typed into a working agent %d times", n)
	}

	hook(s, e, "Stop")
	s.deliverMail(time.Now())
	if got := mailState(t, s, "m1"); got.State != proto.MailDelivered || got.Delivered.IsZero() || got.Unconfirmed {
		t.Fatalf("after the turn: %+v", got)
	}
	a5WaitFor(t, "the message", func() bool { return screenCount(e, "also check the docs") == 1 }) // its last line
	if screenCount(e, "✉ m1 from you:") != 1 {
		t.Fatalf("header:\n%s", strings.Join(e.p.PlainLines(), "\n"))
	}
	// A person's message asks for no reply, so it says nothing of one.
	if screenCount(e, "conch mail reply") != 0 {
		t.Fatalf("reply line for the person's message")
	}

	hook(s, e, "UserPromptSubmit")
	hook(s, e, "Stop")
	s.deliverMail(time.Now())
	e.p.SendText("marker-line", false)
	e.p.SendKeys([]string{"enter"})
	a5WaitFor(t, "the marker", func() bool { return screenCount(e, "marker-line") == 1 })
	if n := screenCount(e, "also check the docs"); n != 1 {
		t.Fatalf("typed %d times", n)
	}
}

func TestMailNeverOverAQuestion(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	s.report(e, proto.AgentReportParams{ID: "p1", Agent: "claude", Event: "Notification",
		NotificationType: "permission_prompt", Message: "Claude needs your permission to use Bash"})
	mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "hello there"})
	s.deliverMail(time.Now())
	if got := mailState(t, s, "m1"); got.State != proto.MailHeld || got.Why != "claude is waiting on a question of its own" {
		t.Fatalf("blocked: %+v", got)
	}
	// Not even when the person asks for it now.
	if _, perr := s.mailDeliverNow(person, proto.MailRef{ID: "m1"}); perr == nil || !strings.Contains(perr.Message, "waiting on a question") {
		t.Fatalf("deliver now over a question: %v", perr)
	}
	e.p.SendText("marker-line", false)
	e.p.SendKeys([]string{"enter"})
	a5WaitFor(t, "the marker", func() bool { return screenCount(e, "marker-line") == 1 })
	if screenCount(e, "hello there") != 0 {
		t.Fatal("typed over a question")
	}
}

// Everything held for one agent goes in one prompt: one Enter.
func TestMailBatchesIntoOnePrompt(t *testing.T) {
	s, _, work := shareFixture(t)
	e, typed := mailCapture(t, s, "p1", work)
	hook(s, e, "UserPromptSubmit")
	mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "first"})
	mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "second"})
	mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "third\x1b[201~\rsneaky"})
	hook(s, e, "Stop")
	s.deliverMail(time.Now())
	a5WaitFor(t, "the Enter", func() bool { return strings.HasSuffix(typed(), "\r") })
	got := typed()
	if strings.Count(got, "\r") != 1 {
		t.Fatalf("%d Enters in %q", strings.Count(got, "\r"), got)
	}
	for _, want := range []string{"✉ m1 from you:\nfirst", "✉ m2 from you:\nsecond", "✉ m3 from you:\nthird\nsneaky"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Index(got, "first") > strings.Index(got, "second") {
		t.Fatalf("out of order: %q", got)
	}
	for _, id := range []string{"m1", "m2", "m3"} {
		if mailState(t, s, id).State != proto.MailDelivered {
			t.Fatalf("%s not delivered", id)
		}
	}
}

// A batch never grows past twice a message's limit; the rest waits.
func TestMailBatchSplitsWhenLarge(t *testing.T) {
	s, _, work := shareFixture(t)
	e, typed := mailCapture(t, s, "p1", work)
	hook(s, e, "UserPromptSubmit")
	big := strings.Repeat("x", 12<<10)
	for range 3 {
		mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: big})
	}
	hook(s, e, "Stop")
	s.deliverMail(time.Now())
	a5WaitFor(t, "the Enter", func() bool { return strings.HasSuffix(typed(), "\r") })
	if a, b, c := mailState(t, s, "m1").State, mailState(t, s, "m2").State, mailState(t, s, "m3").State; a != proto.MailDelivered || b != proto.MailDelivered || c != proto.MailHeld {
		t.Fatalf("states %s %s %s", a, b, c)
	}
}

func TestMailWaitsForThePersonToStopTyping(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	s.personTyped(e)
	mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "hi"})
	s.deliverMail(time.Now())
	if got := mailState(t, s, "m1"); got.State != proto.MailHeld || got.Why != "the person is typing there" {
		t.Fatalf("typing: %+v", got)
	}
	s.deliverMail(time.Now().Add(mailTypedQuiet + time.Second))
	if got := mailState(t, s, "m1"); got.State != proto.MailDelivered {
		t.Fatalf("after: %+v", got)
	}
}

func TestMailAddresses(t *testing.T) {
	s, _, work := shareFixture(t)
	a := mailAgent(t, s, "p1", work)
	b := mailAgent(t, s, "p2", work)
	c := mailAgent(t, s, "p3", work)
	agentPane(t, s, "p4", "", work, "stty -echo; exec cat") // a terminal
	s.rename(a, "api")
	s.rename(b, "ui")
	s.rename(c, "ui")

	if m := mustSend(t, s, person, proto.MailSendParams{To: "api", Text: "x"}); m.Pane != "p1" || m.PaneCreated.IsZero() {
		t.Fatalf("by name: %+v", m)
	}
	// A pane named by somebody is called that; one with only its program's
	// name is called by its agent and id.
	if got := s.mailLabel(a.info()); got != "api (claude, p1)" {
		t.Fatalf("label %q", got)
	}
	if got := s.mailLabel(mailAgent(t, s, "p5", work).info()); got != "p5 (claude)" {
		t.Fatalf("label %q", got)
	}
	if m := mustSend(t, s, person, proto.MailSendParams{To: "you", Text: "note to self"}); m.State != proto.MailDelivered || m.Pane != "" {
		t.Fatalf("to you: %+v", m)
	}
	for _, c := range []struct {
		from     *client
		to, text string
		want     string
	}{
		{person, "ui", "x", "2 panes are named \"ui\" (p2, p3)"},
		{person, "nobody", "x", "no running pane is named \"nobody\""},
		{person, "p404", "x", "p404"},
		{person, "p4", "x", "not running an agent"},
		{person, "", "x", "say who the message is for"},
		{person, "coordinator", "x", "only an agent in a run"},
		{person, "@api", "x", "only an agent in a run"},
		{&client{pane: "p1"}, "p1", "x", "that is p1 itself"},
		{&client{pane: "p1"}, "coordinator", "x", "p1 works in no run"},
		{person, "p1", "   ", "the message is empty"},
		{person, "p1", "\x1b[201~\x03", "the message is empty"},
		{person, "p1", strings.Repeat("y", proto.MailMaxText+1), "the most is 16 KB"},
	} {
		if _, perr := s.mailSend(c.from, proto.MailSendParams{To: c.to, Text: c.text}); perr == nil || !strings.Contains(perr.Message, c.want) {
			t.Errorf("to %q: %v, want %q", c.to, perr, c.want)
		}
	}
	if _, perr := s.mailSend(person, proto.MailSendParams{To: "p1", Text: "x", WaitSecs: -1}); perr == nil {
		t.Error("negative wait taken")
	}
	if _, perr := s.mailSend(person, proto.MailSendParams{To: "p1", Text: "x", WaitSecs: 25 * 3600}); perr == nil {
		t.Error("a wait past a day taken")
	}
	// Invalid UTF-8 is kept as the replacement character.
	if m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "a\xffb"}); m.Text != "a�b" {
		t.Errorf("text %q", m.Text)
	}
}

// An agent mails only what it could prompt.
func TestMailScope(t *testing.T) {
	s, _, work := shareFixture(t)
	mailAgent(t, s, "p1", work)
	b := mailAgent(t, s, "p2", work)
	if _, perr := s.mailSend(&client{pane: "p1"}, proto.MailSendParams{To: "p2", Text: "hi"}); perr == nil || perr.Code != proto.ErrOutOfScope {
		t.Fatalf("out of scope: %v", perr)
	}
	startedFrom(b, "p1")
	m := mustSend(t, s, &client{pane: "p1"}, proto.MailSendParams{To: "p2", Text: "hi"})
	if m.From != "p1" || !strings.Contains(m.FromLabel, "claude") || !strings.Contains(m.FromLabel, "p1") || m.FromCreated.IsZero() {
		t.Fatalf("from %+v", m)
	}
	// A list from an agent is its own mail.
	mustSend(t, s, person, proto.MailSendParams{To: "you", Text: "mine"})
	if l := s.mailList(&client{pane: "p2"}, proto.MailListParams{}); len(l.Mail) != 1 || l.Mail[0].ID != m.ID {
		t.Fatalf("p2's list %+v", l)
	}
	if l := s.mailList(person, proto.MailListParams{}); len(l.Mail) != 2 {
		t.Fatalf("the person's list %+v", l)
	}
	// Deliver now is the person's.
	if _, perr := s.mailDeliverNow(&client{pane: "p1"}, proto.MailRef{ID: m.ID}); perr == nil || perr.Code != proto.ErrOutOfScope {
		t.Fatalf("agent delivering now: %v", perr)
	}
}

func TestMailReplyCollectedByTheWaitingSender(t *testing.T) {
	s, _, work := shareFixture(t)
	a := mailAgent(t, s, "p1", work)
	b := mailAgent(t, s, "p2", work)
	mailAgent(t, s, "p3", work)
	startedFrom(b, "p1")
	hook(s, a, "UserPromptSubmit") // waiting inside a tool call: still working
	m := mustSend(t, s, &client{pane: "p1"}, proto.MailSendParams{To: "p2", Text: "which field?", WaitSecs: 600})
	s.deliverMail(time.Now())
	// The last line arrives last: wait for it, not the first.
	a5WaitFor(t, "delivered", func() bool { return screenCount(b, "Then carry on with what you were doing.") == 1 })
	if screenCount(b, "who is waiting for your reply") != 1 || screenCount(b, "conch mail reply m1") != 1 {
		t.Fatalf("p2's screen:\n%s", strings.Join(b.p.PlainLines(), "\n"))
	}

	if _, perr := s.mailReply(&client{pane: "p3"}, proto.MailReplyParams{ID: m.ID, Text: "total"}); perr == nil || perr.Code != proto.ErrOutOfScope {
		t.Fatalf("a stranger replied: %v", perr)
	}
	if _, perr := s.mailReply(&client{pane: "p2"}, proto.MailReplyParams{ID: m.ID, Text: " "}); perr == nil {
		t.Fatal("empty reply taken")
	}
	r, perr := s.mailReply(&client{pane: "p2"}, proto.MailReplyParams{ID: m.ID, Text: "total"})
	if perr != nil || r.State != proto.MailReplied || len(r.Replies) != 1 || r.Replies[0].From != "p2" {
		t.Fatalf("reply %+v %v", r, perr)
	}
	// Somebody else reading it takes nothing.
	if g, _ := s.mailGet(&client{pane: "p3"}, proto.MailRef{ID: m.ID, Take: true}); g.ReplyTaken {
		t.Fatal("taken by a stranger")
	}
	if g, perr := s.mailGet(&client{pane: "p1"}, proto.MailRef{ID: m.ID, Take: true}); perr != nil || !g.ReplyTaken {
		t.Fatalf("take: %+v %v", g, perr)
	}
	hook(s, a, "Stop")
	s.deliverMail(time.Now().Add(time.Minute))
	a.p.SendText("marker-line", false)
	a.p.SendKeys([]string{"enter"})
	a5WaitFor(t, "the marker", func() bool { return screenCount(a, "marker-line") == 1 })
	if screenCount(a, "Reply to your m1") != 0 {
		t.Fatal("a collected reply typed in as well")
	}
}

// A sender that stopped waiting gets the reply as mail at its turn end.
func TestMailReplyTypedIntoASenderNoLongerWaiting(t *testing.T) {
	s, _, work := shareFixture(t)
	a := mailAgent(t, s, "p1", work)
	b := mailAgent(t, s, "p2", work)
	startedFrom(b, "p1")
	m := mustSend(t, s, &client{pane: "p1"}, proto.MailSendParams{To: "p2", Text: "which field?"})
	s.deliverMail(time.Now())
	if _, perr := s.mailReply(&client{pane: "p2"}, proto.MailReplyParams{ID: m.ID, Text: "total, not amount"}); perr != nil {
		t.Fatal(perr)
	}
	s.deliverMail(time.Now()) // within the grace: the sender may collect it itself
	if mailState(t, s, m.ID).ReplyDelivered {
		t.Fatal("typed in before the grace")
	}
	s.deliverMail(time.Now().Add(mailReplyGrace + time.Second))
	a5WaitFor(t, "the reply", func() bool { return screenCount(a, "(You asked: which field?)") == 1 })
	if screenCount(a, "✉ Reply to your m1 (to p2): from p2 (claude):") != 1 || screenCount(a, "(You asked: which field?)") != 1 {
		t.Fatalf("p1's screen:\n%s", strings.Join(a.p.PlainLines(), "\n"))
	}
	if !mailState(t, s, m.ID).ReplyDelivered {
		t.Fatal("not marked")
	}
	s.deliverMail(time.Now().Add(time.Minute))
	if n := screenCount(a, "total, not amount"); n != 1 {
		t.Fatalf("reply typed %d times", n)
	}
}

// A reply from the pane that took a recipient's id after a restart is not
// the recipient's.
func TestMailReplyFromANewPaneWithTheOldID(t *testing.T) {
	s, _, work := shareFixture(t)
	mailAgent(t, s, "p1", work)
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "q"})
	s.mail.mu.Lock()
	s.mail.mail[0].PaneCreated = m.PaneCreated.Add(-time.Hour)
	s.mail.mu.Unlock()
	if _, perr := s.mailReply(&client{pane: "p1"}, proto.MailReplyParams{ID: m.ID, Text: "a"}); perr == nil || !strings.Contains(perr.Message, "this one is new") {
		t.Fatalf("stale reply: %v", perr)
	}
	// And it is not delivered there either.
	s.deliverMail(time.Now())
	if got := mailState(t, s, m.ID); got.State != proto.MailUndeliverable || !strings.Contains(got.Why, "a new pane has its id") {
		t.Fatalf("%+v", got)
	}
}

func TestMailRefusesALoopOfWaits(t *testing.T) {
	s, _, work := shareFixture(t)
	a := mailAgent(t, s, "p1", work)
	b := mailAgent(t, s, "p2", work)
	c := mailAgent(t, s, "p3", work)
	startedFrom(a, "p2", "p3")
	startedFrom(b, "p1", "p3")
	startedFrom(c, "p1", "p2")
	wait := func(from, to string) *proto.Error {
		_, perr := s.mailSend(&client{pane: from}, proto.MailSendParams{To: to, Text: "?", WaitSecs: 60})
		return perr
	}
	if perr := wait("p1", "p2"); perr != nil {
		t.Fatal(perr)
	}
	if perr := wait("p2", "p1"); perr == nil || !strings.Contains(perr.Message, "waiting on a reply to m1") {
		t.Fatalf("two-way: %v", perr)
	}
	// Without waiting it is only a message.
	if _, perr := s.mailSend(&client{pane: "p2"}, proto.MailSendParams{To: "p1", Text: "fyi"}); perr != nil {
		t.Fatal(perr)
	}
	if perr := wait("p2", "p3"); perr != nil {
		t.Fatal(perr)
	}
	if perr := wait("p3", "p1"); perr == nil || !strings.Contains(perr.Message, "leads back to you") {
		t.Fatalf("three-way: %v", perr)
	}
	// Once answered, the wait is over and the loop with it.
	s.mailReply(&client{pane: "p2"}, proto.MailReplyParams{ID: "m1", Text: "done"})
	if perr := wait("p2", "p1"); perr != nil {
		t.Fatalf("after the reply: %v", perr)
	}
}

func TestMailLimits(t *testing.T) {
	s, _, work := shareFixture(t)
	a := mailAgent(t, s, "p1", work)
	hook(s, a, "UserPromptSubmit")
	for i := range mailHeldMax {
		if _, perr := s.mailSend(person, proto.MailSendParams{To: "p1", Text: "n"}); perr != nil {
			t.Fatalf("%d: %v", i, perr)
		}
	}
	if _, perr := s.mailSend(person, proto.MailSendParams{To: "p1", Text: "one more"}); perr == nil || !strings.Contains(perr.Message, "20 messages waiting") {
		t.Fatalf("held cap: %v", perr)
	}

	mailAgent(t, s, "p2", work)
	s.mail.mu.Lock()
	s.mail.sent["p2"] = []time.Time{time.Now().Add(-2 * time.Hour)} // forgotten after an hour
	for range mailHourMax - 1 {
		s.mail.sent["p2"] = append(s.mail.sent["p2"], time.Now().Add(-time.Minute))
	}
	s.mail.mu.Unlock()
	mustSend(t, s, &client{pane: "p2"}, proto.MailSendParams{To: "you", Text: "the 60th"})
	if _, perr := s.mailSend(&client{pane: "p2"}, proto.MailSendParams{To: "you", Text: "hi"}); perr == nil || !strings.Contains(perr.Message, "in the last hour") {
		t.Fatalf("hourly: %v", perr)
	}
}

func TestMailUndeliverableWhenThePaneEnds(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	hook(s, e, "UserPromptSubmit")
	mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "q"})
	e.p.Close()
	a5WaitFor(t, "p1 exits", func() bool { return e.info().State == proto.PaneExited })
	s.deliverMail(time.Now())
	if got := mailState(t, s, "m1"); got.State != proto.MailUndeliverable || got.Why != "pane p1 has ended" {
		t.Fatalf("%+v", got)
	}
	if _, perr := s.mailReply(person, proto.MailReplyParams{ID: "m1", Text: "late"}); perr == nil {
		t.Fatal("replied to an undeliverable message")
	}
}

func TestMailCancel(t *testing.T) {
	s, _, work := shareFixture(t)
	a := mailAgent(t, s, "p1", work)
	b := mailAgent(t, s, "p2", work)
	startedFrom(b, "p1")
	startedFrom(a, "p2")
	hook(s, b, "UserPromptSubmit")
	m := mustSend(t, s, &client{pane: "p1"}, proto.MailSendParams{To: "p2", Text: "q"})
	if _, perr := s.mailCancel(&client{pane: "p2"}, proto.MailRef{ID: m.ID}); perr == nil || perr.Code != proto.ErrOutOfScope {
		t.Fatalf("the recipient cancelled: %v", perr)
	}
	got, perr := s.mailCancel(&client{pane: "p1"}, proto.MailRef{ID: m.ID})
	if perr != nil || got.State != proto.MailCancelled || got.Why != "cancelled by its sender" {
		t.Fatalf("%+v %v", got, perr)
	}
	if _, perr := s.mailCancel(person, proto.MailRef{ID: m.ID}); perr == nil {
		t.Fatal("cancelled twice")
	}
	hook(s, b, "Stop")
	s.deliverMail(time.Now())
	if got := mailState(t, s, m.ID); got.State != proto.MailCancelled || !got.Delivered.IsZero() {
		t.Fatalf("a cancelled message was delivered: %+v", got)
	}
	m2 := mustSend(t, s, person, proto.MailSendParams{To: "p2", Text: "second"})
	s.deliverMail(time.Now())
	if _, perr := s.mailCancel(person, proto.MailRef{ID: m2.ID}); perr == nil || !strings.Contains(perr.Message, "delivered") {
		t.Fatalf("cancelled a delivered message: %v", perr)
	}
	if _, perr := s.mailCancel(person, proto.MailRef{ID: "m99"}); perr == nil || perr.Code != proto.ErrNotFound {
		t.Fatalf("unknown: %v", perr)
	}
}

func TestMailDeliverNowWhileWorking(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	hook(s, e, "UserPromptSubmit")
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "stop and use pricing.ts"})
	got, perr := s.mailDeliverNow(person, proto.MailRef{ID: m.ID})
	if perr != nil || got.State != proto.MailDelivered {
		t.Fatalf("%+v %v", got, perr)
	}
	a5WaitFor(t, "typed", func() bool { return screenCount(e, "stop and use pricing.ts") == 1 })
	if _, perr := s.mailDeliverNow(person, proto.MailRef{ID: m.ID}); perr == nil {
		t.Fatal("delivered twice")
	}
}

// A message to a run's task waits for the task's worker, follows it, and
// gives up when the task ends without one.
func TestMailToARunsTask(t *testing.T) {
	s, _, work := shareFixture(t)
	coord := mailAgent(t, s, "p1", work)
	worker := mailAgent(t, s, "p2", work)
	startedFrom(worker, "p1")
	start := time.Now().Add(-time.Minute)
	s.graph.mu.Lock()
	s.graph.runs = append(s.graph.runs, proto.Run{ID: "r1", Name: "checkout", Coordinator: "p1", Tasks: []proto.RunTask{
		{RunTaskSpec: proto.RunTaskSpec{ID: "api"}, Status: proto.RunRunning, Pane: "p2", Started: worker.info().Created.Add(time.Second)},
		{RunTaskSpec: proto.RunTaskSpec{ID: "tests"}, Status: proto.RunPending},
		{RunTaskSpec: proto.RunTaskSpec{ID: "spec"}, Status: proto.RunDone, Ended: start},
	}})
	s.graph.mu.Unlock()
	_ = coord // the run's coordinator, by its pane in the run

	m := mustSend(t, s, &client{pane: "p1"}, proto.MailSendParams{To: "@tests", Text: "start from api's branch"})
	if m.Pane != "" || m.Run != "r1" || m.Task != "tests" || m.Why != "task tests has no worker yet" {
		t.Fatalf("pending task: %+v", m)
	}
	if _, perr := s.mailSend(&client{pane: "p1"}, proto.MailSendParams{To: "@spec", Text: "x"}); perr == nil || !strings.Contains(perr.Message, "has done") {
		t.Fatalf("done task: %v", perr)
	}
	if _, perr := s.mailSend(&client{pane: "p1"}, proto.MailSendParams{To: "@nope", Text: "x"}); perr == nil || perr.Code != proto.ErrNotFound {
		t.Fatalf("no task: %v", perr)
	}
	// The worker writes to its coordinator by role, though it did not
	// start it and they share no project: they share a run.
	up := mustSend(t, s, &client{pane: "p2"}, proto.MailSendParams{To: "coordinator", Text: "api is done"})
	if up.Pane != "p1" || !strings.Contains(up.FromLabel, "task api") {
		t.Fatalf("to coordinator: %+v", up)
	}
	// Outside the run, the usual scope holds.
	mailAgent(t, s, "p9", work)
	if _, perr := s.mailSend(&client{pane: "p2"}, proto.MailSendParams{To: "p9", Text: "x"}); perr == nil || perr.Code != proto.ErrOutOfScope {
		t.Fatalf("outside the run: %v", perr)
	}

	// The task gets a worker: the message goes to it.
	tester := mailAgent(t, s, "p3", work)
	s.graph.mu.Lock()
	s.graph.runs[0].Tasks[1].Status, s.graph.runs[0].Tasks[1].Pane, s.graph.runs[0].Tasks[1].Started = proto.RunRunning, "p3", tester.info().Created.Add(time.Second)
	s.graph.mu.Unlock()
	s.deliverMail(time.Now())
	if got := mailState(t, s, m.ID); got.Pane != "p3" || got.State != proto.MailDelivered {
		t.Fatalf("bound: %+v", got)
	}
	a5WaitFor(t, "typed", func() bool { return screenCount(tester, "start from api's branch") == 1 })

	// A held message for a task that fails with no worker is undeliverable.
	s.graph.mu.Lock()
	s.graph.runs[0].Tasks = append(s.graph.runs[0].Tasks, proto.RunTask{RunTaskSpec: proto.RunTaskSpec{ID: "docs"}, Status: proto.RunPending})
	s.graph.mu.Unlock()
	d := mustSend(t, s, &client{pane: "p1"}, proto.MailSendParams{To: "@docs", Text: "x"})
	s.graph.mu.Lock()
	s.graph.runs[0].Tasks[3].Status = proto.RunFailed
	s.graph.mu.Unlock()
	s.deliverMail(time.Now())
	if got := mailState(t, s, d.ID); got.State != proto.MailUndeliverable || !strings.Contains(got.Why, "has failed") {
		t.Fatalf("failed task: %+v", got)
	}
}

func TestMailSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	b := loadMail(dir)
	b.mu.Lock()
	now := time.Now()
	b.mail = []proto.Mail{
		{ID: "m1", State: proto.MailHeld, Pane: "p1", Text: "held", Sent: now},
		{ID: "m2", State: proto.MailHeld, Pane: "p1", Text: "typing", Sent: now, Unconfirmed: true},
		{ID: "m7", State: proto.MailReplied, Text: "old", Sent: now.Add(-30 * 24 * time.Hour)},
		{ID: "m8", State: proto.MailCancelled, Text: "recent", Sent: now.Add(-time.Hour)},
		{ID: "", State: proto.MailHeld, Text: "no id"},
	}
	b.next = 9
	b.saveLocked()
	b.mu.Unlock()

	again := loadMail(dir)
	ids := []string{}
	for _, m := range again.mail {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "m1,m2,m8" {
		t.Fatalf("kept %v", ids)
	}
	if again.next != 9 {
		t.Fatalf("next %d", again.next)
	}
	if m := again.mail[1]; m.State != proto.MailDelivered || !strings.Contains(m.Why, "may not have arrived") {
		t.Fatalf("half-typed %+v", m)
	}
	if m := again.mail[0]; m.State != proto.MailHeld {
		t.Fatalf("held %+v", m)
	}
}

func TestMailUnreadableFileIsMovedAside(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mail.json"), []byte(`{"next": 3, "mail": [{"id": "m1",`), 0o600)
	b := loadMail(dir)
	if len(b.mail) != 0 || b.next != 1 {
		t.Fatalf("%+v", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "mail.json.bad")); err != nil {
		t.Fatal("not moved aside")
	}
	if _, err := os.Stat(filepath.Join(dir, "mail.json")); !os.IsNotExist(err) {
		t.Fatal("left in place")
	}
	// No file at all is an empty book.
	if b := loadMail(t.TempDir()); len(b.mail) != 0 || b.next != 1 {
		t.Fatalf("%+v", b)
	}
}

// Fields a newer conch writes are not something this one can keep, but
// they must not stop it loading what it can read.
func TestMailLoadsAFileFromANewerConch(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mail.json"), []byte(`{"next": 5, "future": true, "mail": [{"id": "m4", "state": "held", "pane": "p2", "text": "hi", "sent": "2026-11-30T10:00:00Z", "priority": 3}]}`), 0o600)
	b := loadMail(dir)
	if len(b.mail) != 1 || b.mail[0].ID != "m4" || b.next != 5 {
		t.Fatalf("%+v", b)
	}
}

func TestMailWaitingAgentIsNotFree(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	created := e.info().Created
	for _, c := range []struct {
		setup func()
		want  string
		gone  bool
	}{
		{func() { hook(s, e, "UserPromptSubmit") }, "claude is working", false},
		{func() { hook(s, e, "Stop") }, "", false},
	} {
		c.setup()
		if why, gone := s.mailFree("p1", created, false, time.Now()); why != c.want || gone != c.gone {
			t.Errorf("%q %v, want %q %v", why, gone, c.want, c.gone)
		}
	}
	if why, gone := s.mailFree("p404", time.Time{}, false, time.Now()); !gone || why != "pane p404 has closed" {
		t.Errorf("closed: %q %v", why, gone)
	}
	s.switcher.set(proto.AgentSwitchParams{ID: "p1"}, "claude")
	if why, _ := s.mailFree("p1", created, true, time.Now()); why != "it is being switched to another agent" {
		t.Errorf("switching: %q", why)
	}
}

func TestMailPrompt(t *testing.T) {
	now := time.Now()
	m := proto.Mail{ID: "m4", From: "p7", FromLabel: "api (codex · task api, p7)", Text: "which field?", WaitUntil: now.Add(9*time.Minute + 50*time.Second)}
	want := "✉ m4 from api (codex · task api, p7), who is waiting for your reply (10m0s left):\nwhich field?\n(Your answer goes back to api when this turn ends; to reply sooner: conch mail reply m4 \"…\", or the mail_reply tool. Then carry on with what you were doing.)"
	if got := mailPrompt(m, now); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// It starts with ✉ whatever the text: never a slash command.
	if got := mailPrompt(proto.Mail{ID: "m1", FromLabel: "you", Text: "/clear"}, now); got != "✉ m1 from you:\n/clear\n(Your answer goes back to the person, in conch's Mail.)" {
		t.Fatalf("%q", got)
	}
	r := mailReplyPrompt(proto.Mail{ID: "m4", To: "ui", Text: strings.Repeat("é", 250), Replies: []proto.MailReply{{FromLabel: "ui", Text: "a"}, {FromLabel: "you", Text: "b"}}})
	if !strings.Contains(r, "from ui: a") || !strings.Contains(r, "from you: b") || !strings.Contains(r, "…)") {
		t.Fatalf("%q", r)
	}
	if !strings.HasSuffix(r, "…)") || strings.ContainsRune(r, '�') {
		t.Fatalf("cut inside a character: %q", r)
	}
}

// claudeSays appends an answer to the fixture's Claude conversation c1,
// as Claude writes one when it finishes a turn.
func claudeSays(t *testing.T, home, work, text string) {
	t.Helper()
	path := filepath.Join(home, ".claude", "projects", claudeProjectName(work), "c1.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// The message it was given, then its answer: the turn as Claude saves it.
	line := `{"type":"user","cwd":"` + work + `","message":{"role":"user","content":"✉ a message"}}` + "\n" +
		`{"type":"assistant","cwd":"` + work + `","message":{"content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

// The person's question gets its answer back without the agent knowing
// about mail: what it said in the turn the message went in for, read from
// its saved conversation when that turn ends.
func TestMailAnswerComesBackFromTheConversation(t *testing.T) {
	s, home, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	s.report(e, proto.AgentReportParams{ID: "p1", Agent: "claude", Event: "SessionStart", SessionID: "c1"})
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "what is status?"})
	s.deliverMail(time.Now())
	got := mailState(t, s, m.ID)
	if got.State != proto.MailDelivered || got.Turn != 1 || got.AnswerBefore == "" {
		t.Fatalf("delivered %+v", got)
	}
	a5WaitFor(t, "the message's last line", func() bool { return screenCount(e, "goes back to the person") == 1 })

	// Taken up, and still working: nothing yet.
	hook(s, e, "UserPromptSubmit")
	s.deliverMail(time.Now())
	if got := mailState(t, s, m.ID); got.State != proto.MailDelivered || len(got.Replies) != 0 {
		t.Fatalf("while working %+v", got)
	}
	// Its answer saved, and its turn over: that is the reply.
	claudeSays(t, home, work, "All green: 3 PRs merged.")
	hook(s, e, "Stop")
	s.deliverMail(time.Now())
	got = mailState(t, s, m.ID)
	if got.State != proto.MailReplied || len(got.Replies) != 1 || got.Turn != 0 {
		t.Fatalf("answered %+v", got)
	}
	r := got.Replies[0]
	if r.Text != "All green: 3 PRs merged." || !r.Answer || r.Screen || r.From != "p1" || !strings.Contains(r.FromLabel, "claude") {
		t.Fatalf("reply %+v", r)
	}
	// Once only.
	s.deliverMail(time.Now().Add(time.Minute))
	if n := len(mailState(t, s, m.ID).Replies); n != 1 {
		t.Fatalf("%d replies", n)
	}
}

// An answer it gave before the message went in is never sent back as the
// answer to it: with nothing new saved, the end of its screen is.
func TestMailOldAnswerIsNotTheAnswer(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	s.report(e, proto.AgentReportParams{ID: "p1", Agent: "claude", Event: "SessionStart", SessionID: "c1"})
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "what is status?"})
	s.deliverMail(time.Now())
	a5WaitFor(t, "the message's last line", func() bool { return screenCount(e, "goes back to the person") == 1 })
	hook(s, e, "UserPromptSubmit")
	hook(s, e, "Stop")
	at := time.Now()
	s.deliverMail(at) // the turn just ended: a moment for the conversation to be written
	if got := mailState(t, s, m.ID); got.State != proto.MailDelivered {
		t.Fatalf("too soon %+v", got)
	}
	s.deliverMail(at.Add(mailAnswerWait + time.Second))
	got := mailState(t, s, m.ID)
	if got.State != proto.MailReplied || len(got.Replies) != 1 {
		t.Fatalf("%+v", got)
	}
	r := got.Replies[0]
	if !r.Screen || strings.Contains(r.Text, "cross compiler") || !strings.Contains(r.Text, "what is status?") {
		t.Fatalf("reply %+v", r)
	}
}

// An agent whose conversation conch cannot read answers from its screen.
func TestMailAnswerFromTheScreen(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "what is status?"})
	s.deliverMail(time.Now())
	if got := mailState(t, s, m.ID); got.AnswerBefore != "" || got.Turn != 1 {
		t.Fatalf("delivered %+v", got)
	}
	a5WaitFor(t, "the message's last line", func() bool { return screenCount(e, "goes back to the person") == 1 })
	e.p.SendText("status: all green", false)
	e.p.SendKeys([]string{"enter"})
	a5WaitFor(t, "the answer", func() bool { return screenCount(e, "status: all green") == 1 })
	hook(s, e, "UserPromptSubmit")
	hook(s, e, "Stop")
	at := time.Now()
	s.deliverMail(at)
	s.deliverMail(at.Add(mailAnswerWait + time.Second))
	got := mailState(t, s, m.ID)
	if got.State != proto.MailReplied || !got.Replies[0].Screen || !strings.HasSuffix(got.Replies[0].Text, "status: all green") {
		t.Fatalf("%+v", got)
	}
}

// A reply sent with mail.reply is the reply; its answer is not added too.
func TestMailExplicitReplyWins(t *testing.T) {
	s, home, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	s.report(e, proto.AgentReportParams{ID: "p1", Agent: "claude", Event: "SessionStart", SessionID: "c1"})
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "what is status?"})
	s.deliverMail(time.Now())
	hook(s, e, "UserPromptSubmit")
	if _, perr := s.mailReply(&client{pane: "p1"}, proto.MailReplyParams{ID: m.ID, Text: "green"}); perr != nil {
		t.Fatal(perr)
	}
	claudeSays(t, home, work, "I replied with conch mail.")
	hook(s, e, "Stop")
	s.deliverMail(time.Now().Add(time.Minute))
	got := mailState(t, s, m.ID)
	if len(got.Replies) != 1 || got.Replies[0].Text != "green" || got.Replies[0].Answer {
		t.Fatalf("%+v", got.Replies)
	}
}

// An agent that went on to another turn before its answer was read, or
// whose pane closed, says so instead of answering with the wrong thing.
func TestMailAnswerMissed(t *testing.T) {
	s, _, work := shareFixture(t)
	e := mailAgent(t, s, "p1", work)
	m := mustSend(t, s, person, proto.MailSendParams{To: "p1", Text: "q"})
	s.deliverMail(time.Now())
	for range 2 { // its turn, and another after it
		hook(s, e, "UserPromptSubmit")
		hook(s, e, "Stop")
	}
	s.deliverMail(time.Now())
	if got := mailState(t, s, m.ID); got.State != proto.MailDelivered || got.Turn != 0 || !strings.Contains(got.Why, "went on to other work") {
		t.Fatalf("moved on %+v", got)
	}

	b := mailAgent(t, s, "p2", work)
	m2 := mustSend(t, s, person, proto.MailSendParams{To: "p2", Text: "q"})
	s.deliverMail(time.Now())
	b.p.Close()
	a5WaitFor(t, "p2 exits", func() bool { return b.info().State == proto.PaneExited })
	s.deliverMail(time.Now())
	if got := mailState(t, s, m2.ID); got.Turn != 0 || got.Why != "its pane ended before it answered" {
		t.Fatalf("ended %+v", got)
	}
}

func TestScreenTail(t *testing.T) {
	lines := []string{"one  ", "", "two", "   ", "three", ""}
	if got := screenTail(lines, 2); got != "two\nthree" {
		t.Fatalf("%q", got)
	}
	if got := screenTail(lines, 10); got != "one\ntwo\nthree" {
		t.Fatalf("%q", got)
	}
	if screenTail(nil, 5) != "" || screenTail([]string{" ", ""}, 5) != "" {
		t.Fatal("blank screen")
	}
	long := []string{strings.Repeat("é", proto.MailMaxText)}
	if got := screenTail(long, 1); len(got) > proto.MailMaxText || strings.ContainsRune(got, '�') {
		t.Fatalf("%d bytes", len(got))
	}
}

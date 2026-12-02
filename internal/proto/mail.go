package proto

import "time"

// Mail between agents (mail.v1): a message the server keeps for an agent
// and types in only when its turn has ended and it is not asking the person
// anything, so a worker can ask a teammate rather than guess, and the
// person can say something to an agent without typing over its work. A
// sender may wait for the reply. docs/plans/agent-mailbox.md has the
// design and the corner cases.

// CapMail is the mail.* methods, the mail.changed event and `conch mail`.
const CapMail = "mail.v1"

const (
	MethodMailSend    = "mail.send"
	MethodMailReply   = "mail.reply"
	MethodMailList    = "mail.list"
	MethodMailGet     = "mail.get"
	MethodMailCancel  = "mail.cancel"
	MethodMailDeliver = "mail.deliver"

	// EventMailChanged carries a Mail each time it changes.
	EventMailChanged = "mail.changed"
)

// The states a message is in.
const (
	// MailHeld: kept until its recipient can take it. Why says what it
	// waits for.
	MailHeld = "held"
	// MailDelivered: typed into the recipient as a prompt, or, for the
	// person, shown.
	MailDelivered = "delivered"
	// MailReplied: answered at least once.
	MailReplied = "replied"
	// MailCancelled: called off before it was delivered.
	MailCancelled = "cancelled"
	// MailUndeliverable: its recipient ended, or the task it was for
	// will never have a worker. Why says which.
	MailUndeliverable = "undeliverable"
)

// MailYou is the address of the person.
const MailYou = "you"

// MailMaxText is the most a message or a reply may hold; more is a file
// to point at, not a message.
const MailMaxText = 16 << 10

// Mail is one message.
type Mail struct {
	ID string `json:"id"`
	// From is the sending pane, empty for the person. FromLabel names it
	// for a reader: "api (codex · task api, p7)".
	From        string    `json:"from,omitempty"`
	FromLabel   string    `json:"from_label"`
	FromCreated time.Time `json:"from_created,omitzero"`
	// To is the address as the sender wrote it.
	To string `json:"to"`
	// Pane is the recipient, once known, and PaneCreated when it started:
	// pane ids start again after a restart, so the id alone could be
	// somebody else by the time the message goes. Empty for the person,
	// and for a task with no worker yet.
	Pane        string    `json:"pane,omitempty"`
	PaneCreated time.Time `json:"pane_created,omitzero"`
	// Run and Task are set for a message to a run's task (@task): its
	// worker is looked up again until it is delivered.
	Run  string    `json:"run,omitempty"`
	Task string    `json:"task,omitempty"`
	Text string    `json:"text"`
	Sent time.Time `json:"sent"`
	// WaitUntil is when the sender stops waiting for a reply; zero when it
	// does not wait.
	WaitUntil time.Time `json:"wait_until,omitzero"`
	State     string    `json:"state"`
	Why       string    `json:"why,omitempty"`
	Delivered time.Time `json:"delivered,omitzero"`
	// Unconfirmed: the server stopped between typing it and recording
	// that it had, so it may not have arrived. It is not typed again.
	Unconfirmed bool        `json:"unconfirmed,omitempty"`
	Replies     []MailReply `json:"replies,omitempty"`
	// ReplyTaken: the sender has the reply already (its wait returned
	// it), so the reply is not also typed into it.
	ReplyTaken bool `json:"reply_taken,omitempty"`
	// ReplyDelivered: the reply was typed into the sender, who had
	// stopped waiting for it.
	ReplyDelivered bool `json:"reply_delivered,omitempty"`
	// Turn is the recipient's turn that answers it, once delivered; when
	// that turn ends with no reply sent, the agent's answer is taken as
	// the reply. Zero once that has been settled. AnswerBefore is a hash
	// of the agent's last answer before the message went in, so an older
	// answer is never sent back as this one's.
	Turn         int    `json:"turn,omitempty"`
	AnswerBefore string `json:"answer_before,omitempty"`
}

// Open says the message may still be delivered or answered.
func (m Mail) Open() bool {
	return m.State == MailHeld || m.State == MailDelivered
}

// MailReply is one answer to a message.
type MailReply struct {
	From      string    `json:"from,omitempty"`
	FromLabel string    `json:"from_label"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
	// Answer: not sent with mail.reply but taken from the recipient's
	// answer when its turn ended — from its saved conversation, or, where
	// conch cannot read that, the end of its screen (Screen).
	Answer bool `json:"answer,omitempty"`
	Screen bool `json:"screen,omitempty"`
}

// MailSendParams sends a message. To is a pane id, a pane's name, @TASK
// for a task of the sender's run, "coordinator" for its run's coordinator,
// or "you". WaitSecs, when set, records that the sender waits that long
// for a reply, which is what a loop of waits is checked against; the wait
// itself is the client's (mail.get).
type MailSendParams struct {
	To       string `json:"to"`
	Text     string `json:"text"`
	WaitSecs int    `json:"wait_secs,omitempty"`
}

// MailReplyParams answers a message.
type MailReplyParams struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// MailRef names one message. Take, on mail.get, says the sender now has
// the reply it returns, so it is not typed in as well.
type MailRef struct {
	ID   string `json:"id"`
	Take bool   `json:"take,omitempty"`
}

// MailListParams narrows mail.list. Pane lists what that pane sent or was
// sent; All includes messages long finished.
type MailListParams struct {
	Pane string `json:"pane,omitempty"`
	All  bool   `json:"all,omitempty"`
}

// MailList is mail.list's answer, oldest first.
type MailList struct {
	Mail []Mail `json:"mail"`
}

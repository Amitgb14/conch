package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// conch mail: messages between agents, kept by the server and typed into
// the recipient only when its turn has ended (internal/server/mail.go).
// A sender may wait for the reply. Exit 3 is a message refused, 4 a wait
// that ran out, so an agent can tell them from a failure.

const mailUsage = `usage: conch mail send [-wait D] TO TEXT... | reply ID TEXT... | ls [-json] [-all] [-pane P] | show [-json] ID | wait [-timeout D] ID | cancel ID | deliver ID
  TO is a pane (p8), its name, @TASK or coordinator within a run, or you; TEXT - reads stdin`

// mailRefused is a message the server would not take or move; main exits
// 3 for it, as for an agent waiting on a question.
type mailRefused struct{ err error }

func (e mailRefused) Error() string { return e.err.Error() }

// mailWaitOver is a wait that ran out; main exits 4.
type mailWaitOver struct{ id string }

func (e mailWaitOver) Error() string {
	return fmt.Sprintf("no reply to %s yet; it stays open, and a reply comes to you as a message (or `conch mail wait %s`)", e.id, e.id)
}

func runMail(args []string) error {
	if len(args) == 0 {
		args = []string{"ls"}
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "send", "reply", "ls", "list", "show", "wait", "cancel", "deliver":
	default:
		return errors.New(mailUsage)
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := needMail(c); err != nil {
		return err
	}
	switch sub {
	case "send":
		return mailSendCmd(c, rest, os.Stdin, os.Stdout)
	case "reply":
		if len(rest) < 2 {
			return errors.New("usage: conch mail reply ID TEXT...")
		}
		text, err := mailArgText(rest[1:], os.Stdin)
		if err != nil {
			return err
		}
		var m proto.Mail
		if err := mailCall(c, proto.MethodMailReply, proto.MailReplyParams{ID: rest[0], Text: text}, &m); err != nil {
			return err
		}
		fmt.Printf("replied to %s (from %s)\n", m.ID, m.FromLabel)
		return nil
	case "ls", "list":
		return mailListCmd(c, rest, os.Stdout)
	case "show":
		fs := flag.NewFlagSet("mail show", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "print it as JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: conch mail show [-json] ID")
		}
		var m proto.Mail
		if err := mailCall(c, proto.MethodMailGet, proto.MailRef{ID: fs.Arg(0)}, &m); err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(os.Stdout, m)
		}
		printMail(os.Stdout, m)
		return nil
	case "wait":
		fs := flag.NewFlagSet("mail wait", flag.ContinueOnError)
		timeout := fs.Duration("timeout", 10*time.Minute, "how long to wait for the reply")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: conch mail wait [-timeout D] ID")
		}
		return mailAwait(c, fs.Arg(0), time.Now().Add(*timeout), os.Stdout)
	case "cancel", "deliver":
		if len(rest) != 1 {
			return fmt.Errorf("usage: conch mail %s ID", sub)
		}
		method := proto.MethodMailCancel
		if sub == "deliver" {
			method = proto.MethodMailDeliver
		}
		var m proto.Mail
		if err := mailCallFor(c, method, proto.MailRef{ID: rest[0]}, &m, harvestWait); err != nil {
			return err
		}
		fmt.Printf("%s %s\n", m.ID, m.State)
		return nil
	}
	return errors.New(mailUsage)
}

func needMail(c *client.Client) error {
	if len(c.MissingCapabilities([]string{proto.CapMail})) > 0 {
		if machineFlag != "" && machineFlag != "local" {
			return fmt.Errorf("the conch server on %s predates mail; update it with `conch machine upgrade %s`", machineFlag, machineFlag)
		}
		return errors.New("the conch server predates mail; reload it with `conch server reload`")
	}
	return nil
}

// mailArgText is a command's text: its words, or stdin for "-".
func mailArgText(words []string, stdin io.Reader) (string, error) {
	if len(words) == 1 && words[0] == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, proto.MailMaxText+1))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return strings.Join(words, " "), nil
}

// mailCall is call, with the server's refusals turned into mailRefused.
func mailCall(c *client.Client, method string, params, out any) error {
	return mailCallFor(c, method, params, out, callWait)
}

func mailCallFor(c *client.Client, method string, params, out any, timeout time.Duration) error {
	err := callFor(c, method, params, out, timeout)
	var perr *proto.Error
	if errors.As(err, &perr) && perr.Code != proto.ErrUnknown && perr.Code != proto.ErrInternal {
		return mailRefused{errors.New(perr.Message)}
	}
	return err
}

func mailSendCmd(c *client.Client, args []string, stdin io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("mail send", flag.ContinueOnError)
	wait := fs.Duration("wait", 0, "wait this long for the reply and print it (10m, 1h)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: conch mail send [-wait D] TO TEXT...")
	}
	if *wait < 0 {
		return errors.New("-wait cannot be negative")
	}
	text, err := mailArgText(fs.Args()[1:], stdin)
	if err != nil {
		return err
	}
	secs := int((*wait + time.Second - 1) / time.Second)
	var m proto.Mail
	if err := mailCall(c, proto.MethodMailSend, proto.MailSendParams{To: fs.Arg(0), Text: text, WaitSecs: secs}, &m); err != nil {
		return err
	}
	if *wait == 0 {
		fmt.Fprintf(out, "%s %s%s\n", m.ID, m.State, mailWhy(m))
		return nil
	}
	fmt.Fprintf(os.Stderr, "%s %s%s; waiting up to %s for a reply\n", m.ID, m.State, mailWhy(m), *wait)
	return mailAwait(c, m.ID, time.Now().Add(*wait), out)
}

func mailWhy(m proto.Mail) string {
	if m.Why == "" {
		return ""
	}
	return ": " + m.Why
}

// mailPoll is how often a wait asks. A question, not a subscription, so a
// server reload in the middle costs nothing but a reconnect.
var mailPoll = time.Second

// mailAwait waits for a reply to id until deadline and prints it. The
// reply is taken, so it is not typed into the sender as well. A dropped
// connection — the server reloading — is dialled again.
func mailAwait(c *client.Client, id string, deadline time.Time, out io.Writer) error {
	cur := c // the caller closes c; a reconnection is this function's
	defer func() {
		if cur != c {
			cur.Close()
		}
	}()
	for {
		var m proto.Mail
		err := mailCall(cur, proto.MethodMailGet, proto.MailRef{ID: id, Take: true}, &m)
		var refused mailRefused
		switch {
		case errors.As(err, &refused):
			return err
		case err != nil:
			if time.Now().After(deadline) {
				return err
			}
			if again, derr := connect(false); derr == nil {
				if cur != c {
					cur.Close()
				}
				cur = again
			}
		case m.State == proto.MailReplied:
			printReplies(out, m)
			return nil
		case m.State == proto.MailCancelled, m.State == proto.MailUndeliverable:
			return mailRefused{fmt.Errorf("%s is %s: %s", m.ID, m.State, m.Why)}
		}
		if !time.Now().Before(deadline) {
			return mailWaitOver{id}
		}
		time.Sleep(min(mailPoll, time.Until(deadline)+time.Millisecond))
	}
}

// printReplies prints a reply as it is, or several each with who wrote it.
func printReplies(w io.Writer, m proto.Mail) {
	if len(m.Replies) == 1 {
		fmt.Fprintln(w, m.Replies[0].Text)
		return
	}
	for _, r := range m.Replies {
		fmt.Fprintf(w, "from %s: %s\n", r.FromLabel, r.Text)
	}
}

func mailListCmd(c *client.Client, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("mail ls", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the list as JSON")
	all := fs.Bool("all", false, "include messages finished more than a day ago")
	pane := fs.String("pane", "", "only what this pane sent or was sent")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: conch mail ls [-json] [-all] [-pane P]")
	}
	p := proto.MailListParams{All: *all}
	if *pane != "" {
		id, err := resolvePane(c, *pane)
		if err != nil {
			return err
		}
		p.Pane = id
	}
	var list proto.MailList
	if err := mailCall(c, proto.MethodMailList, p, &list); err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(w, list)
	}
	if len(list.Mail) == 0 {
		fmt.Fprintln(w, "no mail")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tFROM\tTO\tSTATE\tTEXT")
	for _, m := range list.Mail {
		state := m.State
		if m.State == proto.MailHeld && m.Why != "" {
			state += ": " + m.Why
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.ID, m.FromLabel, m.To, state, oneLine(m.Text, 60))
	}
	return tw.Flush()
}

// oneLine is text on one line, cut to n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func printMail(w io.Writer, m proto.Mail) {
	fmt.Fprintf(w, "%s from %s to %s · %s%s\n", m.ID, m.FromLabel, m.To, m.State, mailWhy(m))
	fmt.Fprintf(w, "sent %s", m.Sent.Local().Format("2006-01-02 15:04:05"))
	if !m.Delivered.IsZero() {
		fmt.Fprintf(w, " · delivered %s", m.Delivered.Local().Format("15:04:05"))
	}
	if !m.WaitUntil.IsZero() {
		fmt.Fprintf(w, " · its sender waits until %s", m.WaitUntil.Local().Format("15:04:05"))
	}
	fmt.Fprintf(w, "\n\n%s\n", m.Text)
	for _, r := range m.Replies {
		fmt.Fprintf(w, "\n%s from %s at %s:\n%s\n", replyKind(r), r.FromLabel, r.At.Local().Format("15:04:05"), r.Text)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// replyKind says how a reply came: sent with conch mail reply, or taken
// from the agent's answer when its turn ended (off its screen when conch
// could not read its conversation).
func replyKind(r proto.MailReply) string {
	switch {
	case r.Screen:
		return "answer (read off its screen)"
	case r.Answer:
		return "answer"
	}
	return "reply"
}

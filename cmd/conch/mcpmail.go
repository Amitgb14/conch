package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// The mail tools: `conch mail` for an agent that would rather call a tool.
// Same methods, same payloads, as the commands (mail.go).

// mcpMailWaitMax bounds a tool's wait for a reply: an agent cuts a tool
// call off after a few minutes, and a cut call loses the reply it was
// about to return. Past it the tool says it is still waiting, and the
// reply reaches the agent as a message at the end of its turn.
const mcpMailWaitMax = 4 * time.Minute

const mailToArg = "who it is for: a pane (p8), its name, @TASK or coordinator within your run, or you (the person)"

func mcpMailTools() []mcpTool {
	return []mcpTool{
		{
			Name:        "mail_send",
			Title:       "Send mail to an agent",
			Description: "Send another agent a message. conch keeps it and types it in when that agent has finished its turn and is not asking anybody anything, so it never lands in the middle of its work. Ask a teammate what it knows instead of guessing. With wait_seconds, return its reply; if none comes in time, the reply reaches you as a message later.",
			Schema: schema([]string{"to", "text"}, map[string]any{
				"to":           strProp(mailToArg),
				"text":         strProp("the message"),
				"wait_seconds": numProp(fmt.Sprintf("wait this long for the reply and return it (at most %d)", int(mcpMailWaitMax/time.Second))),
			}),
			run: mcpMailSend,
		},
		{
			Name:        "mail_reply",
			Title:       "Reply to mail",
			Description: "Answer a message you were sent (it starts with ✉ and its id, m4). The sender gets the reply; then carry on with what you were doing.",
			Schema: schema([]string{"id", "text"}, map[string]any{
				"id":   strProp("the message's id (m4)"),
				"text": strProp("the reply"),
			}),
			run: mcpMailReply,
		},
		{
			Name:        "mail_inbox",
			Title:       "Your mail",
			Description: "The messages you sent and were sent: held (with what they wait for), delivered, replied (with the replies), cancelled or undeliverable.",
			Schema:      schema(nil, map[string]any{}),
			run:         mcpMailInbox,
		},
		{
			Name:        "mail_wait",
			Title:       "Wait for a reply",
			Description: "Wait again for the reply to a message you sent, and return it.",
			Schema: schema([]string{"id"}, map[string]any{
				"id":              strProp("the message's id (m4)"),
				"timeout_seconds": numProp(fmt.Sprintf("how long to wait (default and most %d)", int(mcpMailWaitMax/time.Second))),
			}),
			run: mcpMailWait,
		},
	}
}

// mcpMailWaitFor is a tool's wait: what was asked, within the bound.
func mcpMailWaitFor(secs *float64, def time.Duration) (time.Duration, error) {
	if secs == nil {
		return def, nil
	}
	if *secs < 0 {
		return 0, fmt.Errorf("a wait cannot be negative (%v)", *secs)
	}
	return min(time.Duration(*secs*float64(time.Second)), mcpMailWaitMax), nil
}

func mcpMailSend(c *client.Client, raw json.RawMessage) (any, error) {
	var args struct {
		To   string   `json:"to"`
		Text string   `json:"text"`
		Wait *float64 `json:"wait_seconds"`
	}
	if err := mcpArgs(raw, &args); err != nil {
		return nil, err
	}
	if err := needMail(c); err != nil {
		return nil, err
	}
	wait, err := mcpMailWaitFor(args.Wait, 0)
	if err != nil {
		return nil, err
	}
	// The server is told the whole wait the agent may still be in, so a
	// loop of waits is caught past the tool's own bound.
	var m proto.Mail
	if err := mailCall(c, proto.MethodMailSend, proto.MailSendParams{To: args.To, Text: args.Text, WaitSecs: int((wait + time.Second - 1) / time.Second)}, &m); err != nil {
		return nil, err
	}
	if wait == 0 {
		return toolResult(fmt.Sprintf("%s %s%s", m.ID, m.State, mailWhy(m)), m), nil
	}
	return mcpMailAwait(c, m.ID, wait)
}

// mcpMailAwait waits for a reply. Running out is not an error: the
// message is still open and the reply will come as mail.
func mcpMailAwait(c *client.Client, id string, wait time.Duration) (any, error) {
	var out bytes.Buffer
	err := mailAwait(c, id, time.Now().Add(wait), &out)
	var over mailWaitOver
	switch {
	case errors.As(err, &over):
		return toolResult(fmt.Sprintf("no reply to %s in %s; it stays open, and the reply will reach you as a message when your turn ends", id, wait), map[string]any{"id": id, "replied": false}), nil
	case err != nil:
		return nil, err
	}
	reply := strings.TrimRight(out.String(), "\n")
	return toolResult("the reply to "+id+": "+reply, map[string]any{"id": id, "replied": true, "reply": reply}), nil
}

func mcpMailReply(c *client.Client, raw json.RawMessage) (any, error) {
	var args struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	if err := mcpArgs(raw, &args); err != nil {
		return nil, err
	}
	if err := needMail(c); err != nil {
		return nil, err
	}
	var m proto.Mail
	if err := mailCall(c, proto.MethodMailReply, proto.MailReplyParams{ID: args.ID, Text: args.Text}, &m); err != nil {
		return nil, err
	}
	return toolResult("replied to "+m.ID+" from "+m.FromLabel, m), nil
}

func mcpMailInbox(c *client.Client, raw json.RawMessage) (any, error) {
	if err := mcpArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	if err := needMail(c); err != nil {
		return nil, err
	}
	var list proto.MailList
	if err := mailCall(c, proto.MethodMailList, proto.MailListParams{}, &list); err != nil {
		return nil, err
	}
	if len(list.Mail) == 0 {
		return toolResult("no mail", list), nil
	}
	var sb strings.Builder
	for _, m := range list.Mail {
		fmt.Fprintf(&sb, "%s from %s to %s: %s%s — %s\n", m.ID, m.FromLabel, m.To, m.State, mailWhy(m), oneLine(m.Text, 80))
		for _, r := range m.Replies {
			fmt.Fprintf(&sb, "  %s from %s: %s\n", replyKind(r), r.FromLabel, oneLine(r.Text, 200))
		}
	}
	return toolResult(strings.TrimRight(sb.String(), "\n"), list), nil
}

func mcpMailWait(c *client.Client, raw json.RawMessage) (any, error) {
	var args struct {
		ID      string   `json:"id"`
		Timeout *float64 `json:"timeout_seconds"`
	}
	if err := mcpArgs(raw, &args); err != nil {
		return nil, err
	}
	if err := needMail(c); err != nil {
		return nil, err
	}
	wait, err := mcpMailWaitFor(args.Timeout, mcpMailWaitMax)
	if err != nil {
		return nil, err
	}
	return mcpMailAwait(c, args.ID, wait)
}

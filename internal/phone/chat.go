package phone

import (
	"strings"

	"github.com/Amitgb14/conch/internal/fleet"
	"github.com/Amitgb14/conch/internal/proto"
)

// A Chat session on the phone (#428): its conversation read and spoken to
// through the pane's own machine, as Conch.app does — the items, state and
// queue of chat.subscribe, chat.send, chat.answer and chat.interrupt.
// Every route asks the pane's machine for chat.v1 and names it when it
// lacks it.

// ChatView is GET /api/chat?pane=: the chat as it stands, Since an epoch
// and seq the phone already has (only what changed comes back, or all of
// it with Reset when the journal was compacted).
type ChatView struct {
	Pane  string             `json:"pane"`
	Epoch string             `json:"epoch"`
	Seq   int64              `json:"seq"`
	Reset bool               `json:"reset,omitempty"`
	Items []proto.ChatItem   `json:"items"`
	State *proto.ChatState   `json:"state,omitempty"`
	Queue []proto.ChatQueued `json:"queue"`
}

// ChatSendRequest is POST /api/chat/send: Dispatch "" or "queue" for the
// turn's end, "steer" into the running turn.
type ChatSendRequest struct {
	Pane     string `json:"pane"`
	Text     string `json:"text"`
	Dispatch string `json:"dispatch,omitempty"`
}

// ChatSendResult says what was done: "sent", "queued" or "steered".
type ChatSendResult struct {
	Pane string `json:"pane"`
	Done string `json:"done"`
	Why  string `json:"why,omitempty"`
}

// ChatAnswerRequest is POST /api/chat/answer: an approval's option (and a
// reason with Deny), or a question's answers, for the item at Ver.
type ChatAnswerRequest struct {
	Pane    string                `json:"pane"`
	Item    string                `json:"item"`
	Ver     int64                 `json:"ver"`
	Option  string                `json:"option,omitempty"`
	Reason  string                `json:"reason,omitempty"`
	Answers []proto.ChatAskAnswer `json:"answers,omitempty"`
}

// ChatQueueRequest is POST /api/chat/queue: a queued message changed to
// Text, or dropped with Action "drop".
type ChatQueueRequest struct {
	Pane   string `json:"pane"`
	Item   string `json:"item"`
	Text   string `json:"text,omitempty"`
	Action string `json:"action,omitempty"`
}

// ChatStopRequest is POST /api/chat/stop: the turn stopped.
type ChatStopRequest struct {
	Pane string `json:"pane"`
}

func (g *Gateway) chatView(rq *request) (any, *APIError) {
	q := rq.r.URL.Query()
	cl, pane, id, aerr := g.paneOn(rq.dev, q.Get("pane"))
	if q.Get("pane") == "" {
		return nil, apiErr(CodeBadRequest, "which pane? pane is missing")
	}
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat); aerr != nil {
		return nil, aerr
	}
	p := proto.ChatSubscribeParams{ID: pane, Epoch: q.Get("epoch")}
	if s := q.Get("seq"); s != "" {
		var n int64
		for _, r := range s {
			if r < '0' || r > '9' {
				return nil, apiErr(CodeBadRequest, "seq is a number")
			}
			n = n*10 + int64(r-'0')
		}
		p.Seq = n
	}
	var b proto.ChatBatch
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodChatSubscribe, p, &b); aerr != nil {
		return nil, aerr
	}
	// Read, not followed: the phone asks again (or its socket is told).
	_ = g.callOn(rq, cl, callTimeout, proto.MethodChatUnsubscribe, proto.PaneRef{ID: pane}, nil)
	v := ChatView{Pane: id, Epoch: b.Epoch, Seq: b.Seq, Reset: b.Reset, Items: b.Items, State: b.State, Queue: b.Queue}
	if v.Items == nil {
		v.Items = []proto.ChatItem{}
	}
	if v.Queue == nil {
		v.Queue = []proto.ChatQueued{}
	}
	return v, nil
}

func (g *Gateway) chatSend(rq *request) (any, *APIError) {
	var req ChatSendRequest
	if aerr := rq.decode(&req); aerr != nil {
		return nil, aerr
	}
	if strings.TrimSpace(req.Text) == "" {
		return nil, apiErr(CodeBadRequest, "a message needs some text")
	}
	switch req.Dispatch {
	case "", proto.ChatDispatchQueue, proto.ChatDispatchSteer:
	default:
		return nil, apiErr(CodeBadRequest, "dispatch is queue or steer")
	}
	cl, pane, id, aerr := g.paneOn(rq.dev, req.Pane)
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat); aerr != nil {
		return nil, aerr
	}
	var res proto.ChatSendResult
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodChatSend,
		proto.ChatSendParams{ID: pane, Text: req.Text, Dispatch: req.Dispatch, By: "phone"}, &res); aerr != nil {
		return nil, aerr
	}
	return ChatSendResult{Pane: id, Done: res.Done, Why: res.Why}, nil
}

func (g *Gateway) chatAnswer(rq *request) (any, *APIError) {
	var req ChatAnswerRequest
	if aerr := rq.decode(&req); aerr != nil {
		return nil, aerr
	}
	if req.Item == "" || (req.Option == "" && len(req.Answers) == 0) {
		return nil, apiErr(CodeBadRequest, "an answer needs its item and an option or answers")
	}
	cl, pane, id, aerr := g.paneOn(rq.dev, req.Pane)
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat); aerr != nil {
		return nil, aerr
	}
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodChatAnswer, proto.ChatAnswerParams{ID: pane, Item: req.Item, Ver: req.Ver,
		Answer: proto.ChatAnswer{Option: req.Option, Reason: req.Reason, Answers: req.Answers}, By: "phone"}, nil); aerr != nil {
		return nil, aerr
	}
	return nil, nil
}

func (g *Gateway) chatQueue(rq *request) (any, *APIError) {
	var req ChatQueueRequest
	if aerr := rq.decode(&req); aerr != nil {
		return nil, aerr
	}
	method := proto.MethodChatQueueEdit
	switch req.Action {
	case "", "edit":
		if strings.TrimSpace(req.Text) == "" {
			return nil, apiErr(CodeBadRequest, "drop it rather than leave it empty")
		}
	case "drop":
		method = proto.MethodChatQueueDrop
	default:
		return nil, apiErr(CodeBadRequest, "action is edit or drop")
	}
	if req.Item == "" {
		return nil, apiErr(CodeBadRequest, "which queued message? item is missing")
	}
	cl, pane, id, aerr := g.paneOn(rq.dev, req.Pane)
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat); aerr != nil {
		return nil, aerr
	}
	if aerr := g.callOn(rq, cl, callTimeout, method, proto.ChatQueueParams{ID: pane, Item: req.Item, Text: req.Text}, nil); aerr != nil {
		return nil, aerr
	}
	return nil, nil
}

func (g *Gateway) chatStop(rq *request) (any, *APIError) {
	var req ChatStopRequest
	if aerr := rq.decode(&req); aerr != nil {
		return nil, aerr
	}
	cl, pane, id, aerr := g.paneOn(rq.dev, req.Pane)
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat); aerr != nil {
		return nil, aerr
	}
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodChatInterrupt, proto.ChatInterruptParams{ID: pane}, nil); aerr != nil {
		return nil, aerr
	}
	return nil, nil
}

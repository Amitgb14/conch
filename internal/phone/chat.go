package phone

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"crypto/subtle"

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
	// Files are on the pane's machine already (POST /api/attach's paths),
	// sent with the message as attachments.
	Files []string `json:"files,omitempty"`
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
		proto.ChatSendParams{ID: pane, Text: req.Text, Files: req.Files, Dispatch: req.Dispatch, By: "phone"}, &res); aerr != nil {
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

// maxPicture is the largest picture a phone is sent: a screenshot or a
// chart, not a photo library.
const maxPicture = 5 << 20

// pictureTypes are what a phone is sent, by extension: pictures a browser
// draws, and not SVG, which can carry script.
var pictureTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

// ChatPicture is GET /api/chat/picture?pane=&item=&path=: a picture the
// chat's item names, as the phone shows it (Data is base64 in JSON, so it
// crosses the relay as everything else does).
type ChatPicture struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size"`
	Data []byte `json:"data"`
}

// chatPicture serves a picture only when the item names it exactly — in
// its text or among its files — so a phone reads what the chat shows and
// nothing else on the machine; it is read there, through fs.download.
func (g *Gateway) chatPicture(rq *request) (any, *APIError) {
	q := rq.r.URL.Query()
	name, itemID := q.Get("path"), q.Get("item")
	if name == "" || itemID == "" {
		return nil, apiErr(CodeBadRequest, "which picture? pane, item and path are needed")
	}
	typ, ok := pictureTypes[strings.ToLower(path.Ext(name))]
	if !ok {
		return nil, apiErr(CodeBadRequest, name+" is not a picture the phone shows")
	}
	cl, pane, id, aerr := g.paneOn(rq.dev, q.Get("pane"))
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat, proto.CapFSTransfer); aerr != nil {
		return nil, aerr
	}
	var b proto.ChatBatch
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodChatSubscribe, proto.ChatSubscribeParams{ID: pane}, &b); aerr != nil {
		return nil, aerr
	}
	_ = g.callOn(rq, cl, callTimeout, proto.MethodChatUnsubscribe, proto.PaneRef{ID: pane}, nil)
	i := slices.IndexFunc(b.Items, func(it proto.ChatItem) bool { return it.ID == itemID })
	if i < 0 || (!strings.Contains(b.Items[i].Text, name) && !slices.Contains(b.Items[i].Files, name)) {
		return nil, apiErr(CodeForbidden, "the chat does not name "+name+" there")
	}
	full := name
	if !filepath.IsAbs(full) && !strings.HasPrefix(full, "~/") {
		var list proto.PaneList
		if aerr := g.callOn(rq, cl, callTimeout, proto.MethodPaneList, nil, &list); aerr != nil {
			return nil, aerr
		}
		if k := slices.IndexFunc(list.Panes, func(p proto.PaneInfo) bool { return p.ID == pane }); k >= 0 && list.Panes[k].Cwd != "" {
			full = filepath.Join(list.Panes[k].Cwd, full)
		}
	}
	var dl proto.FSDownload
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodFSDownload, proto.FSDownloadParams{Path: full}, &dl); aerr != nil {
		// Every server so far says a missing file as a bad request.
		if aerr.Code == CodeBadRequest && strings.HasSuffix(aerr.Message, "doesn't exist") {
			return nil, apiErr(CodeNotFound, name+" is not there any more")
		}
		return nil, aerr
	}
	if dl.Dir {
		return nil, apiErr(CodeBadRequest, name+" is a folder")
	}
	if dl.Size > maxPicture {
		return nil, apiErr(CodeTooLarge, name+" is larger than "+byteSize(maxPicture)+", the most a phone is sent")
	}
	out := ChatPicture{Path: full, Type: typ, Size: dl.Size}
	for {
		var c proto.FSDownloadChunk
		if aerr := g.callOn(rq, cl, callTimeout, proto.MethodFSDownloadRead, proto.FSDownloadReadParams{ID: dl.ID, Offset: int64(len(out.Data))}, &c); aerr != nil {
			return nil, aerr
		}
		out.Data = append(out.Data, c.Data...)
		if c.EOF || len(c.Data) == 0 || len(out.Data) > maxPicture {
			break
		}
	}
	if len(out.Data) > maxPicture {
		return nil, apiErr(CodeTooLarge, name+" grew past "+byteSize(maxPicture)+" while it was read")
	}
	return out, nil
}

// chatWaiting is the oldest item a chat waits on the person for, from
// the items chat.subscribe gives; nil when it waits on nothing.
func chatWaiting(items []proto.ChatItem) *proto.ChatItem {
	for i := range items {
		it := &items[i]
		if (it.Approval != nil || it.Question != nil) && it.Answer == nil && it.EndedAs == "" {
			return it
		}
	}
	return nil
}

// chatQuestion is a waiting chat's question as the agent list and a push
// say it: an approval's title and options, or one question's choices. A
// question of several parts, or several answers, has no buttons: it is
// answered in the chat. Its ID covers the item and its version, so an
// answer to one that has since changed is refused.
func chatQuestion(p proto.PaneInfo, it *proto.ChatItem) *Question {
	if p.Agent == nil || p.Agent.State != proto.AgentBlocked {
		return nil
	}
	q := &Question{Text: strings.TrimSpace(p.Agent.Message), Choices: []Choice{}}
	switch {
	case it == nil:
	case it.Approval != nil:
		q.Text = it.Approval.Title
		for i, o := range it.Approval.Options {
			q.Choices = append(q.Choices, Choice{Choice: strconv.Itoa(i + 1), Label: o.Label})
		}
	case it.Question != nil && len(it.Question.Questions) > 0:
		first := it.Question.Questions[0]
		q.Text = first.Question
		if len(it.Question.Questions) == 1 && !first.Multi {
			for i, o := range first.Options {
				q.Choices = append(q.Choices, Choice{Choice: strconv.Itoa(i + 1), Label: o.Label})
			}
		}
	}
	key := p.ID
	if it != nil {
		key += fmt.Sprintf("\x00%s\x00%d", it.ID, it.Ver)
	}
	q.ID = questionID(key, p.Agent.Since, q)
	return q
}

// chatItems is a chat's items, read and let go, as a list does.
func chatItems(ctx context.Context, c caller, pane string) ([]proto.ChatItem, error) {
	var b proto.ChatBatch
	if err := c.Call(ctx, proto.MethodChatSubscribe, proto.ChatSubscribeParams{ID: pane}, &b); err != nil {
		return nil, err
	}
	_ = c.Call(ctx, proto.MethodChatUnsubscribe, proto.PaneRef{ID: pane}, nil)
	return b.Items, nil
}

// chatAnswerChoice answers a waiting chat from the agent list: the
// question looked up again, refused when it is not the one the phone was
// shown, and the choice sent as chat.answer rather than keys.
func (g *Gateway) chatAnswerChoice(rq *request, c caller, info proto.PaneInfo, id string, req AnswerRequest) (any, *APIError) {
	items, err := chatItems(rq.r.Context(), c, info.ID)
	if err != nil {
		return nil, apiErr(CodeServerUnavailable, "the chat couldn't be read: "+err.Error())
	}
	it := chatWaiting(items)
	q := chatQuestion(info, it)
	if it == nil || subtle.ConstantTimeCompare([]byte(q.ID), []byte(req.QuestionID)) != 1 {
		return nil, apiErr(CodeQuestionChanged, "the chat in "+req.Pane+" is asking something else now; nothing was sent")
	}
	if len(q.Choices) == 0 {
		return nil, apiErr(CodeNoChoices, "this question is answered in the chat itself")
	}
	n, err := strconv.Atoi(req.Choice)
	if err != nil || n < 1 || n > len(q.Choices) {
		return nil, apiErr(CodeBadRequest, "the question has no choice "+strconv.Quote(req.Choice))
	}
	ans := proto.ChatAnswer{}
	if it.Approval != nil {
		ans.Option = it.Approval.Options[n-1].ID
	} else {
		ans.Answers = []proto.ChatAskAnswer{{Choices: []string{it.Question.Questions[0].Options[n-1].Label}}}
	}
	if err := c.Call(rq.r.Context(), proto.MethodChatAnswer, proto.ChatAnswerParams{ID: info.ID, Item: it.ID, Ver: it.Ver, Answer: ans, By: "phone"}, nil); err != nil {
		return nil, apiErr(CodeQuestionChanged, "the chat would not take it: "+err.Error())
	}
	return AnswerResponse{Pane: id, Sent: true}, nil
}

// ChatSetRequest is POST /api/chat/set: a chat's model, effort,
// permission or plan mode, as Conch.app's pills change them. Plan is a
// pointer so that leaving it out is not turning it off.
type ChatSetRequest struct {
	Pane       string `json:"pane"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Permission string `json:"permission,omitempty"`
	Plan       *bool  `json:"plan,omitempty"`
}

// chatSet is chat.set. The model, effort and plan mode are what a device
// that may reply changes; the permission only one with full control,
// since Full Access is the agent no longer asking anybody.
func (g *Gateway) chatSet(rq *request) (any, *APIError) {
	var req ChatSetRequest
	if aerr := rq.decode(&req); aerr != nil {
		return nil, aerr
	}
	if req.Model == "" && req.Effort == "" && req.Permission == "" && req.Plan == nil {
		return nil, apiErr(CodeBadRequest, "nothing to change: model, effort, permission or plan")
	}
	if req.Permission != "" && !allows(rq.dev.Permission, PermFull) {
		return nil, apiErr(CodeForbidden, "changing what the agent may do without asking needs a device with full control")
	}
	cl, pane, id, aerr := g.paneOn(rq.dev, req.Pane)
	if aerr != nil {
		return nil, aerr
	}
	if aerr := g.lacks(fleet.MachineOf(id), cl, proto.CapChat); aerr != nil {
		return nil, aerr
	}
	p := proto.ChatSetParams{ID: pane, Model: req.Model, Effort: req.Effort, Permission: req.Permission}
	if req.Plan != nil {
		p.Plan, p.PlanSet = *req.Plan, true
	}
	if aerr := g.callOn(rq, cl, callTimeout, proto.MethodChatSet, p, nil); aerr != nil {
		return nil, aerr
	}
	return nil, nil
}

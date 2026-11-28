// Command codexfake stands in for `codex app-server` — Codex's JSON-RPC
// over stdio — for testing conch's chat host (internal/chat) without the
// real agent or a model.
//
// `codexfake --version` prints a version: CODEXFAKE_VERSION, else one new
// enough. `codexfake app-server` speaks the protocol, and a turn does
// what its message says:
//
//	hello   streams "Hello" in two deltas
//	cmd     asks to run `go test ./...`, then says the decision
//	ask     asks two questions (requestUserInput), then says the answers
//	edit    changes a.go and updates its plan
//	slow    works until interrupted (turn/interrupt) or steered (turn/steer)
//	exit    exits mid-turn, saying why on stderr
//	fail    ends the turn failed
//	*       "you said: ..."
//
// thread/start's thread is thr-PID;
// thread/resume of "missing" fails; of anything else it has one turn of
// history. thread/fork names its new thread THREAD-fork[-TURN];
// thread/revert answers and changes nothing. CODEXFAKE_LOG names a file each line read is written to.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

type msg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

var (
	wmu     sync.Mutex
	log     *os.File
	// thread is new for each run, as a Codex thread's id is.
	thread  = fmt.Sprintf("thr-%d", os.Getpid())
	turnN   int
	current string // the running turn
	curMu   sync.Mutex
	srvN    int
	waiting = map[string]chan json.RawMessage{}
	wait    sync.Mutex
	stop    = make(chan string, 4) // "interrupt" or "steer:TEXT"
)

func send(v any) {
	b, _ := json.Marshal(v)
	wmu.Lock()
	defer wmu.Unlock()
	os.Stdout.Write(append(b, '\n'))
}

func notify(method string, params any) { send(map[string]any{"method": method, "params": params}) }

func reply(id json.RawMessage, result any) { send(map[string]any{"id": id, "result": result}) }

func replyErr(id json.RawMessage, text string) {
	send(map[string]any{"id": id, "error": map[string]any{"code": -32000, "message": text}})
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		v := os.Getenv("CODEXFAKE_VERSION")
		if v == "" {
			v = "0.180.0"
		}
		fmt.Println("codex-cli " + v)
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "app-server" {
		fmt.Fprintln(os.Stderr, "usage: codexfake app-server")
		os.Exit(2)
	}
	if p := os.Getenv("CODEXFAKE_LOG"); p != "" {
		log, _ = os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		log.WriteString("argv " + strings.Join(os.Args[1:], " ") + "\n")
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		if log != nil {
			log.WriteString(sc.Text() + "\n")
		}
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" {
			wait.Lock()
			ch := waiting[strings.Trim(string(m.ID), `"`)]
			wait.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		handle(m)
	}
}

func handle(m msg) {
	var p map[string]any
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "initialize":
		reply(m.ID, map[string]any{"userAgent": "codexfake", "platformOs": "test"})
	case "initialized":
	case "thread/start":
		reply(m.ID, map[string]any{"thread": map[string]any{"id": thread, "turns": []any{}}, "model": "gpt-fake", "reasoningEffort": "medium"})
	case "thread/resume":
		id, _ := p["threadId"].(string)
		if id == "missing" {
			replyErr(m.ID, "no thread missing")
			return
		}
		thread = id
		turns := []any{}
		if ex, _ := p["excludeTurns"].(bool); !ex {
			turns = append(turns, map[string]any{"id": "old", "items": []any{
				map[string]any{"type": "userMessage", "id": "u-old", "content": []any{map[string]any{"type": "text", "text": "earlier"}}},
				map[string]any{"type": "agentMessage", "id": "a-old", "text": "before"},
			}})
		}
		reply(m.ID, map[string]any{"thread": map[string]any{"id": id, "turns": turns}, "model": "gpt-fake"})
	case "thread/fork":
		id, _ := p["threadId"].(string)
		if id == "missing" {
			replyErr(m.ID, "no thread missing")
			return
		}
		at, _ := p["lastTurnId"].(string)
		thread = id + "-fork"
		if at != "" {
			thread += "-" + at
		}
		reply(m.ID, map[string]any{"thread": map[string]any{"id": thread, "turns": []any{}}, "model": "gpt-fake"})
	case "thread/revert":
		if _, ok := p["beforeTurnId"].(string); !ok {
			replyErr(m.ID, "beforeTurnId is required")
			return
		}
		reply(m.ID, map[string]any{"thread": map[string]any{"id": thread, "turns": []any{}}})
	case "turn/start":
		curMu.Lock()
		turnN++
		current = fmt.Sprintf("turn-%d", turnN)
		id := current
		curMu.Unlock()
		reply(m.ID, map[string]any{"turn": map[string]any{"id": id, "status": "inProgress", "items": []any{}}})
		go turn(id, inputText(p))
	case "turn/steer":
		curMu.Lock()
		cur := current
		curMu.Unlock()
		if want, _ := p["expectedTurnId"].(string); want != cur || cur == "" {
			replyErr(m.ID, "no such active turn")
			return
		}
		reply(m.ID, map[string]any{"turnId": cur})
		stop <- "steer:" + inputText(p)
	case "turn/interrupt":
		reply(m.ID, map[string]any{})
		stop <- "interrupt"
	default:
		replyErr(m.ID, "unknown method "+m.Method)
	}
}

func inputText(p map[string]any) string {
	in, _ := p["input"].([]any)
	var parts []string
	for _, x := range in {
		xm, _ := x.(map[string]any)
		if t, ok := xm["text"].(string); ok {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "")
}

// ask sends a request of the server's own and waits for its answer.
func ask(method string, params map[string]any) map[string]any {
	wait.Lock()
	srvN++
	id := fmt.Sprintf("srv-%d", srvN)
	ch := make(chan json.RawMessage, 1)
	waiting[id] = ch
	wait.Unlock()
	send(map[string]any{"id": id, "method": method, "params": params})
	var r map[string]any
	_ = json.Unmarshal(<-ch, &r)
	notify("serverRequest/resolved", map[string]any{"threadId": thread, "requestId": id})
	return r
}

func message(turn, id, text string) {
	notify("item/started", map[string]any{"threadId": thread, "turnId": turn, "item": map[string]any{"type": "agentMessage", "id": id, "text": ""}})
	notify("item/agentMessage/delta", map[string]any{"threadId": thread, "turnId": turn, "itemId": id, "delta": text})
	notify("item/completed", map[string]any{"threadId": thread, "turnId": turn, "item": map[string]any{"type": "agentMessage", "id": id, "text": text}})
}

func done(turn, status, errText string) {
	curMu.Lock()
	current = ""
	curMu.Unlock()
	t := map[string]any{"id": turn, "status": status, "items": []any{}, "durationMs": 900}
	if errText != "" {
		t["error"] = map[string]any{"message": errText}
	}
	notify("turn/completed", map[string]any{"threadId": thread, "turn": t})
}

func turn(id, text string) {
	notify("turn/started", map[string]any{"threadId": thread, "turn": map[string]any{"id": id, "status": "inProgress", "items": []any{}}})
	word, _, _ := strings.Cut(text, " ")
	switch word {
	case "hello":
		notify("item/started", map[string]any{"threadId": thread, "turnId": id, "item": map[string]any{"type": "agentMessage", "id": id + "-m1", "text": ""}})
		for _, d := range []string{"Hel", "lo"} {
			notify("item/agentMessage/delta", map[string]any{"threadId": thread, "turnId": id, "itemId": id + "-m1", "delta": d})
			time.Sleep(5 * time.Millisecond)
		}
		notify("item/completed", map[string]any{"threadId": thread, "turnId": id, "item": map[string]any{"type": "agentMessage", "id": id + "-m1", "text": "Hello"}})
		done(id, "completed", "")
	case "cmd":
		item := map[string]any{"type": "commandExecution", "id": "c1", "command": "go test ./...", "cwd": "/", "status": "inProgress", "commandActions": []any{}}
		notify("item/started", map[string]any{"threadId": thread, "turnId": id, "item": item})
		r := ask("item/commandExecution/requestApproval", map[string]any{"threadId": thread, "turnId": id, "itemId": "c1", "command": "go test ./...", "reason": "it writes outside the sandbox"})
		if r["decision"] == "accept" || r["decision"] == "acceptForSession" {
			notify("item/commandExecution/outputDelta", map[string]any{"threadId": thread, "turnId": id, "itemId": "c1", "delta": "ok\n"})
			item["status"], item["aggregatedOutput"] = "completed", "ok\n"
		} else {
			item["status"] = "declined"
		}
		notify("item/completed", map[string]any{"threadId": thread, "turnId": id, "item": item})
		message(id, id+"-m2", fmt.Sprintf("decision=%v", r["decision"]))
		done(id, "completed", "")
	case "ask":
		r := ask("item/tool/requestUserInput", map[string]any{"threadId": thread, "turnId": id, "itemId": "q1", "isBlocking": true, "questions": []any{
			map[string]any{"id": "colour", "header": "Colour", "question": "Which colour?", "isOther": true, "isSecret": false,
				"options": []any{map[string]any{"label": "Red", "description": "warm"}, map[string]any{"label": "Blue", "description": "cool"}}},
			map[string]any{"id": "name", "header": "Name", "question": "What name?", "isOther": true, "isSecret": false, "options": nil},
		}})
		b, _ := json.Marshal(r["answers"])
		message(id, id+"-m3", "answers "+string(b))
		done(id, "completed", "")
	case "edit":
		diff := "--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,3 @@\n package a\n-x := 1\n+x := 2\n+y := 3\n"
		fc := map[string]any{"type": "fileChange", "id": "f1", "status": "completed", "changes": []any{
			map[string]any{"path": "a.go", "kind": map[string]any{"type": "update", "move_path": nil}, "diff": diff}}}
		notify("item/started", map[string]any{"threadId": thread, "turnId": id, "item": fc})
		notify("item/completed", map[string]any{"threadId": thread, "turnId": id, "item": fc})
		notify("turn/plan/updated", map[string]any{"threadId": thread, "turnId": id, "plan": []any{
			map[string]any{"step": "Write the test", "status": "completed"}, map[string]any{"step": "Fix it", "status": "inProgress"}}})
		message(id, id+"-m4", "edited")
		done(id, "completed", "")
	case "slow":
		notify("item/started", map[string]any{"threadId": thread, "turnId": id, "item": map[string]any{"type": "agentMessage", "id": id + "-m5", "text": ""}})
		notify("item/agentMessage/delta", map[string]any{"threadId": thread, "turnId": id, "itemId": id + "-m5", "delta": "working"})
		s := <-stop
		if s == "interrupt" {
			done(id, "interrupted", "")
			return
		}
		message(id, id+"-m6", "heard: "+strings.TrimPrefix(s, "steer:"))
		done(id, "completed", "")
	case "exit":
		fmt.Fprintln(os.Stderr, "boom: the fake fell over")
		os.Exit(3)
	case "fail":
		done(id, "failed", "the model refused")
	default:
		message(id, id+"-m0", "you said: "+text)
		done(id, "completed", "")
	}
}

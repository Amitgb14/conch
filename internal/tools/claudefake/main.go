// Command claudefake stands in for Claude Code in stream-json mode — the
// control protocol its Agent SDK speaks — for testing conch's chat host
// (internal/chat) without the real agent or a model.
//
// `claudefake --version` prints a version: CLAUDEFAKE_VERSION, else one
// new enough. Otherwise it reads {"type":"user"} and control requests on
// stdin and answers by what a message says:
//
//	hello   streams "Hello" in two pieces, then a whole message
//	bash    asks to run `go test ./...` (can_use_tool), then says whether it was allowed
//	ask     asks AskUserQuestion two questions, then says the answers
//	plan    proposes a plan (ExitPlanMode), then says whether to build it
//	edit    edits a.go and writes its todo list
//	slow    streams a little, then works until interrupted; a message
//	        sent meanwhile is heard within the turn
//	list    streams a list with no tool step, so a message sent meanwhile
//	        is answered as a turn of its own once it ends, as Claude Code
//	        does
//
// With --replay-user-messages each message is echoed, with its uuid, when
// it is taken in.
//
//	/clear  starts a new session, as Claude Code's /clear does
//	exit    exits mid-turn, saying why on stderr
//	fail    ends the turn with an error
//	*       "you said: ..."
//
// CLAUDEFAKE_LOG names a file each line it reads, and its arguments, are
// written to.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	wmu     sync.Mutex
	log     *os.File
	session = "fake-session"
	waiting = map[string]chan map[string]any{} // can_use_tool by request_id
	wait    sync.Mutex
	nextReq int
	// interrupted and steered are the slow turn's to hear.
	interrupted = make(chan struct{}, 1)
	steered     = make(chan steer, 4)
	replay      bool
	busy        bool
	// bypassAllowed: launched so that bypassPermissions may be set.
	bypassAllowed bool
	// stdioPrompts: as the real Claude Code (2.1.332), a prompt reaches the
	// host as can_use_tool only with --permission-prompt-tool stdio; with
	// --permission-prompts host alone it is denied and nothing is asked.
	stdioPrompts bool
	busyMu       sync.Mutex
	// mode is the permission mode it was started in or last set to, said
	// at each turn's start as the real one does.
	mode   = "manual"
	modeMu sync.Mutex
	edits  atomic.Int32
)

func send(v any) {
	b, _ := json.Marshal(v)
	wmu.Lock()
	defer wmu.Unlock()
	os.Stdout.Write(append(b, '\n'))
}

func note(s string) {
	if log != nil {
		wmu.Lock()
		log.WriteString(s + "\n")
		wmu.Unlock()
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		v := os.Getenv("CLAUDEFAKE_VERSION")
		if v == "" {
			v = "2.1.400"
		}
		fmt.Println(v + " (Claude Code)")
		return
	}
	if p := os.Getenv("CLAUDEFAKE_LOG"); p != "" {
		log, _ = os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	}
	note("argv " + strings.Join(os.Args[1:], " "))
	for i, a := range os.Args {
		if (a == "--session-id" || a == "--resume") && i+1 < len(os.Args) {
			session = os.Args[i+1]
		}
		if a == "--permission-mode" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
		}
		if a == "--replay-user-messages" {
			replay = true
		}
		// As the real one: bypassPermissions only where it was allowed
		// at launch (2.1.335 refuses it otherwise).
		if a == "--allow-dangerously-skip-permissions" || a == "--dangerously-skip-permissions" {
			bypassAllowed = true
		}
		if a == "--permission-prompt-tool" && i+1 < len(os.Args) && os.Args[i+1] == "stdio" {
			stdioPrompts = true
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		note("in " + sc.Text())
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch m["type"] {
		case "control_request":
			control(m)
		case "control_response":
			r, _ := m["response"].(map[string]any)
			id, _ := r["request_id"].(string)
			wait.Lock()
			ch := waiting[id]
			delete(waiting, id)
			wait.Unlock()
			if ch != nil {
				ch <- r
			}
		case "user":
			text := userText(m)
			uuid, _ := m["uuid"].(string)
			busyMu.Lock()
			was := busy
			busy = true
			busyMu.Unlock()
			if was {
				steered <- steer{text, uuid}
				continue
			}
			go func() {
				echo(text, uuid)
				turn(text)
			}()
		}
	}
}

type steer struct{ text, uuid string }

// echo is --replay-user-messages: a message given back as it is taken in.
func echo(text, uuid string) {
	if !replay {
		return
	}
	if uuid == "" {
		uuid = fmt.Sprintf("echo-%d", edits.Add(1))
	}
	send(map[string]any{"type": "user", "session_id": session, "parent_tool_use_id": nil, "uuid": uuid, "isReplay": true,
		"message": map[string]any{"role": "user", "content": text}})
}

func userText(m map[string]any) string {
	msg, _ := m["message"].(map[string]any)
	switch c := msg["content"].(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, b := range c {
			bm, _ := b.(map[string]any)
			if t, ok := bm["text"].(string); ok {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "")
	}
	return ""
}

func control(m map[string]any) {
	id, _ := m["request_id"].(string)
	req, _ := m["request"].(map[string]any)
	ok := func(body map[string]any) {
		send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": id, "response": body}})
	}
	switch req["subtype"] {
	case "initialize":
		ok(map[string]any{"commands": []any{map[string]any{"name": "compact"}, map[string]any{"name": "review"}},
			"models": []any{map[string]any{"value": "opus"}, map[string]any{"value": "sonnet"}}})
	case "interrupt":
		ok(map[string]any{})
		select {
		case interrupted <- struct{}{}:
		default:
		}
	case "set_permission_mode":
		if m, _ := req["mode"].(string); m == "bypassPermissions" && !bypassAllowed {
			send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": id,
				"error": "Cannot set permission mode to bypassPermissions because the session was not launched with --dangerously-skip-permissions"}})
			return
		}
		modeMu.Lock()
		mode, _ = req["mode"].(string)
		modeMu.Unlock()
		ok(map[string]any{})
	case "set_model":
		ok(map[string]any{})
	default:
		send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": id, "error": "unknown"}})
	}
}

// ask sends can_use_tool and waits for the answer.
func ask(tool string, input map[string]any, suggestions []any) map[string]any {
	if !stdioPrompts {
		send(map[string]any{"type": "system", "subtype": "permission_denied", "tool_name": tool, "tool_use_id": "toolu_" + tool,
			"message": "Claude requested permissions to use " + tool + ", but you haven't granted it yet."})
		return map[string]any{"behavior": "deny", "message": "you haven't granted it yet"}
	}
	wait.Lock()
	nextReq++
	id := fmt.Sprintf("cli-%d", nextReq)
	ch := make(chan map[string]any, 1)
	waiting[id] = ch
	wait.Unlock()
	send(map[string]any{"type": "control_request", "request_id": id, "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": tool, "input": input, "permission_suggestions": suggestions, "tool_use_id": "toolu_" + tool}})
	r := <-ch
	resp, _ := r["response"].(map[string]any)
	return resp
}

func say(text string) {
	send(map[string]any{"type": "assistant", "session_id": session, "parent_tool_use_id": nil,
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
}

func toolUse(id, name string, input map[string]any) {
	send(map[string]any{"type": "assistant", "session_id": session, "parent_tool_use_id": nil,
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}})
}

func toolResult(id, text string, isError bool) {
	send(map[string]any{"type": "user", "session_id": session, "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": text, "is_error": isError}}}})
}

func result(subtype string, isError bool, text string) {
	busyMu.Lock()
	busy = false
	busyMu.Unlock()
	// Usage as the real 2.1.332 gives it: the turn's model calls, the last
	// the context it ended with, and each model's context window.
	send(map[string]any{"type": "result", "subtype": subtype, "is_error": isError, "result": text, "duration_ms": 1234,
		"total_cost_usd": 0.0123, "session_id": session,
		"usage": map[string]any{"iterations": []any{
			map[string]any{"input_tokens": 10, "cache_read_input_tokens": 1000, "cache_creation_input_tokens": 0},
			map[string]any{"input_tokens": 2, "cache_read_input_tokens": 30000, "cache_creation_input_tokens": 9998},
		}},
		"modelUsage": map[string]any{"opus": map[string]any{"contextWindow": 200000}}})
}

func stream(index int, kind string, pieces ...string) {
	send(map[string]any{"type": "stream_event", "session_id": session, "event": map[string]any{"type": "message_start"}})
	send(map[string]any{"type": "stream_event", "session_id": session, "event": map[string]any{"type": "content_block_start", "index": index, "content_block": map[string]any{"type": kind}}})
	for _, p := range pieces {
		send(map[string]any{"type": "stream_event", "session_id": session, "event": map[string]any{"type": "content_block_delta", "index": index,
			"delta": map[string]any{"type": "text_delta", "text": p}}})
		time.Sleep(5 * time.Millisecond)
	}
}

func turn(text string) {
	modeMu.Lock()
	m := mode
	modeMu.Unlock()
	// apiKeySource as Claude Code says it: "none" signed in to a plan,
	// the key's source (ANTHROPIC_API_KEY…) on an API key.
	src := os.Getenv("CLAUDEFAKE_KEY_SOURCE")
	if src == "" {
		src = "ANTHROPIC_API_KEY"
	}
	send(map[string]any{"type": "system", "subtype": "init", "session_id": session, "model": "opus", "permissionMode": m, "apiKeySource": src})
	word, rest, _ := strings.Cut(text, " ")
	switch word {
	case "hello":
		stream(0, "text", "Hel", "lo")
		say("Hello")
		result("success", false, "Hello")
	case "bash":
		b := fmt.Sprintf("toolu_b%d", edits.Add(1))
		toolUse(b, "Bash", map[string]any{"command": "go test ./..."})
		r := ask("Bash", map[string]any{"command": "go test ./..."}, []any{map[string]any{"type": "addRules", "behavior": "allow",
			"destination": "localSettings", "rules": []any{map[string]any{"toolName": "Bash", "ruleContent": "go test:*"}}}})
		if r["behavior"] == "allow" {
			toolResult(b, "ok\tall passed", false)
			_, always := r["updatedPermissions"]
			say(fmt.Sprintf("ran it (always=%v)", always))
		} else {
			toolResult(b, fmt.Sprint(r["message"]), true)
			say("denied: " + fmt.Sprint(r["message"]))
		}
		result("success", false, "")
	case "ask":
		r := ask("AskUserQuestion", map[string]any{"questions": []any{
			map[string]any{"question": "Which colour?", "header": "Colour", "multiSelect": false,
				"options": []any{map[string]any{"label": "Red", "description": "warm"}, map[string]any{"label": "Blue", "description": "cool"}}},
			map[string]any{"question": "Which sizes?", "header": "Size", "multiSelect": true,
				"options": []any{map[string]any{"label": "S"}, map[string]any{"label": "M"}}},
		}}, nil)
		b, _ := json.Marshal(r["updatedInput"])
		say(fmt.Sprintf("%v %s", r["behavior"], b))
		result("success", false, "")
	case "plan":
		r := ask("ExitPlanMode", map[string]any{"plan": "# Plan\n\n1. Write the test\n2. Fix it"}, nil)
		say(fmt.Sprintf("plan %v %v", r["behavior"], r["message"]))
		result("success", false, "")
	case "agents":
		// A Task subagent: its own messages carry its usage, and its
		// result Claude Code's total.
		toolUse("toolu_task1", "Task", map[string]any{"description": "Audit auth", "prompt": "look"})
		send(map[string]any{"type": "assistant", "session_id": session, "parent_tool_use_id": "toolu_task1",
			"message": map[string]any{"role": "assistant", "usage": map[string]any{"input_tokens": 2, "cache_read_input_tokens": 9000, "cache_creation_input_tokens": 900, "output_tokens": 98},
				"content": []any{map[string]any{"type": "tool_use", "id": "toolu_sub_read", "name": "Read", "input": map[string]any{"file_path": "auth.go"}}}}})
		toolResult("toolu_sub_read", "package auth", false)
		send(map[string]any{"type": "user", "session_id": session, "parent_tool_use_id": nil,
			"tool_use_result": map[string]any{"totalTokens": 23126, "totalDurationMs": 10211},
			"message":         map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_task1", "content": "Found time.Sleep in retry.go:41"}}}})
		say("audited")
		result("success", false, "")
	case "edit":
		// Ids of their own each time, as Claude Code's are: the same id
		// twice would be one item updated, drawn where it first was.
		n := edits.Add(1)
		e, td := fmt.Sprintf("toolu_e%d", n), fmt.Sprintf("toolu_t%d", n)
		toolUse(e, "Edit", map[string]any{"file_path": "a.go", "old_string": "x := 1\n", "new_string": "x := 2\ny := 3\n"})
		toolResult(e, "edited", false)
		toolUse(td, "TodoWrite", map[string]any{"todos": []any{
			map[string]any{"content": "Write the test", "status": "completed"},
			map[string]any{"content": "Fix it", "status": "in_progress"}}})
		toolResult(td, "ok", false)
		say("edited")
		result("success", false, "")
	case "slow":
		stream(0, "text", "work", "ing")
		for {
			select {
			case <-interrupted:
				result("error_during_execution", true, "")
				return
			case s := <-steered:
				echo(s.text, s.uuid)
				say("heard: " + s.text)
				result("success", false, "")
				return
			}
		}
	case "list":
		stream(0, "text", "1. one", "\n2. two")
		time.Sleep(300 * time.Millisecond)
		say("1. one\n2. two")
		result("success", false, "")
		// What came meanwhile was not heard; each is a turn of its own now.
		for {
			select {
			case s := <-steered:
				busyMu.Lock()
				busy = true
				busyMu.Unlock()
				echo(s.text, s.uuid)
				turn(s.text)
			default:
				return
			}
		}
	case "exit":
		stream(0, "text", "about to")
		fmt.Fprintln(os.Stderr, "boom: the fake fell over")
		os.Exit(3)
	case "/clear":
		// As Claude Code's /clear: a new session, nothing remembered.
		session = fmt.Sprintf("cleared-%d", edits.Add(1))
		send(map[string]any{"type": "system", "subtype": "init", "session_id": session, "model": "opus", "permissionMode": m, "apiKeySource": src})
		result("success", false, "")
	case "fail":
		result("error_max_turns", true, "too many turns")
	default:
		_ = rest
		say("you said: " + text)
		result("success", false, "")
	}
}

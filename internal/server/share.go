package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sessions"
)

// ---- session.search ----

func (s *Server) searchSessions(p proto.SessionSearchParams) (proto.SessionList, *proto.Error) {
	if strings.TrimSpace(p.Query) == "" {
		return proto.SessionList{}, proto.Errorf(proto.ErrBadRequest, "session.search needs a query")
	}
	dirs, _, perr := s.sessionDirs("session.search", p.ProjectID, p.Dir)
	if perr != nil {
		return proto.SessionList{}, perr
	}
	list, perr := s.listSessions(proto.SessionListParams{ProjectID: p.ProjectID, Dir: p.Dir, Limit: 1000})
	if perr != nil {
		return proto.SessionList{}, perr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	env := s.sessionEnv()
	hits := sessions.Match(ctx, env, sessions.List(env, dirs, 1000), p.Query)
	limit := p.Limit
	if limit <= 0 {
		limit = 100
	}
	out := proto.SessionList{Sessions: []proto.SessionInfo{}}
	for _, si := range list.Sessions {
		snip, ok := hits[si.Agent+"|"+si.ID]
		if !ok || si.ID == "" {
			continue
		}
		si.Snippet = snip
		out.Sessions = append(out.Sessions, si)
		if len(out.Sessions) == limit {
			break
		}
	}
	return out, nil
}

// ---- session.share ----

// handoffDir is where shared conversations are written, inside the
// session's checkout so every agent may read them.
const handoffDir = ".conch/handoff"

func (s *Server) shareSession(p proto.SessionShareParams) (proto.SessionShareResult, *proto.Error) {
	var res proto.SessionShareResult
	switch {
	case p.ID == "":
		return res, proto.Errorf(proto.ErrBadRequest, "this run has no saved conversation to share")
	case p.To == "" && p.PaneID == "":
		return res, proto.Errorf(proto.ErrBadRequest, "session.share needs an agent to start or a pane to send to")
	case p.To != "" && p.PaneID != "":
		return res, proto.Errorf(proto.ErrBadRequest, "session.share takes an agent to start or a pane, not both")
	}
	if st, err := os.Stat(p.Dir); err != nil || !st.IsDir() {
		return res, proto.Errorf(proto.ErrBadRequest, "%s no longer exists (a removed worktree?)", p.Dir)
	}

	// Check the receiving end before writing anything.
	var target *entry
	if p.PaneID != "" {
		s.mu.Lock()
		target = s.panes[p.PaneID]
		s.mu.Unlock()
		if target == nil {
			return res, proto.Errorf(proto.ErrNotFound, "no pane %s", p.PaneID)
		}
		info := target.info()
		if info.State != proto.PaneRunning {
			return res, proto.Errorf(proto.ErrBadRequest, "pane %s has exited", p.PaneID)
		}
		if info.Agent == nil {
			return res, proto.Errorf(proto.ErrBadRequest, "pane %s isn't running an agent; typing the prompt into a shell would run it", p.PaneID)
		}
	} else if ad, ok := s.registry().Get(p.To); !ok {
		return res, proto.Errorf(proto.ErrBadRequest, "conch can't launch %q", p.To)
	} else if p, ok := ad.(interface{ CanPrompt() bool }); ok && !p.CanPrompt() {
		// A handoff is a first message: the new agent is started with a
		// prompt pointing at the conversation. An agent conch only runs
		// may have no way to be given one — several agents' prompt flags
		// answer and exit — so this is refused rather than started with
		// the document silently dropped.
		return res, proto.Errorf(proto.ErrBadRequest,
			"%s cannot be given a first message, so a conversation cannot be handed to it; "+
				"start it yourself and open the document", ad.Label())
	}

	var path string
	if p.Doc != "" {
		// Exported on another machine: there is no session here to read.
		if len(p.Doc) > maxSharedDoc {
			return res, proto.Errorf(proto.ErrBadRequest, "the conversation is too long to share (%d KiB)", len(p.Doc)>>10)
		}
		name := p.Name
		if name == "" {
			name = p.Agent + "-" + p.ID + ".md"
		}
		var err error
		if path, err = writeHandoffFile(p.Dir, safeName(name), p.Doc); err != nil {
			return res, proto.Errorf(proto.ErrInternal, "write the conversation: %v", err)
		}
	} else {
		found, doc, perr := s.handoffDoc(p.Agent, p.ID, p.Dir)
		if perr != nil {
			return res, perr
		}
		var err error
		if path, err = writeHandoff(p.Dir, found, doc); err != nil {
			return res, proto.Errorf(proto.ErrInternal, "write the conversation: %v", err)
		}
	}
	res.Path = path

	if target != nil {
		ref := path
		if rel, err := filepath.Rel(target.dir, path); err == nil && !strings.HasPrefix(rel, "..") {
			ref = rel
		}
		if perr := s.submitPrompt(target, handoffPrompt(p.Agent, p.From, ref)); perr != nil {
			return res, perr
		}
		res.Pane = target.info()
		log.Printf("shared %s session %s with pane %s (%s)", p.Agent, p.ID, p.PaneID, path)
		return res, nil
	}
	info, perr := s.create(proto.PaneCreateParams{Agent: p.To, Prompt: handoffPrompt(p.Agent, p.From, filepath.Join(handoffDir, filepath.Base(path))),
		Cwd: p.Dir, Cols: p.Cols, Rows: p.Rows, Name: paneName(p.PaneName)})
	if perr != nil {
		return res, perr
	}
	res.Pane = info
	log.Printf("shared %s session %s with %s in pane %s (%s)", p.Agent, p.ID, p.To, info.ID, path)
	return res, nil
}

// paneName is what to call the pane a conversation is handed to: the name
// it came from, kept to a length a tree row can show, and nothing when
// there was none — then conch's own default, the agent's name, stands.
// The agent replaces it with its own title as soon as it has one.
func paneName(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\n", " "))
	if r := []rune(name); len(r) > 60 {
		name = strings.TrimSpace(string(r[:60]))
	}
	return name
}

// maxSharedDoc bounds a handoff document sent from another machine; the
// ones conch renders stay far below it.
const maxSharedDoc = 2 << 20

// handoffDoc finds a saved session in dir and renders its conversation.
func (s *Server) handoffDoc(agent, id, dir string) (sessions.Session, string, *proto.Error) {
	env := s.sessionEnv()
	for _, f := range sessions.List(env, []string{dir}, 0) {
		if f.Agent != agent || f.ID != id {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		conv, err := sessions.ReadConversation(ctx, env, f)
		if err != nil {
			return f, "", proto.Errorf(proto.ErrBadRequest, "%v", err)
		}
		if !conv.HasMessages() {
			return f, "", proto.Errorf(proto.ErrBadRequest, "the %s session has no messages to share", sessions.AgentName(agent))
		}
		return f, sessions.Handoff(conv), nil
	}
	return sessions.Session{}, "", proto.Errorf(proto.ErrNotFound, "no %s session %s in %s", agent, id, dir)
}

// ---- session.export ----

// exportSession renders a conversation for session.share on another
// machine, which has no access to this one's session files.
func (s *Server) exportSession(p proto.SessionRef) (proto.SessionExport, *proto.Error) {
	if p.ID == "" {
		return proto.SessionExport{}, proto.Errorf(proto.ErrBadRequest, "this run has no saved conversation to share")
	}
	found, doc, perr := s.handoffDoc(p.Agent, p.ID, p.Dir)
	if perr != nil {
		return proto.SessionExport{}, perr
	}
	return proto.SessionExport{Name: handoffName(found), Doc: doc}, nil
}

// submitDelay separates a pasted message from the Enter that submits it:
// agents take an Enter inside a paste as a newline.
const submitDelay = 150 * time.Millisecond

// submitPrompt pastes text into an agent's input and submits it, as
// agent.prompt does: never into a question the agent is asking.
func (s *Server) submitPrompt(e *entry, text string) *proto.Error {
	if ok, _, perr := s.hold(e, held{prompt: text}); ok {
		return perr
	}
	if perr := s.pasteUnlessAsked(e, text, false); perr != nil {
		return perr
	}
	time.Sleep(submitDelay)
	return s.enterUnlessAsked(e)
}

// pasteUnlessAsked types text into the pane unless its agent is waiting
// on a question — a permission menu, a choice — where the Enter that
// follows would pick whatever is highlighted, often "Yes". Held across
// the check and the paste, as agent.prompt holds it, so no evaluation
// moves the state in between; a shell (no agent) has nothing to ask. And
// unless shell is set, only into an agent: the caller decided by the last
// tick, and an agent that has exited since leaves a shell that would run
// the message as a command.
func (s *Server) pasteUnlessAsked(e *entry, text string, shell bool) *proto.Error {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	s.evaluate(e, func(*detect.Tracker) {})
	info := e.info()
	if info.Agent != nil && info.Agent.State == proto.AgentBlocked {
		return blockedErr(info, "nothing was typed")
	}
	if info.Agent == nil && !shell {
		return proto.Errorf(proto.ErrBadRequest, "pane %s is not running an agent any more; nothing was typed", info.ID)
	}
	if err := e.p.SendText(text, true); err != nil {
		return proto.Errorf(proto.ErrBadRequest, "%v", err)
	}
	return nil
}

// enterUnlessAsked submits what was pasted, unless a question came up
// in the moment since: the message then stays in the agent's input rather
// than answer something nobody read.
func (s *Server) enterUnlessAsked(e *entry) *proto.Error {
	s.observe(e)
	if now := e.info(); now.Agent != nil && now.Agent.State == proto.AgentBlocked {
		return blockedErr(now, "the message was typed but not sent")
	}
	if err := e.p.SendKeys([]string{"enter"}); err != nil {
		return proto.Errorf(proto.ErrBadRequest, "%v", err)
	}
	s.userInput(e)
	return nil
}

// ---- agent.broadcast ----

func (s *Server) broadcastMessage(p proto.AgentBroadcastParams) (proto.AgentBroadcastResult, *proto.Error) {
	res := proto.AgentBroadcastResult{Results: []proto.BroadcastOutcome{}}
	if strings.TrimSpace(p.Text) == "" {
		return res, proto.Errorf(proto.ErrBadRequest, "agent.broadcast needs a message")
	}
	if len(p.IDs) == 0 {
		return res, proto.Errorf(proto.ErrBadRequest, "agent.broadcast needs panes to send to")
	}
	text := strings.TrimSpace(p.Text)
	seen := map[string]bool{}
	sent := 0
	// Pasted everywhere first and submitted after one wait, so a dozen
	// panes cost one submitDelay rather than twelve.
	typed := map[int]*entry{}
	for _, id := range p.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		out := proto.BroadcastOutcome{ID: id}
		s.mu.Lock()
		e := s.panes[id]
		s.mu.Unlock()
		switch info := entryInfo(e); {
		case e == nil:
			out.Error = "no such pane"
		case info.State != proto.PaneRunning:
			out.Error = "exited"
		case info.Agent == nil && !p.Shells:
			out.Error = "not running an agent"
		default:
			// A parked agent is woken, with the message waiting for it
			// (park.go).
			if ok, _, perr := s.hold(e, held{prompt: text}); ok {
				if perr != nil {
					out.Error = perr.Message
				} else {
					out.Sent = true
					sent++
				}
			} else if perr := s.pasteUnlessAsked(e, text, p.Shells); perr != nil {
				out.Error = perr.Message
			} else {
				typed[len(res.Results)] = e
			}
		}
		res.Results = append(res.Results, out)
	}
	if len(typed) > 0 {
		time.Sleep(submitDelay)
	}
	for i, e := range typed {
		if perr := s.enterUnlessAsked(e); perr != nil {
			res.Results[i].Error = perr.Message
			continue
		}
		res.Results[i].Sent = true
		sent++
	}
	log.Printf("broadcast to %d of %d pane(s)", sent, len(res.Results))
	return res, nil
}

func entryInfo(e *entry) proto.PaneInfo {
	if e == nil {
		return proto.PaneInfo{}
	}
	return e.info()
}

// handoffPrompt asks an agent to pick up a shared conversation. A
// conversation from another machine says so: its paths and files may not
// match this checkout.
func handoffPrompt(from, machine, path string) string {
	where := ""
	if machine != "" {
		where = " on " + machine
	}
	return fmt.Sprintf("Continue the work from an earlier %s session%s. Its conversation is saved in %s. "+
		"Read that file first, then briefly summarise what was done and what remains before changing anything.",
		sessions.AgentName(from), where, path)
}

// writeHandoff saves a handoff document in dir and keeps .conch out of git.
func writeHandoff(dir string, s sessions.Session, doc string) (string, error) {
	return writeHandoffFile(dir, handoffName(s), doc)
}

// handoffName is the file a session's conversation is written to.
func handoffName(s sessions.Session) string { return s.Agent + "-" + safeName(s.ID) + ".md" }

// writeHandoffFile saves doc as name in dir's handoff folder and keeps
// .conch out of git.
func writeHandoffFile(dir, name, doc string) (string, error) {
	folder := filepath.Join(dir, handoffDir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	// A conversation is private: keep it from other users on a shared
	// machine, including a folder an older build made readable.
	if err := os.Chmod(folder, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(folder, name)
	tmp := path + ".tmp"
	// WriteFile keeps the mode of a file that is already there, such as one
	// left by an interrupted write.
	os.Remove(tmp)
	if err := os.WriteFile(tmp, []byte(doc), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := excludeFromGit(dir, ".conch/"); err != nil {
		log.Printf("handoff: keeping .conch out of git in %s: %v", dir, err)
	}
	return path, nil
}

// safeName keeps an ID usable as a file name.
func safeName(id string) string {
	b := []byte(id)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			b[i] = '_'
		}
	}
	if len(b) == 0 || string(b) == "." || string(b) == ".." {
		return "session"
	}
	return string(b)
}

// excludeFromGit adds pattern to the repository's local exclude file
// (.git/info/exclude, never committed) when dir is in a git checkout.
func excludeFromGit(dir, pattern string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--git-path", "info/exclude")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil // not a git checkout
		}
		return err
	}
	path := strings.TrimSpace(string(out))
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == pattern {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		pattern = "\n" + pattern
	}
	_, err = f.WriteString(pattern + "\n")
	return err
}

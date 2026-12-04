package server

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Amitgb14/conch/internal/chat"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sessions"
)

// Checkpoints, rewind and fork for Chat sessions (#428). Before each turn
// the worktree is saved as a commit under refs/conch/checkpoints/ —
// internal/chat says how, without touching the person's index, worktree
// or branch. A turn's line names its checkpoint, and from it:
//
//   - chat.restore puts the files back as they were before the turn, what
//     is there now saved under refs/conch/stash/ first;
//   - chat.rewind takes the conversation back to before the turn, where
//     the agent can (Codex), and the files with it when asked — refused,
//     with nothing touched, where it cannot;
//   - chat.fork starts a new Chat session on a new worktree branch, its
//     files as the turn left them and its conversation through that turn:
//     Codex forks its thread there; Claude Code's conversation is copied
//     whole under a new id, so it forks from its latest turn only.
//
// Checkpoints are kept 14 days, and dropped with their session's pane.

// checkpointKeep is how long a checkpoint is kept.
const checkpointKeep = 14 * 24 * time.Hour

// checkpointsOn says [chat] in config.toml leaves checkpoints on.
func checkpointsOn() bool {
	cfg, err := config.Load()
	return err != nil || !cfg.Chat.NoCheckpoints
}

// checkpointLocked saves the worktree before turn, for the turn's line to
// name. It is quick — git through an index of its own — and a worktree
// that is not a repository simply has none.
func (r *chatRoom) checkpointLocked(turn int) {
	if r.cwd == "" || r.key == "" || !checkpointsOn() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ref := chat.CheckpointRef(r.key, turn)
	if _, err := chat.Snapshot(ctx, r.cwd, ref, fmt.Sprintf("conch: before turn %d of %s", turn, r.key)); err != nil {
		log.Printf("chat %s: no checkpoint before turn %d: %v", r.pane, turn, err)
		return
	}
	if turn == 1 {
		chat.Prune(ctx, r.cwd, "refs/conch/", checkpointKeep)
	}
}

// markCheckpointLocked names a turn's checkpoint on its line.
func (r *chatRoom) markCheckpointLocked(it *proto.ChatItem) {
	if it.Kind != proto.ChatKindTurn || it.End == nil || it.End.Checkpoint != "" || r.cwd == "" || r.key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ref := chat.CheckpointRef(r.key, it.Turn)
	if chat.Resolve(ctx, r.cwd, ref) != "" {
		e := *it.End
		e.Checkpoint = ref
		it.End = &e
	}
}

// checkpointRefLocked is the ref of the files before turn: the one its line
// names — kept under the agent the turn began with, should the chat have
// switched since — else the one this chat's key gives.
func (r *chatRoom) checkpointRefLocked(turn int) string {
	if end, ok := r.turnEndLocked(turn); ok && end.End.Checkpoint != "" {
		return end.End.Checkpoint
	}
	return chat.CheckpointRef(r.key, turn)
}

// turnEnd is turn's line in the journal, if it has one.
func (r *chatRoom) turnEndLocked(turn int) (proto.ChatItem, bool) {
	if r.j == nil {
		return proto.ChatItem{}, false
	}
	items, _ := r.j.Since("", 0)
	for _, it := range items {
		if it.Kind == proto.ChatKindTurn && it.Turn == turn && it.End != nil {
			return it, true
		}
	}
	return proto.ChatItem{}, false
}

// restoreLocked puts the files back to turn's checkpoint, saving what is
// there first.
func (r *chatRoom) restoreLocked(turn int) (string, *proto.Error) {
	if r.cwd == "" || r.key == "" {
		return "", proto.Errorf(proto.ErrBadRequest, "this chat has no worktree to restore")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sha := chat.Resolve(ctx, r.cwd, r.checkpointRefLocked(turn))
	if sha == "" {
		return "", proto.Errorf(proto.ErrNotFound, "there is no checkpoint from before turn %d: checkpoints are kept 14 days, and only where the chat's folder is a git repository", turn)
	}
	stash := chat.StashRef(r.key, time.Now())
	if _, err := chat.Snapshot(ctx, r.cwd, stash, "conch: before restoring turn "+strconv.Itoa(turn)); err != nil {
		return "", proto.Errorf(proto.ErrInternal, "what is in the worktree was not saved, so nothing was restored: %v", err)
	}
	if err := chat.Restore(ctx, r.cwd, sha); err != nil {
		return "", proto.Errorf(proto.ErrInternal, "restoring: %v (what was there is saved at %s)", err, stash)
	}
	return stash, nil
}

func (s *Server) chatRestore(p proto.ChatTurnParams) (proto.ChatRestoreResult, *proto.Error) {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatRestoreResult{}, perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busyLocked() {
		return proto.ChatRestoreResult{}, proto.Errorf(proto.ErrAgentBlocked, "the agent is working: stop it first, or its edits land on the restored files")
	}
	stash, perr := r.restoreLocked(p.Turn)
	if perr != nil {
		return proto.ChatRestoreResult{}, perr
	}
	return proto.ChatRestoreResult{Stash: stash}, nil
}

// chatRewind takes the conversation back to before turn: refused before
// anything is touched where the agent cannot, or does not name the turn.
func (s *Server) chatRewind(p proto.ChatTurnParams) (proto.ChatRestoreResult, *proto.Error) {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatRestoreResult{}, perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.state.Caps.Rewind {
		why := r.state.Caps.Why["rewind"]
		if why == "" {
			why = "this agent cannot rewind its conversation"
		}
		return proto.ChatRestoreResult{}, proto.Errorf(proto.ErrBadRequest, "%s", why)
	}
	if r.busyLocked() {
		return proto.ChatRestoreResult{}, proto.Errorf(proto.ErrAgentBlocked, "the agent is working: stop it first")
	}
	end, ok := r.turnEndLocked(p.Turn)
	if !ok || end.End.Ref == "" {
		return proto.ChatRestoreResult{}, proto.Errorf(proto.ErrBadRequest, "the agent did not name turn %d, so it cannot be rewound to: only turns of this chat can be", p.Turn)
	}
	if r.host == nil {
		return proto.ChatRestoreResult{}, proto.Errorf(proto.ErrBadRequest, "the chat's host is not connected")
	}
	var res proto.ChatRestoreResult
	if p.Files {
		stash, perr := r.restoreLocked(p.Turn)
		if perr != nil {
			return res, perr
		}
		res.Stash = stash
	}
	r.commandLocked(proto.ChatHostCommand{Op: proto.ChatCmdRewind, Item: end.End.Ref})
	// What came from the turn on stays in the history, dimmed.
	items, _ := r.j.Since("", 0)
	var changed []proto.ChatItem
	for _, it := range items {
		if it.Turn >= p.Turn && it.Meta["rewound"] == "" {
			m := map[string]string{"rewound": "true"}
			for k, v := range it.Meta {
				m[k] = v
			}
			it.Meta = m
			if stored, err := r.j.Put(it); err == nil {
				changed = append(changed, stored)
			}
		}
	}
	r.broadcastLocked(changed, false, false)
	return res, nil
}

// chatFork starts a new Chat session from turn: its files as the turn left
// them on a new worktree branch, its conversation through the turn.
func (s *Server) chatFork(p proto.ChatTurnParams) (proto.PaneInfo, *proto.Error) {
	e, perr := s.get(p.ID)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	r.mu.Lock()
	st, key, cwd := r.state, r.key, r.cwd
	latest := r.state.Turn
	after := r.checkpointRefLocked(p.Turn + 1)
	var forkAt string
	if end, ok := r.turnEndLocked(p.Turn); ok {
		forkAt = end.End.Ref
	}
	busy := r.busyLocked()
	r.mu.Unlock()
	switch {
	case !st.Caps.Fork:
		why := st.Caps.Why["fork"]
		if why == "" {
			why = "this agent cannot fork its conversation"
		}
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "%s", why)
	case st.Caps.ForkLatest && p.Turn != latest:
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "%s", st.Caps.Why["fork_latest"])
	case busy && p.Turn == latest:
		return proto.PaneInfo{}, proto.Errorf(proto.ErrAgentBlocked, "the agent is still working on that turn: fork when it is done")
	case !st.Caps.ForkLatest && forkAt == "":
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "the agent did not name turn %d, so it cannot be forked from", p.Turn)
	case st.Session == "" || cwd == "":
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "the chat has no conversation to fork yet")
	}
	proj := e.project
	if proj == nil {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "a fork goes on a branch of its own, and %s is in no project", p.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// The files as the turn left them: the next turn's checkpoint, or the
	// worktree as it is after the newest.
	files := chat.Resolve(ctx, cwd, after)
	if p.Turn >= latest || files == "" {
		if p.Turn < latest {
			return proto.PaneInfo{}, proto.Errorf(proto.ErrNotFound, "there is no checkpoint of the files after turn %d", p.Turn)
		}
		sha, err := chat.Snapshot(ctx, cwd, chat.StashRef(key+"-fork", time.Now()), "conch: forked")
		if err != nil {
			return proto.PaneInfo{}, proto.Errorf(proto.ErrInternal, "the files were not saved for the fork: %v", err)
		}
		files = sha
	}
	head := chat.Resolve(ctx, cwd, "HEAD")
	// Asked of git: the pane's own record of its branch may not be read yet.
	branch := chat.Branch(ctx, cwd)
	if branch == "" {
		branch = "chat"
	}
	name := ""
	for i := 1; i < 100; i++ {
		n := fmt.Sprintf("%s-fork-%d", branch, i)
		if _, taken := proj.branchWorktree(n); !taken && chat.Resolve(ctx, cwd, "refs/heads/"+n) == "" {
			name = n
			break
		}
	}
	if name == "" {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "no free branch name for the fork")
	}
	path, _, perr := s.projects.addWorktree(proj, name, head)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	if err := chat.Restore(ctx, path, files); err != nil {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrInternal, "the fork's files: %v", err)
	}
	cp := proto.PaneCreateParams{Agent: st.Agent, Chat: true, Cwd: path, ChatPermission: st.Permission, Name: e.info().Name + " · fork"}
	seed := forkSeed{from: chat.Path(s.chats.dir, key), turn: p.Turn}
	switch st.Backend {
	case "claude":
		id, err := s.copyClaudeSession(e, st.Session, path)
		if err != nil {
			return proto.PaneInfo{}, proto.Errorf(proto.ErrInternal, "the conversation was not copied for the fork: %v", err)
		}
		cp.ChatResume = id
	default:
		cp.ChatResume, cp.ChatFork, cp.ChatForkAt = st.Session, true, forkAt
	}
	info, perr := s.create(cp)
	if perr == nil {
		s.chats.mu.Lock()
		s.chats.seeds[info.ID] = seed
		s.chats.mu.Unlock()
	}
	return info, perr
}

// forkSeed is what a fork's chat starts with: the journal it was forked
// from, through turn. A switch to another agent seeds the same way, with
// every turn, the agent that said each answer, and a note saying so.
type forkSeed struct {
	from string
	turn int
	// agent stamps the answers carried over with who gave them.
	agent string
	// note is put after them: where the conversation changed hands.
	note *proto.ChatItem
	// sameTree is a switch's: the same pane and worktree, so the turns
	// carried keep their checkpoints, which are still there to read.
	sameTree bool
}

// plant writes pane's fork seed — the items of the chat it came from
// through its turn, less what was rewound — into its new journal, once.
// False when pane is no fork.
func (h *chatHub) plant(pane string, j *chat.Journal) bool {
	h.mu.Lock()
	seed, ok := h.seeds[pane]
	delete(h.seeds, pane)
	h.mu.Unlock()
	if !ok {
		return false
	}
	src, err := chat.Open(seed.from)
	if err != nil {
		return true
	}
	defer src.Close()
	items, _ := src.Since("", 0)
	for _, it := range items {
		if it.Turn > seed.turn || it.Meta["rewound"] != "" || it.Partial {
			continue
		}
		it.Ver = 0
		if seed.agent != "" && it.Kind == proto.ChatKindAssistant && it.Meta["agent"] == "" {
			m := map[string]string{"agent": seed.agent}
			for k, v := range it.Meta {
				m[k] = v
			}
			it.Meta = m
		}
		if it.End != nil && it.End.Checkpoint != "" && !seed.sameTree {
			// That checkpoint is the other chat's: this one cannot
			// restore or fork from it, so its line does not say it has one.
			e := *it.End
			e.Checkpoint = ""
			it.End = &e
		}
		if _, err := j.Put(it); err != nil {
			return true
		}
	}
	if seed.note != nil {
		n := *seed.note
		n.Turn = j.Turn()
		_, _ = j.Put(n)
	}
	return true
}

// copyClaudeSession copies a Claude Code conversation under a new id into
// the project folder Claude Code keeps for dir, so resuming it there is a
// fork: what was said, carried on separately.
func (s *Server) copyClaudeSession(e *entry, id, dir string) (string, error) {
	env := s.sessionEnv()
	f, ok := chatSession(env, "claude", id, e.info().Cwd)
	if !ok || f.Path == "" {
		return "", fmt.Errorf("Claude Code's record of %s was not found", id)
	}
	body, err := os.ReadFile(f.Path)
	if err != nil {
		return "", err
	}
	nid := chat.NewUUID()
	text := strings.ReplaceAll(string(body), `"sessionId":"`+id+`"`, `"sessionId":"`+nid+`"`)
	if old := e.info().Cwd; old != "" {
		text = strings.ReplaceAll(text, `"cwd":"`+old+`"`, `"cwd":"`+dir+`"`)
	}
	folder := sessions.ClaudeWriter{Env: env}.Folder(dir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(folder, nid+".jsonl"), []byte(text), 0o600); err != nil {
		return "", err
	}
	return nid, nil
}

// chatChanges is what a turn changed: the checkpoint before it against
// the one before the next turn, or the worktree now when there is none.
func (s *Server) chatChanges(p proto.ChatChangesParams) (proto.ChatChanges, *proto.Error) {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatChanges{}, perr
	}
	r.mu.Lock()
	cwd, key := r.cwd, r.key
	r.mu.Unlock()
	if cwd == "" || key == "" {
		return proto.ChatChanges{}, proto.Errorf(proto.ErrBadRequest, "this chat has no worktree")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r.mu.Lock()
	from, next := r.checkpointRefLocked(p.Turn), r.checkpointRefLocked(p.Turn+1)
	r.mu.Unlock()
	if chat.Resolve(ctx, cwd, from) == "" {
		return proto.ChatChanges{}, proto.Errorf(proto.ErrNotFound, "there is no checkpoint from before turn %d", p.Turn)
	}
	res := proto.ChatChanges{Turn: p.Turn, From: from, Files: []proto.FileChange{}}
	if chat.Resolve(ctx, cwd, next) != "" {
		res.To = next
	}
	if p.File != "" {
		d, err := chat.FileDiff(ctx, cwd, from, res.To, p.File)
		if err != nil {
			return proto.ChatChanges{}, proto.Errorf(proto.ErrInternal, "%v", err)
		}
		res.Diff = d
		return res, nil
	}
	files, err := chat.Changes(ctx, cwd, from, res.To)
	if err != nil {
		return proto.ChatChanges{}, proto.Errorf(proto.ErrInternal, "%v", err)
	}
	if files != nil {
		res.Files = files
	}
	return res, nil
}

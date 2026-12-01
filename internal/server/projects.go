package server

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/ghx"
	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/integration"
	"github.com/Amitgb14/conch/internal/proto"
)

const (
	// projectTick is how often projects are checked for git changes. A check
	// is only a few stat calls unless something changed.
	projectTick = time.Second
	// Uncommitted edits don't touch git metadata, so worktree status is also
	// re-read periodically: often while panes work in the project.
	statusIntervalActive = 5 * time.Second
	statusIntervalIdle   = 30 * time.Second
	gitTimeout           = 30 * time.Second
	// Pull requests come from the network, so they refresh less often.
	prIntervalActive = time.Minute
	prIntervalIdle   = 5 * time.Minute
	prRetryError     = 10 * time.Minute
	prRetryNoGitHub  = time.Hour
	maxGitRefreshes  = 2 // concurrent project refreshes
)

// projectManager tracks projects and keeps their git state fresh.
type projectManager struct {
	s    *Server
	file string // catalog of added projects

	mu       sync.Mutex
	projects map[string]*project
	order    []string

	gitSem chan struct{}

	// bg counts the git and gh work started in the background, so a
	// server that stops can wait for it: Run returned while a refresh
	// still wrote in a checkout, and a test's folders went from under it.
	bgMu     sync.Mutex
	bg       sync.WaitGroup
	bgClosed bool

	// loading is open while the catalog is read at start, so a call that
	// needs the projects can wait for them rather than find none (#199: a
	// group task a second after a restart said its group had no repo).
	// nil when nothing is being read.
	loading chan struct{}

	// previews keeps each branch's deploys for a moment (deploy.go).
	previews previewCache
}

// projectsLoadWait is how long a call waits for the catalog at start.
var projectsLoadWait = 15 * time.Second

// startLoading marks the catalog as being read; the func it returns says
// it has been, and is safe to call more than once.
func (pm *projectManager) startLoading() func() {
	ch := make(chan struct{})
	pm.mu.Lock()
	pm.loading = ch
	pm.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// waitLoaded waits up to projectsLoadWait for the catalog read at start,
// and says whether it has been read.
func (pm *projectManager) waitLoaded() bool {
	pm.mu.Lock()
	ch := pm.loading
	pm.mu.Unlock()
	if ch == nil {
		return true
	}
	t := time.NewTimer(projectsLoadWait)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	case <-pm.s.quit:
		return false
	}
}

// background runs f in a goroutine the server waits for when it stops. Once
// the server is stopping nothing new is started, and false says so — the
// caller then clears whatever flag said the work was under way, or the
// next to look waits on work that never comes.
//
// Running git is waited for, never cancelled: a git killed while it holds
// index.lock leaves the lock behind, and every git in that checkout then
// fails until somebody deletes it.
func (pm *projectManager) background(f func()) bool {
	pm.bgMu.Lock()
	defer pm.bgMu.Unlock()
	if pm.bgClosed {
		return false
	}
	pm.bg.Add(1)
	goSafe("project work", func() {
		defer pm.bg.Done()
		f()
	})
	return true
}

// settle stops background work being started and waits up to d for what
// is running. It says whether all of it finished; on false the goroutine
// waiting is left to end with the work.
func (pm *projectManager) settle(d time.Duration) bool {
	pm.bgMu.Lock()
	pm.bgClosed = true
	pm.bgMu.Unlock()
	done := make(chan struct{})
	go func() {
		pm.bg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// stopping says whether the server has been asked to stop.
func (pm *projectManager) stopping() bool {
	select {
	case <-pm.s.quit:
		return true
	default:
		return false
	}
}

type project struct {
	id   string
	root string
	// pm is the manager that made it, to ask whether it is still one of
	// its projects (registered); nil in tests that make one bare.
	pm *projectManager

	mu         sync.Mutex
	common     string // git common dir; "" for plain folders (see adoptGit)
	info       proto.ProjectInfo
	stamp      string
	lastStatus time.Time
	refreshing bool
	pending    bool // refresh requested (e.g. an agent just used a tool)
	// gen counts changes to info: each refresh applied, and each worktree
	// added or dropped by hand. A read of git that began before a change
	// is older than info and is not applied (refresh).
	gen uint64

	prs map[string]proto.PRInfo // by head branch
	// ciJobs are finished Actions runs' jobs, by run and attempt, read
	// for the CI panel: they never change, so each is asked for once.
	ciJobs     map[ciRunKey][]ghx.Job
	prStatus   string
	prAt       time.Time // last fetch
	prNext     time.Time // no fetch before this (after errors)
	prFetching bool
	prPending  bool
	// prOpen is the head branches whose pull request was open at the last
	// look that answered: a failed look leaves it as it was, so a merge
	// either side of one is still seen. baseOwed is the bases a merge is
	// owed a fetch of, until one succeeds.
	prOpen       map[string]bool
	baseOwed     map[string]bool
	baseFetching bool
	// asks are the agents asked to resolve a branch's conflict, by
	// branch (resolving.go).
	asks map[string]resolveAsk
}

type catalog struct {
	Projects []catalogEntry `json:"projects"`
}

type catalogEntry struct {
	Path  string    `json:"path"`
	Added time.Time `json:"added"`
	// LocalFiles overrides the default local file patterns when set.
	LocalFiles *[]string `json:"local_files,omitempty"`
	// Setup is the command run in each new worktree.
	Setup string `json:"setup,omitempty"`
}

func newProjectManager(s *Server, configDir string) *projectManager {
	return &projectManager{
		s:        s,
		file:     filepath.Join(configDir, "projects.json"),
		projects: map[string]*project{},
		gitSem:   make(chan struct{}, maxGitRefreshes),
	}
}

func projectID(root string) string {
	sum := sha1.Sum([]byte(root))
	return "r" + hex.EncodeToString(sum[:])[:7]
}

// load restores the catalog. Projects whose folder is gone are dropped.
func (pm *projectManager) load() {
	b, err := os.ReadFile(pm.file)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("projects: %v", err)
		}
		return
	}
	var cat catalog
	if err := json.Unmarshal(b, &cat); err != nil {
		log.Printf("projects: %s: %v", pm.file, err)
		return
	}
	for _, e := range cat.Projects {
		// Each project runs git; a server stopped while starting does not
		// read the rest only to be waited for.
		if pm.stopping() {
			return
		}
		p, err := pm.add(e.Path, false)
		if err != nil {
			log.Printf("projects: dropping %s: %v", e.Path, err)
			continue
		}
		if e.LocalFiles != nil {
			p.setLocalFiles(*e.LocalFiles, false)
		}
		p.setSetup(e.Setup)
	}
}

func (pm *projectManager) save() {
	pm.mu.Lock()
	cat := catalog{Projects: []catalogEntry{}}
	for _, id := range pm.order {
		p := pm.projects[id]
		info := p.snapshot()
		e := catalogEntry{Path: p.root, Added: time.Now(), Setup: info.Setup}
		if !info.LocalFilesDefault {
			files := append([]string{}, info.LocalFiles...)
			e.LocalFiles = &files
		}
		cat.Projects = append(cat.Projects, e)
	}
	pm.mu.Unlock()
	b, _ := json.MarshalIndent(cat, "", "  ")
	tmp := pm.file + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		log.Printf("projects: save: %v", err)
		return
	}
	if err := os.Rename(tmp, pm.file); err != nil {
		log.Printf("projects: save: %v", err)
	}
}

// add registers the project containing path: its git repository (a linked
// worktree resolves to its main repository), or the folder itself.
func (pm *projectManager) add(path string, persist bool) (*project, error) {
	if home, err := os.UserHomeDir(); err == nil && (path == "~" || strings.HasPrefix(path, "~/")) {
		path = filepath.Join(home, path[1:]) // clients may not know this machine's home
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, err
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", abs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	root, common := abs, ""
	repo, err := gitx.Discover(ctx, abs)
	switch {
	case err == nil:
		root, common = repo.Root, repo.CommonDir
	case !errors.Is(err, gitx.ErrNotRepo):
		return nil, err
	}

	id := projectID(root)
	pm.mu.Lock()
	if p, ok := pm.projects[id]; ok {
		pm.mu.Unlock()
		return p, nil
	}
	p := &project{id: id, root: root, common: common, pm: pm}
	p.info = proto.ProjectInfo{ID: id, Name: filepath.Base(root), Path: root, Git: common != "",
		LocalFiles: DefaultLocalFiles, LocalFilesDefault: true}
	pm.projects[id] = p
	pm.order = append(pm.order, id)
	pm.mu.Unlock()

	if persist {
		pm.save()
	}
	log.Printf("project %s added: %s", id, root)
	pm.s.broadcast(proto.EventProjectUpdated, p.snapshot())
	pm.request(p)
	return p, nil
}

// registered says the project is still one of its manager's — by id, so
// one removed and added again counts, though the server made it anew.
func (p *project) registered() bool {
	if p.pm == nil {
		return true
	}
	_, perr := p.pm.get(p.id)
	return perr == nil
}

// ensure adds the git repository containing dir, if any, and returns its
// project. Plain folders are only projects when added explicitly.
func (pm *projectManager) ensure(dir string) *project {
	if p := pm.containing(dir); p != nil {
		return p
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	if _, err := gitx.Discover(ctx, dir); err != nil {
		return nil
	}
	p, err := pm.add(dir, true)
	if err != nil {
		log.Printf("projects: %v", err)
		return nil
	}
	return p
}

// containing returns the project whose root or a worktree contains dir.
func (pm *projectManager) containing(dir string) *project {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	var best *project
	bestLen := -1
	for _, id := range pm.order {
		p := pm.projects[id]
		for _, root := range p.roots() {
			if within(dir, root) && len(root) > bestLen {
				best, bestLen = p, len(root)
			}
		}
	}
	return best
}

// containingReal is containing judged where dir and the roots really
// are, symlinks followed: what an access token is checked with, since
// "proj/link" pointing at ~/.ssh is inside proj only by its name.
// Both sides are resolved, as macOS's /var and /tmp are themselves
// links into /private. A path that cannot be resolved is in no project.
func (pm *projectManager) containingReal(dir string) *project {
	if dir == "" {
		return nil
	}
	real, err := landsAt(filepath.Clean(dir), 0)
	if err != nil {
		return nil
	}
	pm.mu.Lock()
	var all []*project
	for _, id := range pm.order {
		all = append(all, pm.projects[id])
	}
	pm.mu.Unlock()
	var best *project
	bestLen := -1
	for _, p := range all {
		for _, root := range p.roots() {
			if root = realPath(root); within(real, root) && len(root) > bestLen {
				best, bestLen = p, len(root)
			}
		}
	}
	return best
}

func (p *project) roots() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	roots := []string{p.root}
	for _, wt := range p.info.Worktrees {
		roots = append(roots, wt.Path)
	}
	return roots
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func (pm *projectManager) remove(id string) *proto.Error {
	pm.mu.Lock()
	gone, ok := pm.projects[id]
	if !ok {
		pm.mu.Unlock()
		return proto.Errorf(proto.ErrNotFound, "no project %q", id)
	}
	delete(pm.projects, id)
	for i, oid := range pm.order {
		if oid == id {
			pm.order = append(pm.order[:i], pm.order[i+1:]...)
			break
		}
	}
	pm.mu.Unlock()
	pm.save()
	pm.s.watcher.dropProject(id)
	if pm.s.autopilot != nil {
		pm.s.autopilot.forget(id)
	}
	pm.s.broadcast(proto.EventProjectRemoved, proto.ProjectRef{ID: id})
	if pm.s.groups != nil {
		pm.s.groups.dropProject(gone.root)
	}
	return nil
}

func (pm *projectManager) get(id string) (*project, *proto.Error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	p, ok := pm.projects[id]
	if !ok {
		return nil, proto.Errorf(proto.ErrNotFound, "no project %q", id)
	}
	return p, nil
}

func (pm *projectManager) list() []proto.ProjectInfo {
	pm.mu.Lock()
	ps := make([]*project, 0, len(pm.order))
	for _, id := range pm.order {
		ps = append(ps, pm.projects[id])
	}
	pm.mu.Unlock()
	out := make([]proto.ProjectInfo, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.snapshot())
	}
	return out
}

func (p *project) snapshot() proto.ProjectInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

// worktreeFor returns the worktree containing dir.
func (p *project) worktreeFor(dir string) (proto.WorktreeInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best proto.WorktreeInfo
	found := false
	for _, wt := range p.info.Worktrees {
		if within(dir, wt.Path) && len(wt.Path) > len(best.Path) {
			best, found = wt, true
		}
	}
	return best, found
}

// branchWorktree returns where branch is checked out, if anywhere.
// forgetWorktree drops a worktree from what the project last knew.
func (p *project) forgetWorktree(path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	kept := p.info.Worktrees[:0:0]
	for _, wt := range p.info.Worktrees {
		if wt.Path != path {
			kept = append(kept, wt)
		}
	}
	p.info.Worktrees = kept
	p.gen++
}

func (p *project) branchWorktree(branch string) (proto.WorktreeInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, wt := range p.info.Worktrees {
		if wt.Branch == branch {
			return wt, true
		}
	}
	return proto.WorktreeInfo{}, false
}

// request asks for a refresh on the next tick.
func (pm *projectManager) request(p *project) {
	p.mu.Lock()
	p.pending = true
	p.mu.Unlock()
}

// requestID asks for a refresh of the project with this id, if it is still
// one. The watcher uses it: a file changed, so git has something new to say.
func (pm *projectManager) requestID(id string) {
	pm.mu.Lock()
	p := pm.projects[id]
	pm.mu.Unlock()
	if p != nil {
		pm.request(p)
	}
}

// run refreshes projects until the server stops.
func (pm *projectManager) run() {
	t := time.NewTicker(projectTick)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			pm.mu.Lock()
			ps := make([]*project, 0, len(pm.order))
			for _, id := range pm.order {
				ps = append(ps, pm.projects[id])
			}
			pm.mu.Unlock()
			for _, p := range ps {
				pm.maybeRefresh(p)
			}
		case <-pm.s.quit:
			return
		}
	}
}

func (pm *projectManager) maybeRefresh(p *project) {
	common := pm.adoptGit(p)
	if common == "" {
		return
	}
	// Pull requests are matched to the branches git reported, so not
	// before git has reported any: a fetch racing the first refresh found
	// no branches, read no review comments, and left them for the next
	// fetch, minutes away.
	p.mu.Lock()
	loaded := !p.lastStatus.IsZero()
	p.mu.Unlock()
	if loaded {
		pm.maybeFetchPRs(p)
	}
	stamp := gitx.MetaStamp(common)
	interval := statusIntervalIdle
	if pm.s.projectHasPanes(p.id) {
		interval = statusIntervalActive
	}
	p.mu.Lock()
	due := p.pending || stamp != p.stamp || time.Since(p.lastStatus) > interval
	if !due || p.refreshing {
		p.mu.Unlock()
		return
	}
	p.refreshing, p.pending = true, false
	p.mu.Unlock()
	if !pm.background(func() { pm.refresh(p, stamp) }) {
		p.mu.Lock()
		p.refreshing = false
		p.mu.Unlock()
	}
}

// refreshNow reads p's git state now, taking its turn with the ticker's
// refreshes: one already under way is waited for rather than raced, since
// two at once let the slower, older read be the one kept.
func (pm *projectManager) refreshNow(p *project) {
	deadline := time.Now().Add(gitTimeout)
	for {
		p.mu.Lock()
		if !p.refreshing || time.Now().After(deadline) {
			p.refreshing, p.pending = true, false
			p.mu.Unlock()
			break
		}
		p.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	// Overtaken by a change made meanwhile: read again, a few times at most.
	for range 3 {
		if pm.refresh(p, gitx.MetaStamp(p.commonDir())) {
			return
		}
		p.mu.Lock()
		p.refreshing, p.pending = true, false
		p.mu.Unlock()
	}
	p.mu.Lock()
	p.refreshing = false
	p.mu.Unlock()
}

func (p *project) commonDir() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.common
}

// adoptGit returns p's git common dir, first noticing a plain folder that
// has since become a repository — added as a project, then `git init` in
// its shell. Without it the folder stayed plain until the server
// restarted, so a new task there was offered no branch or worktree. Only a
// repository whose top level is the folder itself is taken: a folder
// inside another repository is not that repository's project.
func (pm *projectManager) adoptGit(p *project) string {
	if common := p.commonDir(); common != "" {
		return common
	}
	if _, err := os.Lstat(filepath.Join(p.root, ".git")); err != nil {
		return "" // one stat a tick is all a plain folder costs
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	repo, err := gitx.Discover(ctx, p.root)
	if err != nil || repo.Root != p.root {
		return ""
	}
	p.mu.Lock()
	if p.common == "" {
		p.common, p.pending = repo.CommonDir, true
		log.Printf("project %s is now a git repository: %s", p.id, p.root)
	}
	common := p.common
	p.mu.Unlock()
	return common
}

// refresh reads p's git state and makes it what p knows, unless p changed
// while git was being read — a worktree added, or another refresh applied
// first. That read is older than what p holds: applied, it dropped a
// worktree just added, and a move that had just put a branch there was
// told it wasn't (TestMoveProjectBetweenServers, now and then). It is
// thrown away and another asked for. It says whether it applied.
func (pm *projectManager) refresh(p *project, stamp string) bool {
	p.mu.Lock()
	start := p.gen
	p.mu.Unlock()
	pm.gitSem <- struct{}{}
	info := p.load()
	<-pm.gitSem
	return pm.apply(p, info, stamp, start)
}

// apply makes info, read from git when p was at generation start, what p
// knows; see refresh.
func (pm *projectManager) apply(p *project, info proto.ProjectInfo, stamp string, start uint64) bool {
	p.mu.Lock()
	if p.gen != start {
		p.refreshing, p.pending = false, true
		p.mu.Unlock()
		return false
	}
	p.gen++
	p.applyPRs(&info)
	p.applyAsks(&info, time.Now(), true)
	old := p.info
	info.LocalFiles, info.LocalFilesDefault = old.LocalFiles, old.LocalFilesDefault
	info.Setup = old.Setup
	for i := range info.Worktrees {
		info.Worktrees[i].Port = pm.s.ports.of(info.Worktrees[i].Path)
	}
	old.Refreshed, info.Refreshed = time.Time{}, time.Now()
	changed := !reflect.DeepEqual(old, withoutTime(info))
	p.info = info
	p.stamp = stamp
	p.lastStatus = time.Now()
	p.refreshing = false
	p.mu.Unlock()

	// Worktrees come and go with tasks; the watcher follows what git just
	// reported rather than keeping a list of its own.
	paths := make([]string, 0, len(info.Worktrees))
	for _, wt := range info.Worktrees {
		paths = append(paths, wt.Path)
	}
	pm.s.watcher.syncProject(p.id, paths)

	if changed && pm.s.projectRegistered(p) {
		pm.s.broadcast(proto.EventProjectUpdated, info)
	}
	return true
}

// requestPRs asks for pull requests to be fetched on the next tick.
func (pm *projectManager) requestPRs(p *project) {
	p.mu.Lock()
	p.prPending = true
	p.prNext = time.Time{}
	p.mu.Unlock()
}

func (pm *projectManager) maybeFetchPRs(p *project) {
	interval := prIntervalIdle
	if pm.s.projectHasPanes(p.id) {
		interval = prIntervalActive
	}
	now := time.Now()
	p.mu.Lock()
	due := p.prPending || p.prAt.IsZero() || now.Sub(p.prAt) > interval
	if !due || p.prFetching || now.Before(p.prNext) {
		p.mu.Unlock()
		return
	}
	p.prFetching, p.prPending = true, false
	p.mu.Unlock()
	if !pm.background(func() { pm.fetchPRs(p) }) {
		p.mu.Lock()
		p.prFetching = false
		p.mu.Unlock()
	}
}

// movedSinceMerge says whether branch has commits since head, the commit
// its pull request merged. A merge whose head is not known, or a branch
// that is gone here, has not moved: it is as done as it was.
func movedSinceMerge(ctx context.Context, root, branch, head string) bool {
	if head == "" {
		return false
	}
	now, err := gitx.BranchHead(ctx, root, branch)
	return err == nil && now != "" && now != head
}

func (pm *projectManager) fetchPRs(p *project) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	list, err := ghx.List(ctx, p.root)

	p.mu.Lock()
	prevStatus := p.prStatus
	p.prFetching, p.prAt = false, time.Now()
	switch {
	case errors.Is(err, ghx.ErrNoGH):
		p.prStatus, p.prNext = "install gh (GitHub CLI) to see pull requests", time.Now().Add(prRetryNoGitHub)
	case err != nil && (strings.Contains(err.Error(), "known GitHub host") || strings.Contains(err.Error(), "no git remotes")):
		p.prStatus, p.prNext = "no GitHub remote", time.Now().Add(prRetryNoGitHub)
	case err != nil:
		p.prStatus, p.prNext = err.Error(), time.Now().Add(prRetryError)
	default:
		p.prStatus = ""
		p.prs = map[string]proto.PRInfo{}
		for branch, pr := range ghx.ByBranch(list) {
			p.prs[branch] = proto.PRInfo{
				Number: pr.Number, Title: pr.Title, State: pr.State, Draft: pr.Draft, URL: pr.URL,
				Review: pr.Review, Checks: pr.Checks, Passed: pr.Passed, Total: pr.Total, Head: pr.Head, Conflicting: pr.Conflicting,
				Runs: prChecks(pr.Runs),
			}
		}
	}
	merged := map[string]string{} // branch → the commit that was merged
	if err != nil {
		p.prs = nil
	} else {
		p.noteMerges(list)
		prs := make(map[string]proto.PRInfo, len(p.prs))
		for b, pr := range p.prs {
			prs[b] = pr
		}
		defer pm.s.hookPRs(p, prs) // after p.mu is let go
		for branch, pr := range p.prs {
			if pr.State == "MERGED" {
				merged[branch] = pr.Head
			}
		}
	}
	owed := len(p.baseOwed) > 0 && !p.baseFetching
	if owed {
		p.baseFetching = true
	}
	info := p.info
	info.Branches = append([]proto.BranchInfo(nil), info.Branches...)
	p.applyPRs(&info)
	changed := !reflect.DeepEqual(withoutTime(info), withoutTime(p.info))
	p.info = info
	statusChanged := p.prStatus != prevStatus
	p.mu.Unlock()

	if statusChanged && err != nil {
		log.Printf("project %s: pull requests unavailable: %v", p.id, err)
	}
	// A branch merged on GitHub, by conch or anybody else, is done with:
	// its finished reviewer goes (reviewers.go).
	// Only while the branch is still what was merged, though: one that
	// has moved on since is work again, and its reviewer has a report to
	// hand over. A branch whose pull request was merged and which an agent
	// went on committing to had each new reviewer closed seconds after it
	// finished, before anybody read it.
	if pm.s.projectRegistered(p) {
		for branch, head := range merged {
			if movedSinceMerge(ctx, p.root, branch, head) {
				continue
			}
			pm.s.closeDoneReviewers(p.id, branch, "")
		}
	}
	if changed && pm.s.projectRegistered(p) {
		pm.s.broadcast(proto.EventProjectUpdated, info)
	}
	// The threads first: an unresolved one holds a merge, and the read
	// that finds a pull request green may be the one that brings it.
	if err == nil && pm.s.projectRegistered(p) && pm.s.reviews != nil {
		branches := make([]string, 0, len(info.Branches))
		for _, br := range info.Branches {
			branches = append(branches, br.Name)
		}
		pm.s.fetchPRReviews(p, branches, ghx.ByBranch(list))
	}
	if err == nil && pm.s.projectRegistered(p) {
		pm.s.autopilotPRs(info)
	}
	if owed {
		if !pm.background(func() { pm.fetchOwedBases(p) }) {
			p.mu.Lock()
			p.baseFetching = false
			p.mu.Unlock()
		}
	}
}

// noteMerges marks the base of every pull request that was open at the
// last look and is merged now as owed a fetch. GitHub made the merge
// commit, so until somebody fetches, this checkout's origin/main is where
// it was and the commit graph cannot show the merge — the pull request
// says merged while the graph says nothing happened. Only a change seen
// here counts: pull requests merged before the server started are not
// fetched for, so a restart does not fetch every base at once. The caller
// holds p.mu.
func (p *project) noteMerges(list []ghx.PR) {
	open := map[string]bool{}
	for branch, pr := range ghx.ByBranch(list) {
		switch {
		case pr.State == "OPEN":
			open[branch] = true
		case pr.State == "MERGED" && p.prOpen[branch]:
			base := pr.Base
			if base == "" {
				base = p.info.Base
			}
			if base != "" {
				if p.baseOwed == nil {
					p.baseOwed = map[string]bool{}
				}
				p.baseOwed[base] = true
			}
		}
	}
	p.prOpen = open
}

// fetchOwedBases fetches each base a merge is owed, after the pull
// requests are said rather than before, and on a clock of its own so a
// slow fetch holds up neither the merged state nor gh. The remote is the
// base's own — the one it tracks, else the one this checkout pushes to —
// never the merged branch's, which may be a fork. A base whose fetch fails
// stays owed for the next look. One that came is broadcast again, so an
// open graph reads the history with the merge in it.
func (pm *projectManager) fetchOwedBases(p *project) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	p.mu.Lock()
	bases := make([]string, 0, len(p.baseOwed))
	for b := range p.baseOwed {
		bases = append(bases, b)
	}
	p.mu.Unlock()
	sort.Strings(bases)
	var fetched []string
	for _, base := range bases {
		if pm.stopping() {
			break // still owed: the next server fetches it
		}
		// The remote's name back means it was fetched; the base alone, or
		// nothing, means the fetch failed.
		if got := gitx.FreshBase(ctx, p.root, base, base); got != "" && got != base {
			fetched = append(fetched, base)
			log.Printf("project %s: a pull request into %s was merged; fetched %s", p.id, base, got)
		} else {
			log.Printf("project %s: a pull request into %s was merged, but fetching it failed; trying again at the next look", p.id, base)
		}
	}
	p.mu.Lock()
	for _, b := range fetched {
		delete(p.baseOwed, b)
	}
	p.baseFetching = false
	info := p.info
	p.mu.Unlock()
	if len(fetched) > 0 && pm.s.projectRegistered(p) {
		pm.s.broadcast(proto.EventProjectUpdated, info)
		pm.request(p) // ahead and behind against a base that moved
	}
}

// applyPRs attaches fetched pull requests to branches. The caller holds p.mu.
func (p *project) applyPRs(info *proto.ProjectInfo) {
	info.PRStatus = p.prStatus
	for i := range info.Branches {
		if pr, ok := p.prs[info.Branches[i].Name]; ok {
			pr := pr
			info.Branches[i].PR = &pr
		} else {
			info.Branches[i].PR = nil
		}
	}
}

func withoutTime(info proto.ProjectInfo) proto.ProjectInfo {
	info.Refreshed = time.Time{}
	return info
}

// load reads the project's git state.
func (p *project) load() proto.ProjectInfo {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	info := proto.ProjectInfo{ID: p.id, Name: filepath.Base(p.root), Path: p.root, Git: true}
	info.Base = gitx.DefaultBase(ctx, p.root)
	info.Remote = gitx.RemoteURL(ctx, p.root)

	wts, err := gitx.Worktrees(ctx, p.root)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	checkedOut := map[string]string{}
	for _, wt := range wts {
		wi := proto.WorktreeInfo{Path: wt.Path, Branch: wt.Branch, Head: wt.Head, Detached: wt.Detached, Main: wt.Main}
		if !wt.Prunable {
			// git detaches HEAD while it rebases, so the list names no
			// branch; the rebase itself still does.
			op, rebasing := gitx.Operation(ctx, wt.Path)
			wi.Operation = op
			if wt.Detached && rebasing != "" {
				wi.Branch = rebasing
				wi.Rebasing = rebasing
			}
		}
		if st, err := gitx.WorktreeStatus(ctx, wt.Path); err == nil {
			wi.Status = &proto.GitStatus{
				Staged: st.Staged, Unstaged: st.Unstaged, Untracked: st.Untracked, Conflicts: st.Conflicts,
				Files: st.Files, Added: st.Added, Deleted: st.Deleted,
			}
		}
		info.Worktrees = append(info.Worktrees, wi)
		if wi.Branch != "" {
			checkedOut[wi.Branch] = wt.Path
		}
	}

	noteOverlaps(ctx, p.root, &info)

	branches, err := gitx.Branches(ctx, p.root, info.Base)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	for _, b := range branches {
		info.Branches = append(info.Branches, proto.BranchInfo{
			Name: b.Name, Upstream: b.Upstream, Gone: b.Gone, Ahead: b.Ahead, Behind: b.Behind,
			BaseAhead: b.BaseAhead, BaseBehind: b.BaseBehind, Committed: b.Committed, Subject: b.Subject,
			Worktree: checkedOut[b.Name],
		})
	}
	return info
}

// changes lists the work on a branch: uncommitted changes when it is
// checked out, else the files it changed since the base.
func (pm *projectManager) changes(cp proto.ChangesParams) (proto.Changes, *proto.Error) {
	p, perr := pm.get(cp.ProjectID)
	if perr != nil {
		return proto.Changes{}, perr
	}
	base := p.snapshot().Base
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	out := proto.Changes{ProjectID: p.id, Branch: cp.Branch, Base: base}
	var ch gitx.Changes
	var err error
	if wt, ok := p.branchWorktree(cp.Branch); ok {
		out.Worktree = wt.Path
		out.Watched = pm.s.watcher.watching(wt.Path)
		ch, err = gitx.WorktreeChanges(ctx, wt.Path, base)
	} else {
		ch, err = gitx.BranchChanges(ctx, p.root, cp.Branch, base)
	}
	if err != nil {
		return out, proto.Errorf(proto.ErrBadRequest, "%v", err)
	}
	out.Files = make([]proto.FileChange, 0, len(ch.Files))
	for _, f := range ch.Files {
		out.Files = append(out.Files, proto.FileChange{
			Path: f.Path, OrigPath: f.OrigPath, Code: f.Code, Staged: f.Staged, Unstaged: f.Unstaged,
			Added: f.Added, Deleted: f.Deleted, Binary: f.Binary,
		})
	}
	out.Commits = make([]proto.CommitInfo, 0, len(ch.Commits))
	for _, c := range ch.Commits {
		out.Commits = append(out.Commits, proto.CommitInfo{Hash: c.Hash, Subject: c.Subject, Author: c.Author, Time: c.Time})
	}
	if cp.Committed && out.Worktree != "" {
		bc, err := gitx.BranchChanges(ctx, p.root, cp.Branch, base)
		if err != nil {
			return out, proto.Errorf(proto.ErrBadRequest, "%v", err)
		}
		out.CommittedFiles = fileChanges(bc.Files)
	}
	return out, nil
}

func fileChanges(files []gitx.FileChange) []proto.FileChange {
	out := make([]proto.FileChange, 0, len(files))
	for _, f := range files {
		out = append(out, proto.FileChange{
			Path: f.Path, OrigPath: f.OrigPath, Code: f.Code, Staged: f.Staged, Unstaged: f.Unstaged,
			Added: f.Added, Deleted: f.Deleted, Binary: f.Binary,
		})
	}
	return out
}

func (pm *projectManager) diff(dp proto.DiffParams) (proto.DiffResult, *proto.Error) {
	p, perr := pm.get(dp.ProjectID)
	if perr != nil {
		return proto.DiffResult{}, perr
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	var d string
	var err error
	if wt, ok := p.branchWorktree(dp.Branch); ok {
		d, err = gitx.Diff(ctx, wt.Path, dp.File, "")
	} else {
		d, err = gitx.Diff(ctx, p.root, dp.File, p.snapshot().Base+"..."+dp.Branch)
	}
	if err != nil {
		return proto.DiffResult{}, proto.Errorf(proto.ErrBadRequest, "%v", err)
	}
	return proto.DiffResult{Diff: d}, nil
}

// addWorktree checks branch out into <repo>.worktrees/<branch>, creating
// the branch from base if needed. A taken directory gets a numeric suffix.
func (pm *projectManager) addWorktree(p *project, branch, base string) (path string, copied []string, perr *proto.Error) {
	if !p.snapshot().Git {
		return "", nil, proto.Errorf(proto.ErrBadRequest, "%s is not a git repository, and a branch needs one: %s", p.root, notGitHint)
	}
	if wt, ok := p.branchWorktree(branch); ok {
		return "", nil, proto.Errorf(proto.ErrBadRequest, "branch %s is already checked out at %s", branch, wt.Path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	if err := gitx.ValidBranchName(ctx, p.root, branch); err != nil {
		return "", nil, proto.Errorf(proto.ErrBadRequest, "invalid branch name %q", branch)
	}
	if base == "" {
		base = p.snapshot().Base
	}
	path = gitx.WorktreeDir(p.root, branch)
	for i := 2; ; i++ {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		path = fmt.Sprintf("%s-%d", gitx.WorktreeDir(p.root, branch), i)
	}
	if err := gitx.AddWorktree(ctx, p.root, path, branch, base); err != nil {
		return "", nil, proto.Errorf(proto.ErrBadRequest, "%v", err)
	}
	log.Printf("project %s: worktree %s for %s", p.id, path, branch)
	if res, err := pm.copyLocalFiles(p, path, false); err != nil {
		log.Printf("project %s: local files: %v", p.id, err)
	} else if len(res.Copied) > 0 {
		log.Printf("project %s: copied %s into %s", p.id, strings.Join(res.Copied, ", "), path)
		copied = res.Copied
	}
	// Its ports are given now, not when a pane first opens there, so the
	// checkout can be previewed and its setup told where to listen.
	port := pm.s.ports.assign(path)
	p.mu.Lock()
	p.info.Worktrees = append(p.info.Worktrees, proto.WorktreeInfo{Path: path, Branch: branch, Port: port})
	p.gen++
	p.mu.Unlock()
	pm.request(p)
	pm.s.hookWorktree(p, path, branch)
	return path, copied, nil
}

func (pm *projectManager) removeWorktree(wp proto.WorktreeRemoveParams) *proto.Error {
	p, perr := pm.get(wp.ProjectID)
	if perr != nil {
		return perr
	}
	var target *proto.WorktreeInfo
	for _, wt := range p.snapshot().Worktrees {
		if wt.Path == wp.Path {
			target = &wt
			break
		}
	}
	switch {
	case target == nil:
		return proto.Errorf(proto.ErrNotFound, "no worktree %s in %s", wp.Path, p.root)
	case target.Main:
		return proto.Errorf(proto.ErrBadRequest, "refusing to remove the main worktree")
	}
	if perr := pm.s.stillRunning(wp.Path); perr != nil {
		return perr
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	if err := gitx.RemoveWorktree(ctx, p.root, wp.Path); err != nil {
		return proto.Errorf(proto.ErrBadRequest, "%v", err)
	}
	log.Printf("project %s: removed worktree %s", p.id, wp.Path)
	pm.s.closeDoneReviewers(p.id, target.Branch, wp.Path)
	pm.s.ports.release(wp.Path)
	pm.request(p)
	return nil
}

// prChecks is ghx's checks as the protocol says them.
func prChecks(runs []ghx.Check) []proto.PRCheck {
	if len(runs) == 0 {
		return nil
	}
	out := make([]proto.PRCheck, len(runs))
	files := integration.Cached()
	for i, r := range runs {
		src, readable := integration.CheckSource(r.Name, r.URL, files)
		out[i] = proto.PRCheck{Name: r.Name, State: r.State, URL: r.URL, Source: src, Readable: readable, Rerun: integration.CanRerun(src, files)}
	}
	return out
}

// removeProject is project.remove: the project forgotten, and with Close
// the panes working in it ended first. Without Close they keep running,
// in no project.
func (s *Server) removeProject(p proto.ProjectRemoveParams) (proto.ProjectRemoveResult, *proto.Error) {
	var res proto.ProjectRemoveResult
	if _, perr := s.projects.get(p.ID); perr != nil {
		return res, perr
	}
	if p.Close {
		for _, info := range s.list() {
			if info.ProjectID != p.ID {
				continue
			}
			if perr := s.close(info.ID); perr != nil {
				log.Printf("project %s: closing %s: %s", p.ID, info.ID, perr.Message)
				continue
			}
			res.Closed = append(res.Closed, info.ID)
		}
		log.Printf("project %s: closed %d pane(s) with it", p.ID, len(res.Closed))
	}
	var left []string
	for _, info := range s.list() {
		if info.ProjectID == p.ID && !slices.Contains(res.Closed, info.ID) {
			left = append(left, info.ID)
		}
	}
	if perr := s.projects.remove(p.ID); perr != nil {
		return res, perr
	}
	s.reviewDropped(p.ID, "")
	// The panes left running are in no project now: said, so every
	// client moves them out of the project at once.
	for _, id := range left {
		if e, perr := s.get(id); perr == nil {
			s.broadcast(proto.EventPaneUpdated, e.info())
		}
	}
	return res, nil
}

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Amitgb14/conch/internal/buildinfo"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/usage"
)

// A reload replaces the server's program without stopping its panes: the
// server execs the new binary in place, so it keeps its process ID, its
// children (the programs in the panes), their terminals and the listening
// socket. What only lives in memory — screens, agent states — is written to
// a state file the new program reads back.
const reloadStateEnv = "CONCH_RELOAD_STATE"

const reloadCapability = "server.reload.v1"

type reloadState struct {
	FromBuild  string             `json:"from_build"`
	ListenerFD int                `json:"listener_fd"`
	NextID     int                `json:"next_id"`
	Panes      []reloadPane       `json:"panes"`
	Limits     []proto.PlanLimits `json:"limits,omitempty"`
	// Started is when the first server of the chain started, so uptime
	// survives reloads. Zero in state from older builds.
	Started time.Time `json:"started,omitempty"`
	// Colors are the terminal's (colors.go), for panes started after the
	// reload; absent from older state files.
	Colors *proto.ColorsParams `json:"colors,omitempty"`
}

type reloadPane struct {
	Snapshot   pane.Snapshot       `json:"snapshot"`
	FD         int                 `json:"fd"`
	Dir        string              `json:"dir"`
	Tracker    detect.TrackerState `json:"tracker"`
	Transcript string              `json:"transcript,omitempty"`
	Loose      bool                `json:"loose,omitempty"` // in no project
	// Monitoring (monitor.go); absent from older state files.
	Monitor      *proto.PaneMonitor `json:"monitor,omitempty"`
	Alert        string             `json:"alert,omitempty"`
	MonitorArmed bool               `json:"monitor_armed,omitempty"`
	// CreatedBy is the pane's lineage (scope.go); absent from older state
	// files, whose panes then have no creator.
	CreatedBy []string `json:"created_by,omitempty"`
	// Subagents still running in the pane's agent (subagents.go); absent
	// from older state files.
	Subagents       []proto.Subagent `json:"subagents,omitempty"`
	SubagentSession string           `json:"subagent_session,omitempty"`
	// Account the agent was started on (accounts.go); absent from older
	// state files, whose agents were all on their own.
	Account string `json:"account,omitempty"`
	// Team the pane was put in by hand (pane.team); absent from older
	// state files, from before teams.
	Team string `json:"team,omitempty"`
	// MovedFrom is the account its agent was moved off (accountmove.go),
	// so the offer to move it back outlives a reload; absent from older
	// state files.
	MovedFrom string `json:"moved_from,omitempty"`
	// SwitchedFrom is where its conversation was switched from, and
	// Switch a switch of it still waiting (switch.go); absent from older
	// state files.
	SwitchedFrom *proto.SwitchOrigin `json:"switched_from,omitempty"`
	// ChatRace is the chat answering the same question (chat.ask).
	ChatRace *proto.ChatRace `json:"chat_race,omitempty"`
	// AgentArgs are the flags its agent was started with.
	AgentArgs string                   `json:"agent_args,omitempty"`
	Switch    *proto.AgentSwitchParams `json:"switch,omitempty"`
	// Continue is a "continue" still owed to its agent after a switch or a
	// move (continueLater); absent from older state files.
	Continue bool `json:"continue,omitempty"`
	// Parked is the agent a parked pane will resume (park.go); absent
	// from older state files, which parked nothing.
	Parked *proto.ParkedAgent `json:"parked,omitempty"`
	// Created is when a parked or woken pane was first made (entry
	// created); absent from older state files and for any other pane.
	Created time.Time `json:"created,omitempty"`
}

// reloadBinary resolves and checks the program to reload into: it must run
// here and know how to take the panes over.
func reloadBinary(path string) (string, *proto.Error) {
	if path == "" {
		exe, err := buildinfo.Executable()
		if err != nil {
			return "", proto.Errorf(proto.ErrInternal, "%v", err)
		}
		path = exe
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version", "--json").Output()
	if err != nil {
		return "", proto.Errorf(proto.ErrBadRequest, "%s does not run: %v", path, err)
	}
	var info buildinfo.Info
	if json.Unmarshal(out, &info) != nil {
		return "", proto.Errorf(proto.ErrBadRequest, "%s is not a conch binary", path)
	}
	if info.Build != "" && info.Build == buildinfo.Build() {
		return "", proto.Errorf(proto.ErrBadRequest, "the server already runs build %s; rebuild or update conch first", info.Build)
	}
	for _, c := range info.Capabilities {
		if c == reloadCapability {
			return path, nil
		}
	}
	return "", proto.Errorf(proto.ErrBadRequest, "%s (build %s) can't take over running panes; restart the server instead", path, info.Build)
}

// reload hands everything over to bin. It only returns if the exec failed,
// after resuming the panes.
func (s *Server) reload(bin string) {
	s.dropSpares()
	s.mu.Lock()
	defer s.mu.Unlock() // held until exec: no panes come or go meanwhile

	st := reloadState{FromBuild: buildinfo.Build(), NextID: s.nextID, Started: s.started}
	if c := s.colorsNow(); c != (proto.ColorsParams{}) {
		st.Colors = &c
	}
	var detached []*entry
	fail := func(err error) {
		log.Printf("reload failed, carrying on: %v", err)
		for _, e := range detached {
			e.p.Resume()
		}
	}

	ul, ok := s.ln.(*net.UnixListener)
	if !ok {
		fail(fmt.Errorf("listener is %T", s.ln))
		return
	}
	lf, err := ul.File() // a duplicate descriptor that survives exec
	if err != nil {
		fail(err)
		return
	}
	defer lf.Close()
	if err := pane.KeepOnExec(lf); err != nil {
		fail(err)
		return
	}
	st.ListenerFD = int(lf.Fd())

	for _, id := range s.order {
		e := s.panes[id]
		snap, ptmx, err := e.p.Detach()
		if err == pane.ErrNotRunning {
			continue // exited panes are not carried over
		}
		if err != nil {
			fail(fmt.Errorf("pane %s: %w", id, err))
			return
		}
		detached = append(detached, e)
		if err := pane.KeepOnExec(ptmx); err != nil {
			fail(err)
			return
		}
		rp := reloadPane{Snapshot: snap, FD: int(ptmx.Fd()), Dir: e.dir}
		e.mu.Lock()
		rp.Loose = e.project == nil
		rp.Tracker = e.tracker.Export()
		rp.Monitor, rp.Alert = e.monitor.info()
		rp.MonitorArmed = e.monitor.armed
		rp.CreatedBy = e.lineage
		rp.Account = e.account
		rp.MovedFrom = e.movedFrom
		rp.SwitchedFrom = e.switchedFrom
		rp.Continue = e.continuing
		rp.ChatRace = e.chatRace
		rp.AgentArgs = e.agentArgs
		rp.Team = e.team
		rp.Parked = e.parked
		rp.Created = e.created
		rp.Subagents, rp.SubagentSession = e.subagents.list, e.subagents.session
		e.mu.Unlock()
		if e.transcript != nil {
			rp.Transcript = e.transcript.Path()
		}
		if sw, ok := s.switcher.get(id); ok {
			rp.Switch = &sw.params
		}
		st.Panes = append(st.Panes, rp)
	}
	st.Limits = s.allLimits().Limits

	path := filepath.Join(s.configDir, "reload-state.json")
	b, _ := json.Marshal(st)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		fail(err)
		return
	}
	// Let go of the file watches before exec'ing: their threads belong to
	// this process image, and the new one makes its own.
	s.watcher.stop()
	log.Printf("reloading into %s with %d pane(s)", bin, len(st.Panes))
	env := config.MergeEnv(os.Environ(), reloadStateEnv+"="+path)
	// A hook's output is read by this process, which the new one cannot
	// take over: it is stopped, and its log says so.
	s.hooks.stopAll()
	err = syscall.Exec(bin, []string{bin, "server"}, env)
	os.Remove(path)
	s.hooks.carryOn()
	fail(fmt.Errorf("exec %s: %w", bin, err))
}

// takeReloadState reads the state a previous program left, if this process
// was started by a reload.
func takeReloadState() (*reloadState, error) {
	path := os.Getenv(reloadStateEnv)
	if path == "" {
		return nil, nil
	}
	os.Unsetenv(reloadStateEnv) // panes started from now on must not see it
	defer os.Remove(path)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st reloadState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// adopt takes over the panes of a reload.
func (s *Server) adopt(st *reloadState) {
	s.nextID = st.NextID
	if st.Colors != nil {
		fg, _ := pane.ParseColor(st.Colors.Foreground)
		bg, _ := pane.ParseColor(st.Colors.Background)
		s.colors.set(fg, bg)
	}
	if !st.Started.IsZero() {
		s.started = st.Started
	}
	for _, l := range st.Limits {
		s.setLimits(l)
	}
	for _, rp := range st.Panes {
		ptmx := pane.LowFD(os.NewFile(uintptr(rp.FD), "ptmx"))
		p, err := pane.Adopt(rp.Snapshot, ptmx)
		if err != nil {
			log.Printf("reload: pane %s lost: %v", rp.Snapshot.ID, err)
			ptmx.Close()
			continue
		}
		var proj *project
		if !rp.Loose {
			proj = s.projects.ensure(rp.Dir)
		}
		e := newEntry(p, rp.Dir, detect.RestoreTracker(s.agentManifests(), rp.Tracker), proj)
		if rp.Monitor != nil {
			e.monitor.PaneMonitor = *rp.Monitor
		}
		// Silence counts from the reload: when the last output was is lost.
		e.monitor.alert, e.monitor.armed, e.monitor.lastOut = rp.Alert, rp.MonitorArmed, time.Now()
		e.lineage = rp.CreatedBy
		e.account = rp.Account
		e.movedFrom = rp.MovedFrom
		e.switchedFrom = rp.SwitchedFrom
		e.continuing = rp.Continue
		e.chatRace = rp.ChatRace
		e.agentArgs = rp.AgentArgs
		if rp.Switch != nil {
			s.switcher.restore(*rp.Switch)
		}
		e.team = rp.Team
		e.parked = rp.Parked
		e.created = rp.Created
		e.subagents = subagents{list: rp.Subagents, session: rp.SubagentSession}
		if rp.Transcript != "" {
			e.transcript = usage.NewTranscript(rp.Transcript)
			if tok, err := e.transcript.Update(); err == nil || tok.Output > 0 {
				pt := proto.Tokens(tok)
				e.tokens = &pt
			}
		}
		s.mu.Lock()
		s.panes[rp.Snapshot.ID] = e
		s.order = append(s.order, rp.Snapshot.ID)
		s.mu.Unlock()
		goSafe("pane watch "+e.p.ID(), func() { s.watch(e) })
		if rp.Continue {
			id := rp.Snapshot.ID
			goSafe("continue after a reload", func() { s.continueWhenReady(id) })
		}
	}
	log.Printf("reloaded from build %s: took over %d pane(s)", st.FromBuild, len(st.Panes))
}

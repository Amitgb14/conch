// Package pane runs a program on a pseudo-terminal and keeps an emulated
// screen of its output, so the server can render it to any number of clients
// and keep it alive while none are attached.
package pane

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/latency"
	"github.com/Amitgb14/conch/internal/proto"
)

// Options configures a new pane.
type Options struct {
	ID      string
	Name    string
	Command []string
	Cwd     string
	BaseEnv []string // environment to start from; nil means the server's
	Env     []string // extra KEY=VALUE entries appended to BaseEnv
	Cols    int
	Rows    int
}

// Pane is one program running on a PTY.
type Pane struct {
	id      string
	name    string
	command []string
	cwd     string
	created time.Time

	cmd  *exec.Cmd   // nil for a pane adopted after a reload
	proc *os.Process // the program; a child of this process either way
	ptmx *os.File
	// trace writes down when typing and output pass through this pane,
	// for Conch.app's typing measurement; nil (nothing written) unless the
	// pane was created with latency.Env in its Env. Set before the pane's
	// goroutines start and never changed, so read without a lock. Not
	// carried through a reload: a measurement is over in seconds.
	trace *latency.Tracer
	// handedOver says Detach gave the terminal to someone else, who owns
	// it from then on — the pane that adopts it. This pane must not close
	// it when its program ends, or it closes a descriptor another pane is
	// using (and the race detector sees two panes' mutexes guarding one
	// os.File). Resume takes it back. Guarded by mu.
	handedOver bool

	// stopRead asks the read loop to stop (for a reload); readDone closes
	// when it has.
	stopRead chan struct{}
	readDone chan struct{}
	modes    map[ansi.Mode]bool // modes the program set, replayed on adopt

	// emuMu guards emu. vt.SafeEmulator is not enough: its CellAt returns a
	// pointer into the screen that is read after its lock is released.
	// Emulator callbacks run under emuMu and take mu, so mu must never be
	// held while acquiring emuMu.
	emuMu sync.RWMutex
	emu   *vt.Emulator
	// typing orders what is typed into the pane (SendText, SendKeys,
	// SendKeysApart), taken before emuMu: a key that has to arrive alone
	// holds it through the pause after it, so nothing typed meanwhile
	// follows it close enough to be read as one sequence with it.
	typing sync.Mutex
	// hist keeps what has scrolled off the main screen, as rendered text
	// rather than the emulator's cells (see history.go). Guarded by emuMu.
	hist []string
	// alt keeps what has scrolled off the alternate screen, which has no
	// scrollback of its own (see altscroll.go). Guarded by emuMu.
	alt altScroll

	// done is closed once the process has exited and output is drained.
	done chan struct{}

	mu       sync.Mutex
	state    string
	exitCode int
	// exitSignal names the signal that ended the program ("killed"), ""
	// when it exited by itself.
	exitSignal string
	title      string
	// status is what the program has said about itself through the
	// Program Status Protocol (status.go). Empty for a program that does
	// not speak it, which is most of them.
	status        statusRecords
	customName    string
	mouseModes    map[ansi.Mode]bool
	cursorVisible bool
	changed       chan struct{} // closed and replaced on every screen change
	// raws are the clients given the program's output as it is (raw.go),
	// and rawq what takes conch's own questions out of it. Both under emuMu.
	raws    map[*RawSub]struct{}
	rawq    queryFilter
	version uint64
}

const (
	defaultCols = 80
	defaultRows = 24
)

// Start launches the program and begins mirroring its output.
func Start(opts Options) (*Pane, error) {
	if len(opts.Command) == 0 {
		return nil, errors.New("pane: empty command")
	}
	if opts.Cols <= 0 {
		opts.Cols = defaultCols
	}
	if opts.Rows <= 0 {
		opts.Rows = defaultRows
	}
	if opts.Name == "" {
		opts.Name = baseName(opts.Command[0])
	}

	p := &Pane{
		id:            opts.ID,
		name:          opts.Name,
		command:       opts.Command,
		cwd:           opts.Cwd,
		created:       time.Now(),
		done:          make(chan struct{}),
		state:         proto.PaneRunning,
		cursorVisible: true,
		changed:       make(chan struct{}),
		mouseModes:    map[ansi.Mode]bool{},
		modes:         map[ansi.Mode]bool{},
	}
	p.newEmulator(opts.Cols, opts.Rows)

	cmd := exec.Command(opts.Command[0], opts.Command[1:]...)
	cmd.Dir = opts.Cwd
	base := opts.BaseEnv
	if base == nil {
		base = os.Environ()
	}
	cmd.Env = config.MergeEnv(base, append([]string{
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"CONCH_PANE_ID=" + opts.ID,
	}, opts.Env...)...)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(opts.Cols), Rows: uint16(opts.Rows)})
	if err != nil {
		return nil, err
	}
	ptmx = LowFD(ptmx)
	p.cmd, p.proc, p.ptmx = cmd, cmd.Process, ptmx
	p.trace = latency.FromList(opts.Env, opts.ID)
	p.startIO()
	go p.wait()
	return p, nil
}

func (p *Pane) setCallbacks() {
	p.emu.SetCallbacks(vt.Callbacks{
		// Titles come from titleScanner, not the emulator's Title callback.
		CursorVisibility: func(v bool) {
			p.mu.Lock()
			p.cursorVisible = v
			p.mu.Unlock()
		},
		EnableMode:  func(mode ansi.Mode) { p.setMode(mode, true) },
		DisableMode: func(mode ansi.Mode) { p.setMode(mode, false) },
	})
	p.emu.RegisterCsiHandler('J', p.clearHistory)
	p.registerClamps()
}

// startIO starts copying the program's output into the emulator and the
// emulator's replies into the program.
func (p *Pane) startIO() {
	ptmx := p.ptmx
	stop, done := make(chan struct{}), make(chan struct{})
	p.mu.Lock()
	p.stopRead, p.readDone = stop, done
	p.mu.Unlock()
	go p.readLoop(stop, done)
	// Replies the emulator generates (cursor position reports, device
	// attributes, encoded keys) come out of its input pipe and go to the PTY.
	// Reading that pipe needs no lock. The queue decouples the two so a
	// program that is slow to read its input (say, during a large paste)
	// cannot stall the emulator, and with it the program's own output.
	input := make(chan []byte, 4096)
	go func() {
		defer close(input)
		buf := make([]byte, 32*1024)
		for {
			n, err := p.emu.Read(buf)
			if n > 0 {
				input <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		for b := range input {
			// Marked as it is handed over, not after: the read loop can
			// take the echo before Write returns, and a mark after it came
			// later than the echo's own (seen on macOS CI).
			p.trace.Mark("pane.write", b)
			if _, err := ptmx.Write(b); err != nil {
				for range input { // drain so the reader never blocks
				}
				return
			}
		}
	}()
}

// fdSetSize is how many descriptors select's fd_set holds. Setting a bit
// past it writes outside the array, so a pane whose terminal landed on a
// high descriptor has to be turned away rather than crashing the server —
// which is what happened once a worktree watcher held thousands of files
// open and a new pane's pty came back numbered above the set.
const fdSetSize = 1024

// ErrFDTooHigh is returned for a descriptor select cannot wait on.
var ErrFDTooHigh = errors.New("file descriptor is above select's limit")

// LowFD moves f to the lowest free descriptor when it landed at or past
// fdSetSize, where select cannot wait on it: the read loop gives up at
// once and the pane looks alive while nothing it prints is ever shown —
// a Claude that answered for minutes into a blank pane (2026-11-16, with
// FSEvents holding ~900 descriptors). The table is often only full while
// something holds it, and a reloaded server takes its panes before it
// watches anything, so moving the descriptor down rescues the pane. f is
// closed when it is moved; when nothing lower is free it is returned as
// it was.
func LowFD(f *os.File) *os.File {
	if f == nil || int(f.Fd()) < fdSetSize {
		return f
	}
	nfd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return f
	}
	if nfd >= fdSetSize {
		unix.Close(nfd)
		return f
	}
	low := os.NewFile(uintptr(nfd), f.Name())
	f.Close()
	return low
}

// readable waits up to timeout for fd to have input (or be closed). It uses
// select, not poll: macOS's poll doesn't support terminal devices.
func readable(fd int, timeout time.Duration) (bool, error) {
	if fd < 0 || fd >= fdSetSize {
		return false, fmt.Errorf("%w (%d, limit %d)", ErrFDTooHigh, fd, fdSetSize)
	}
	var set unix.FdSet
	set.Set(fd)
	tv := unix.NsecToTimeval(timeout.Nanoseconds())
	n, err := unix.Select(fd+1, &set, nil, nil, &tv)
	if errors.Is(err, unix.EINTR) {
		return false, nil
	}
	return n > 0, err
}

// readLoop copies output until the program closes the terminal or stop is
// closed. It waits for input before reading, because a blocked read on a terminal
// can't be interrupted (macOS supports no read deadlines on ptys), and a
// reload must stop reading without losing bytes: unread output stays in
// the kernel for the next process.
func (p *Pane) readLoop(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	buf := make([]byte, 32*1024)
	var osc oscScanner
	var strs stringFilter
	fd := int(p.ptmx.Fd())
	for {
		select {
		case <-stop:
			return
		default:
		}
		if ready, err := readable(fd, 100*time.Millisecond); err != nil {
			// Said, because nothing else would: the program keeps running
			// and the pane simply never shows another byte.
			log.Printf("pane %s: stopped reading its terminal: %v", p.id, err)
			return
		} else if !ready {
			continue
		}
		n, err := p.ptmx.Read(buf)
		if n > 0 {
			p.trace.Mark("pane.read", buf[:n])
			p.took(buf[:n], &osc, &strs)
		}
		if err != nil {
			return
		}
	}
}

// took handles one read of output. Its own function so that a panic in
// it (survived) is that output's alone: emuMu is released and the read
// loop goes on.
func (p *Pane) took(b []byte, osc *oscScanner, strs *stringFilter) {
	defer p.survived()
	p.readOSC(osc.scan(b))
	p.intoEmulator(b, strs)
	p.notify()
}

func (p *Pane) intoEmulator(b []byte, strs *stringFilter) {
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	p.writeToEmulator(strs.filter(b))
	if len(p.raws) > 0 {
		p.sendRaw(p.rawq.filter(b))
		p.trace.Mark("pane.raw", b)
	}
}

func (p *Pane) wait() {
	var err error
	var exitErr *exec.ExitError
	var code int
	var sig string
	if p.cmd != nil {
		err = p.cmd.Wait()
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
			sig = signalOf(exitErr.ProcessState)
		} else if err != nil {
			code = -1
		}
	} else {
		st, werr := p.proc.Wait()
		switch {
		case werr != nil:
			code = -1
		default:
			code = st.ExitCode()
			sig = signalOf(st)
		}
	}
	_, readDone := p.readChans() // the current read loop's, after a resume too
	// Let trailing output land on the screen. A background child that still
	// holds the terminal open would keep the read blocked, so don't wait
	// forever.
	select {
	case <-readDone:
	case <-time.After(500 * time.Millisecond):
	}

	p.mu.Lock()
	p.state = proto.PaneExited
	p.exitCode = code
	p.exitSignal = sig
	// Work that was going on, and a question nobody can answer now, do not
	// outlive the program that reported them; what it finished or failed
	// at does, since that is what has not been seen yet (status.go).
	p.status.settle()
	// Close under mu so Foreground never issues an ioctl on a closed (and
	// possibly reused) descriptor — and not at all once Detach has given
	// the terminal away: it belongs to the pane that adopted it.
	if !p.handedOver {
		_ = p.ptmx.Close()
	}
	p.mu.Unlock()

	// End the reply-copy goroutine by closing the emulator's input pipe.
	// Emulator.Close would do the same but races with Read on its closed flag.
	if pw, ok := p.emu.InputPipe().(io.Closer); ok {
		_ = pw.Close()
	}
	p.notify()
	p.trace.Close()
	close(p.done)
}

func (p *Pane) notify() {
	p.mu.Lock()
	close(p.changed)
	p.changed = make(chan struct{})
	p.version++
	p.mu.Unlock()
}

// Version increases with every screen change.
func (p *Pane) Version() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.version
}

// Foreground returns the terminal's foreground process.
func (p *Pane) Foreground() (detect.Process, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != proto.PaneRunning {
		return detect.Process{}, errExited
	}
	return detect.ForegroundProcess(p.ptmx)
}

// ID returns the pane ID.
func (p *Pane) ID() string { return p.id }

// Done is closed when the process has exited.
func (p *Pane) Done() <-chan struct{} { return p.done }

// Changed returns a channel that is closed at the next screen change.
func (p *Pane) Changed() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changed
}

func (p *Pane) size() (cols, rows int) {
	p.emuMu.RLock()
	defer p.emuMu.RUnlock()
	return p.emu.Width(), p.emu.Height()
}

// signalOf names the signal that ended a process, "" when none did.
func signalOf(st *os.ProcessState) string {
	if st == nil {
		return ""
	}
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return unix.SignalName(ws.Signal())
	}
	return ""
}

// ExitSignal names the signal that ended the pane's program (SIGKILL…),
// "" while it runs or when it exited by itself.
func (p *Pane) ExitSignal() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitSignal
}

// Info returns the pane's metadata.
func (p *Pane) Info() proto.PaneInfo {
	cols, rows := p.size()
	p.mu.Lock()
	defer p.mu.Unlock()
	info := proto.PaneInfo{
		ID:       p.id,
		Name:     p.name,
		Command:  p.command,
		Cwd:      p.cwd,
		Cols:     cols,
		Rows:     rows,
		PID:      p.proc.Pid,
		State:    p.state,
		ExitCode: p.exitCode,
		Created:  p.created,
	}
	if p.customName != "" {
		info.Name, info.CustomName = p.customName, true
	}
	return info
}

// Rename sets the pane's name; "" restores the default.
func (p *Pane) Rename(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.customName = strings.TrimSpace(name)
}

// Title returns the last window title the program set.
func (p *Pane) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.title
}

// SendMouse forwards a mouse event. It does nothing unless the program
// enabled mouse reporting.
func (p *Pane) SendMouse(m proto.PaneSendMouseParams) error {
	if !p.running() {
		return errExited
	}
	var ev uv.Mouse
	ev.X, ev.Y = m.X, m.Y
	switch m.Button {
	case "left":
		ev.Button = uv.MouseLeft
	case "middle":
		ev.Button = uv.MouseMiddle
	case "right":
		ev.Button = uv.MouseRight
	case "wheel_up":
		ev.Button = uv.MouseWheelUp
	case "wheel_down":
		ev.Button = uv.MouseWheelDown
	case "none", "":
		ev.Button = uv.MouseNone
	default:
		return fmt.Errorf("pane: unknown mouse button %q", m.Button)
	}
	if m.Shift {
		ev.Mod |= uv.ModShift
	}
	if m.Alt {
		ev.Mod |= uv.ModAlt
	}
	if m.Ctrl {
		ev.Mod |= uv.ModCtrl
	}
	var event uv.MouseEvent
	switch m.Action {
	case proto.MousePress:
		event = uv.MouseClickEvent(ev)
	case proto.MouseRelease:
		event = uv.MouseReleaseEvent(ev)
	case proto.MouseMotion:
		event = uv.MouseMotionEvent(ev)
	case proto.MouseWheel:
		event = uv.MouseWheelEvent(ev)
	default:
		return fmt.Errorf("pane: unknown mouse action %q", m.Action)
	}
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	p.emu.SendMouse(event)
	return nil
}

func (p *Pane) running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state == proto.PaneRunning
}

// Resize changes the terminal size seen by the program.
func (p *Pane) Resize(cols, rows int) error { return p.resize(cols, rows, true) }

// resize is Resize; startRaw false leaves raw subscribers going, for a
// size the pane holds only for a moment (Repaint), which is then put
// right once by the size it goes back to.
func (p *Pane) resize(cols, rows int, startRaw bool) error {
	if cols <= 0 || rows <= 0 {
		return errors.New("pane: size must be positive")
	}
	p.emuMu.Lock()
	same := cols == p.emu.Width() && rows == p.emu.Height()
	if !same {
		p.scrollForShrinkLocked(rows)
		p.emu.Resize(cols, rows)
		if startRaw {
			p.resetRawLocked()
		}
	}
	p.emuMu.Unlock()
	if same {
		return nil
	}
	if p.running() {
		if err := pty.Setsize(p.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
			return err
		}
	}
	p.notify()
	return nil
}

// scrollForShrinkLocked keeps the cursor's line on screen when the pane is
// made shorter, as xterm, tmux and Ghostty do: rows above it that no
// longer fit scroll into history. The emulator on its own keeps the top
// rows and drops the bottom ones, so a shell's prompt — and the output
// just above it — went from the screen and never reached history. Only
// on the main screen with no scroll region of the program's own: a
// full-screen program repaints at the new size, and scrolling a region
// would move the wrong rows. Called with emuMu held.
func (p *Pane) scrollForShrinkLocked(rows int) {
	h := p.emu.Height()
	if rows >= h || p.emu.IsAltScreen() {
		return
	}
	if _, _, region := scrollRegion(p.emu); region {
		return
	}
	cur := p.emu.CursorPosition()
	n := cur.Y - (rows - 1)
	if n <= 0 {
		return
	}
	// To the last row, n line feeds there to scroll, and back to where the
	// cursor was, now n rows higher.
	p.fed([]byte(fmt.Sprintf("\x1b[%d;1H%s\x1b[%d;%dH", h, strings.Repeat("\n", n), cur.Y-n+1, cur.X+1)))
	p.takeScrollback()
}

// Repaint clears the screen conch keeps for the pane and asks the program
// to draw it again, for when a program left stale text behind — a partial
// redraw after the pane changed size, say. The program is told the size
// changed (briefly one column narrower) rather than sent a keystroke, which
// would land in whatever it is typing.
func (p *Pane) Repaint() error {
	p.emuMu.Lock()
	cols, rows := p.emu.Width(), p.emu.Height()
	// Erase from the top left (ESC[J) rather than the whole display: the
	// emulator saves the screen into history at ESC[2J, and this one is
	// stale — it would sit in history above the program's fresh draw. This
	// is conch's copy only; the program sees nothing.
	_, _ = p.emu.Write([]byte("\x1b[H\x1b[J"))
	p.emuMu.Unlock()
	p.notify()
	if !p.running() || cols <= 1 || rows <= 0 {
		return nil
	}
	if err := p.resize(cols-1, rows, false); err != nil {
		return err
	}
	// A moment between the two sizes: a program that draws when it is
	// resized gets to finish the first draw before the second arrives.
	time.Sleep(40 * time.Millisecond)
	return p.Resize(cols, rows)
}

var errExited = errors.New("pane: process has exited")

// SendText types text into the program. With paste set, the text is wrapped
// in bracketed-paste markers if the program enabled that mode.
func (p *Pane) SendText(text string, paste bool) error {
	if !p.running() {
		return errExited
	}
	p.trace.Mark("pane.typed", []byte(text))
	p.typing.Lock()
	defer p.typing.Unlock()
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	if paste {
		p.emu.Paste(text)
	} else {
		p.emu.SendText(text)
	}
	return nil
}

// SendKeys sends named keys, encoded for the program's current terminal
// modes (e.g. application cursor keys).
func (p *Pane) SendKeys(keys []string) error {
	if !p.running() {
		return errExited
	}
	events := make([]uv.KeyPressEvent, len(keys))
	for i, name := range keys {
		k, err := ParseKey(name)
		if err != nil {
			return err
		}
		events[i] = k
	}
	p.typing.Lock()
	defer p.typing.Unlock()
	p.emuMu.Lock()
	defer p.emuMu.Unlock()
	for _, k := range events {
		p.sendKey(k)
	}
	return nil
}

// sendKey encodes one key into the emulator's input. emuMu is held.
func (p *Pane) sendKey(k uv.KeyPressEvent) {
	if seq := modifiedSequence(k); seq != "" {
		_, _ = io.WriteString(p.emu.InputPipe(), seq)
		return
	}
	p.emu.SendKey(k)
}

// SendKeysApart sends keys one at a time with gap after each, and nothing
// else typed into the pane in between: a lone escape is held by a
// terminal program for a moment to tell it from the start of an escape
// sequence, and one followed closely by another key is read with it —
// escape then x is alt+x, and two escapes are one alt+escape. This is
// how an agent's interrupt key is sent.
func (p *Pane) SendKeysApart(keys []string, gap time.Duration) error {
	if !p.running() {
		return errExited
	}
	events := make([]uv.KeyPressEvent, len(keys))
	for i, name := range keys {
		k, err := ParseKey(name)
		if err != nil {
			return err
		}
		events[i] = k
	}
	p.typing.Lock()
	defer p.typing.Unlock()
	for _, k := range events {
		p.emuMu.Lock()
		p.sendKey(k)
		p.emuMu.Unlock()
		select {
		case <-time.After(gap):
		case <-p.Done():
			return errExited
		}
	}
	return nil
}

// mouseModes are the DEC private modes by which a program asks for mouse
// reports.
var mouseModes = map[ansi.Mode]bool{
	ansi.ModeMouseX10: true, ansi.ModeMouseNormal: true, ansi.ModeMouseHighlight: true,
	ansi.ModeMouseButtonEvent: true, ansi.ModeMouseAnyEvent: true,
}

func (p *Pane) setMode(mode ansi.Mode, on bool) {
	p.mu.Lock()
	if on {
		p.modes[mode] = true
	} else {
		delete(p.modes, mode)
	}
	if !mouseModes[mode] {
		p.mu.Unlock()
		return
	}
	was := len(p.mouseModes) > 0
	if on {
		p.mouseModes[mode] = true
	} else {
		delete(p.mouseModes, mode)
	}
	now := len(p.mouseModes) > 0
	p.mu.Unlock()

	// Taking the mouse, or giving it back, changes nothing on the screen:
	// it is an escape sequence and no cell moves. So nothing would have
	// sent a frame, and a client would go on deciding by the flag in the
	// last one — which is how a wheel kept being forwarded to an agent
	// that had stopped asking for the mouse, and was printed into its
	// prompt as `<65;121;38M`. The flag is in the frame, so a change to it
	// is a change worth a frame.
	if was != now {
		p.notify()
	}
}

// Frame renders the visible screen with the cursor drawn in.
func (p *Pane) Frame() proto.Frame { return p.FrameAt(0) }

// FrameAt renders the view scrolled offset lines back into history; 0 is
// the live screen. The offset is clamped to the history available.
func (p *Pane) FrameAt(offset int) proto.Frame {
	p.mu.Lock()
	title, cursorVisible, running := p.title, p.cursorVisible, p.state == proto.PaneRunning
	mouse := len(p.mouseModes) > 0
	p.mu.Unlock()

	p.emuMu.RLock()
	defer p.emuMu.RUnlock()
	cols, rows := p.emu.Width(), p.emu.Height()
	alt := p.emu.IsAltScreen()
	history := 0
	if alt {
		history = len(p.alt.lines) // what conch kept as the program scrolled
	} else {
		history = len(p.hist)
	}
	offset = max(0, min(offset, history))
	cur := p.emu.CursorPosition()

	var cursor *proto.FrameCursor
	lines := make([]string, rows)
	line := make(uv.Line, cols)
	start := history - offset // index into history followed by the screen
	for y := 0; y < rows; y++ {
		idx := start + y
		if idx < history {
			// History is kept as text: the alternate screen's was read off
			// the screen, the main screen's rendered as it scrolled away.
			if alt {
				lines[y] = p.alt.lines[idx]
			} else {
				lines[y] = fitWidth(p.hist[idx], cols)
			}
			continue
		}
		for x := 0; x < cols; x++ {
			if c := p.emu.CellAt(x, idx-history); c != nil {
				line[x] = *c
			} else {
				line[x] = uv.EmptyCell
			}
		}
		if offset == 0 && running && cursorVisible && y == cur.Y && cur.X >= 0 && cur.X < cols {
			c := &line[cur.X]
			if c.IsZero() || c.Content == "" {
				*c = uv.EmptyCell
			}
			c.Style.Attrs |= uv.AttrReverse
			cursor = &proto.FrameCursor{Row: y, Col: cur.X}
		}
		lines[y] = line.Render()
	}
	return proto.Frame{
		ID: p.id, Cols: cols, Rows: rows, Lines: lines, Title: title,
		Offset: offset, History: history, Mouse: mouse, AltScreen: alt, Cursor: cursor,
	}
}

// writeToEmulator hands output to the emulator. It goes in pieces, so that
// the screen is looked at often enough to see what scrolled off the
// alternate screen, and what scrolled off the main one is taken out of the
// emulator a little at a time (history.go). Called with emuMu held.
func (p *Pane) writeToEmulator(b []byte) {
	// Half a screen at a time, whichever screen is in use: after a shift of
	// that much, half of it is still recognisable even when its bottom rows
	// were blank. One burst can turn the alternate screen on and then scroll
	// it, so the chunking cannot wait for the screen to already be on.
	//
	// A frame is whole where a synchronized update ends, or, for a program
	// that uses none, once the output is in: each is looked at there.
	for _, frame := range splitAfter(b, ansi.ResetModeSynchronizedOutput) {
		for _, chunk := range chunkByLines(frame, max(p.emu.Height()/2, 1)) {
			p.fed(chunk)
			p.takeScrollback()
			p.noteAltScroll()
		}
		if p.alt.on && !p.synchronizing() {
			p.alt.noteFrame(p.alt.prev)
		}
	}
}

// synchronizing reports whether the program is between the start and end
// of a synchronized update (mode 2026): drawing a frame not yet finished.
func (p *Pane) synchronizing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.modes[ansi.ModeSynchronizedOutput]
}

// noteAltScroll keeps whatever has just scrolled off the alternate screen.
// Called with emuMu held, after the emulator has taken the output.
func (p *Pane) noteAltScroll() {
	if !p.emu.IsAltScreen() {
		if p.alt.on {
			p.alt.reset() // back to the main screen, which has its own history
			p.alt.on = false
		}
		return
	}
	p.alt.on = true
	cols, rows := p.emu.Width(), p.emu.Height()
	now := make([]string, rows)
	line := make(uv.Line, cols)
	for y := 0; y < rows; y++ {
		for x := 0; x < cols; x++ {
			if c := p.emu.CellAt(x, y); c != nil {
				line[x] = *c
			} else {
				line[x] = uv.EmptyCell
			}
		}
		now[y] = plainRow(line)
	}
	p.alt.note(now)
}

// History returns how many lines of history the pane has: scrolled off the
// main screen, or kept from the alternate one.
func (p *Pane) History() int {
	p.emuMu.RLock()
	defer p.emuMu.RUnlock()
	if p.emu.IsAltScreen() {
		return len(p.alt.lines) // kept by conch; see altscroll.go
	}
	return len(p.hist)
}

// PlainLines returns the visible screen as unstyled text.
func (p *Pane) PlainLines() []string {
	p.emuMu.RLock()
	defer p.emuMu.RUnlock()
	cols, rows := p.emu.Width(), p.emu.Height()
	lines := make([]string, rows)
	var b strings.Builder
	for y := 0; y < rows; y++ {
		b.Reset()
		for x := 0; x < cols; x++ {
			c := p.emu.CellAt(x, y)
			switch {
			case c == nil:
				b.WriteByte(' ')
			case c.Content != "":
				b.WriteString(c.Content)
			case !c.IsZero(): // zero cells are wide-character continuations
				b.WriteByte(' ')
			}
		}
		lines[y] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

// Close terminates the program (SIGHUP to its process group, then SIGKILL)
// and waits for it to exit.
func (p *Pane) Close() {
	if p.running() {
		pid := p.proc.Pid // p.cmd is nil for a pane adopted after a reload
		_ = syscall.Kill(-pid, syscall.SIGHUP)
		select {
		case <-p.done:
			return
		case <-time.After(2 * time.Second):
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	<-p.done
}

func baseName(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

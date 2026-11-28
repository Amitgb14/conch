package chat

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// proc is an agent's process spoken to in JSON lines on its stdin and
// stdout: Claude Code's stream-json and Codex's app-server both are.
type proc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	wmu   sync.Mutex
	lines chan []byte
	tail  tailBuf
	done  chan struct{} // closed when it has exited and its output is read
	once  sync.Once
	// exit is why it ended, set before done is closed.
	exit string
}

// maxLine bounds one line from the agent; a longer one is dropped, and
// the connection kept, as internal/acp does.
const maxLine = 32 << 20

func startProc(argv, env []string, dir string) (*proc, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	// Its own process group: a key the person presses is not a signal to
	// it, and Close ends whatever it started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	p := &proc{cmd: cmd, stdin: inW, lines: make(chan []byte, 256), done: make(chan struct{})}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, &p.tail
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	inR.Close()
	outW.Close()
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer close(p.lines)
		r := bufio.NewReaderSize(outR, 64<<10)
		for {
			b, err := readLine(r)
			if len(b) > 0 {
				p.lines <- b
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		err := cmd.Wait()
		<-read
		outR.Close()
		why := "the agent exited"
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			why += " (" + ee.ProcessState.String() + ")"
		}
		if s := p.tail.String(); s != "" {
			why += ": " + lastLines(s, 6)
		}
		p.exit = why
		close(p.done)
	}()
	return p, nil
}

// readLine reads one line, dropping one past maxLine whole.
func readLine(r *bufio.Reader) ([]byte, error) {
	var b []byte
	over := false
	for {
		chunk, isPrefix, err := r.ReadLine()
		if !over {
			b = append(b, chunk...)
			if len(b) > maxLine {
				b, over = nil, true
			}
		}
		if err != nil {
			return b, err
		}
		if !isPrefix {
			if over {
				return nil, nil
			}
			return b, nil
		}
	}
}

// send writes v as one line.
func (p *proc) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err = p.stdin.Write(append(b, '\n'))
	return err
}

// close ends the agent: its stdin closed, then its process group asked
// and, after a moment, made to.
func (p *proc) close() {
	p.once.Do(func() {
		p.stdin.Close()
		if p.cmd.Process == nil {
			return
		}
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		go func() {
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
			}
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}()
	})
}

// tailBuf keeps the end of what the agent writes to stderr.
type tailBuf struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4<<10 {
		t.b = append([]byte(nil), t.b[len(t.b)-4<<10:]...)
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

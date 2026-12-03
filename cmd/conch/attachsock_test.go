package main

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// controlSocket is a short path for a unix socket: macOS keeps them under
// ~104 bytes, which a test's own temporary folder can pass.
func controlSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "c.sock")
}

func dialControl(t *testing.T, path string) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestListenControlTakesOnlyWholeLinesWithTheToken(t *testing.T) {
	path := controlSocket(t)
	// One left by an attach that was killed is replaced, not refused.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctls, stop, err := listenControl(path, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket %v %v", fi, err)
	}
	conn := dialControl(t, path)
	lines := attachControlMark + "other {\"cols\":1,\"rows\":1}\n" + // another app's token
		"not a control line\n" +
		attachControlMark + "tok {\"cols\":3,\"ro\n" + // cut short
		attachControlMark + "tok {\"cols\":3,\"rows\":4} and more\n" + // more than the message
		"\n" +
		attachControlMark + "tok {\"cols\":120,\"rows\":40}\n" +
		attachControlMark + "tok {\"claim\":true}\n"
	if _, err := io.WriteString(conn, lines); err != nil {
		t.Fatal(err)
	}
	for _, want := range []attachRawControl{{Cols: 120, Rows: 40}, {Claim: true}} {
		select {
		case got := <-ctls:
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("never got %+v", want)
		}
	}
	select {
	case got := <-ctls:
		t.Fatalf("an extra message %+v", got)
	case <-time.After(100 * time.Millisecond):
	}
	stop()
	stop() // twice is harmless
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the socket was left behind: %v", err)
	}
	if _, err := net.Dial("unix", path); err == nil {
		t.Fatal("still listening after stop")
	}
}

func TestListenControlBadPath(t *testing.T) {
	if _, _, err := listenControl(filepath.Join(t.TempDir(), "no", "such", "dir", "c.sock"), "tok"); err == nil {
		t.Fatal("listened in a folder that is not there")
	}
}

// The room told by socket is asked of the server before the pane is: the
// first replay is drawn at the window's size, once.
func TestAttachRawFirstRoomBeforeTheReplay(t *testing.T) {
	srv, c := startRawServer(t, true)
	t.Setenv(attachControlEnv, "tok")
	old := rawSettle
	rawSettle = 50 * time.Millisecond
	t.Cleanup(func() { rawSettle = old })
	path := controlSocket(t)
	ctls, stop, err := listenControl(path, "tok")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	conn := dialControl(t, path)
	io.WriteString(conn, attachControlMark+"tok {\"cols\":90,\"rows\":33}\n") //nolint:errcheck
	runWith(t, c, ctls)
	attachWait(t, "pane.raw", func() bool { return len(attachSent[proto.PaneRawParams](srv, proto.MethodPaneRaw)) == 1 })
	rs := attachSent[proto.PaneResizeParams](srv, proto.MethodPaneResize)
	if len(rs) != 1 || rs[0].Cols != 90 || rs[0].Rows != 33 {
		t.Fatalf("resizes %+v", rs)
	}
	if order := attachMethods(srv); indexOf(order, proto.MethodPaneResize) > indexOf(order, proto.MethodPaneRaw) {
		t.Fatalf("resized after asking for the pane: %v", order)
	}

	// Later rooms by socket too, with nothing typed into the terminal.
	io.WriteString(conn, attachControlMark+"tok {\"cols\":70,\"rows\":20}\n") //nolint:errcheck
	attachWait(t, "the second room", func() bool {
		rs := attachSent[proto.PaneResizeParams](srv, proto.MethodPaneResize)
		return len(rs) == 2 && rs[1].Cols == 70 && rs[1].Rows == 20
	})
	if n := len(attachSent[proto.PaneSendTextParams](srv, proto.MethodPaneSendText)); n != 0 {
		t.Fatalf("%d sends: the room reached the pane as typing", n)
	}
}

// No room by socket in time: the pane is asked for as before, and the app
// is waited on to say it.
func TestAttachRawFirstRoomNeverComes(t *testing.T) {
	srv, c := startRawServer(t, true)
	t.Setenv(attachControlEnv, "tok")
	oldWait, oldSettle := attachFirstRoomWait, rawSettle
	attachFirstRoomWait, rawSettle = 20*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { attachFirstRoomWait, rawSettle = oldWait, oldSettle })
	runWith(t, c, make(chan attachRawControl))
	attachWait(t, "pane.raw", func() bool { return len(attachSent[proto.PaneRawParams](srv, proto.MethodPaneRaw)) == 1 })
	if rs := attachSent[proto.PaneResizeParams](srv, proto.MethodPaneResize); len(rs) != 0 {
		t.Fatalf("resized to its own terminal %+v before the app said the room", rs)
	}
}

func attachMethods(s *attachServer) []string {
	s.a4Server.mu.Lock()
	defer s.a4Server.mu.Unlock()
	var out []string
	for _, c := range s.calls {
		out = append(out, c.Method)
	}
	return out
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// runWith runs a raw attach with ctls until the test ends, and waits for it
// to finish before the test's other cleanups put back what it reads.
func runWith(t *testing.T, c *client.Client, ctls <-chan attachRawControl) {
	t.Helper()
	inR, inW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		attachRawLoopWith(c, "p3", inR, &syncBuffer{}, func() (int, int, bool) { return 100, 30, true }, nil, nil, false, false, ctls) //nolint:errcheck
	}()
	t.Cleanup(func() {
		inW.Close()
		<-done
	})
}

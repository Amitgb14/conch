package server_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/server"
)

// TestPaneProgramsDieOnHangup: a program in a pane takes SIGHUP's default,
// which is to end. The server survives its terminal closing by not dying
// on SIGHUP itself; when it did that by ignoring the signal, every program
// it started inherited the ignoring through exec, so closing a pane sent a
// hangup nobody heard, waited two seconds and killed the program outright
// — every close and every agent switch, which is how a limit-switch test
// timed out under load.
func TestPaneProgramsDieOnHangup(t *testing.T) {
	c, dir := startServer(t)
	var info proto.PaneInfo
	if err := c.Call(t.Context(), proto.MethodPaneCreate, proto.PaneCreateParams{
		// The marker is built by the shell, so only its output can hold it.
		Command: []string{"/bin/sh", "-c", `kill -HUP $$; m=hangup; echo "$m-ignored"; exec sleep 30`},
		Cwd:     dir, Cols: 40, Rows: 5,
	}, &info); err != nil {
		t.Fatal(err)
	}
	c.Notify(proto.MethodPaneSubscribe, proto.PaneRef{ID: info.ID})
	waitEvent(t, c, func(m proto.Message) bool {
		var f proto.Frame
		if m.Event == proto.EventPaneFrame && json.Unmarshal(m.Data, &f) == nil &&
			strings.Contains(strings.Join(f.Lines, "\n"), "hangup-ignored") {
			t.Fatal("the pane's program ignores SIGHUP: it inherited the server's disposition")
		}
		var p proto.PaneInfo
		return m.Event == proto.EventPaneExited && json.Unmarshal(m.Data, &p) == nil && p.ID == info.ID
	})
}

// TestHangupHelper is a server in a process of its own, for
// TestServerSurvivesHangup to send signals to.
func TestHangupHelper(t *testing.T) {
	dir := os.Getenv("CONCH_HANGUP_HELPER")
	if dir == "" {
		t.Skip("run by TestServerSurvivesHangup")
	}
	if err := server.New(filepath.Join(dir, "s.sock"), dir).Run(); err != nil {
		t.Fatal(err)
	}
}

// TestServerSurvivesHangup: the server outlives the terminal it was started
// from — SIGHUP is caught and dropped — while SIGTERM still stops it.
func TestServerSurvivesHangup(t *testing.T) {
	dir, err := os.MkdirTemp("", "hup")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHangupHelper$")
	cmd.Env = append(os.Environ(), "CONCH_HANGUP_HELPER="+dir, "CONCH_SOCKET=", "CONCH_PANE_ID=", "CONCH_TOKEN=")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer cmd.Process.Kill()
	sock := filepath.Join(dir, "s.sock")
	answers := func() bool {
		c, err := client.Dial(sock, "test")
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
	// The handler is set up just after the socket listens; a moment more
	// so the hangup cannot arrive before it.
	deadline := time.Now().Add(20 * time.Second)
	for !answers() {
		if time.Now().After(deadline) {
			t.Fatal("helper server never answered")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	for i := 0; i < 3; i++ {
		if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-exited:
		t.Fatalf("the server ended on SIGHUP: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if !answers() {
		t.Fatal("the server stopped answering after SIGHUP")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("SIGTERM did not stop the server")
	}
}

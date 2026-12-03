package main

import (
	"bufio"
	"net"
	"os"
	"time"
)

// The app's control messages to a raw view, by a socket of their own
// (attach -control SOCKET) rather than pasted into the view's terminal.
//
// A paste goes through the terminal attach runs in, and until attach has
// put that terminal into raw mode it is an ordinary one, echoing what it
// is sent: the app tells a new pane its room at the first layout, which is
// before attach has started, connected and looked the pane up, so the
// paste — `⁣conch-attach:TOKEN {"cols":…,"rows":…}` — was printed on the
// screen of every new terminal and agent. Nothing reads the socket but
// attach, and nothing is sent to it before attach is listening, so there
// is nothing to echo. Rex, Orca and t3code all size a terminal this way,
// beside it rather than through it.
//
// A line on the socket is exactly a paste's body (attachControlBody), the
// token included, so only the app that started this attach can steer it.

// attachFirstRoomWait is how long a raw view told its room by a socket
// waits for the first one before asking for the pane: the app connects as
// soon as attach listens, and a pane sized to its window before the first
// replay is drawn once, rather than drawn, letterboxed and drawn again.
var attachFirstRoomWait = 300 * time.Millisecond

// listenControl listens at path for the app's control lines and hands each
// whole one on. stop closes the listener and removes the socket.
func listenControl(path, token string) (ctls <-chan attachRawControl, stop func(), err error) {
	os.Remove(path) //nolint:errcheck // one left by an attach that was killed
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, nil, err
	}
	os.Chmod(path, 0o600) //nolint:errcheck
	ch := make(chan attachRawControl, 16)
	done := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go readControl(conn, token, ch, done)
		}
	}()
	var stopped bool
	return ch, func() {
		if stopped {
			return
		}
		stopped = true
		close(done)
		ln.Close()      //nolint:errcheck
		os.Remove(path) //nolint:errcheck
	}, nil
}

// readControl reads one connection's lines until it closes or attach is
// done. A line that is not a whole control message with this token is
// dropped: it came from somebody else, or was cut short.
func readControl(conn net.Conn, token string, ch chan<- attachRawControl, done <-chan struct{}) {
	defer conn.Close()
	go func() {
		<-done
		conn.Close() //nolint:errcheck
	}()
	s := &rawSession{control: token}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), 1<<16)
	for sc.Scan() {
		line := sc.Bytes()
		n, ctl, whole := s.controlAt(line)
		if n == 0 || !whole || n != len(line) {
			continue
		}
		select {
		case ch <- ctl:
		case <-done:
			return
		}
	}
}

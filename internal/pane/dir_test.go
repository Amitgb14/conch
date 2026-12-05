package pane

import (
	"strings"
	"testing"
)

func TestDirOf(t *testing.T) {
	me := thisHost()
	short, _, _ := strings.Cut(me, ".")
	for _, c := range []struct {
		what, num, data, want string
		ok                    bool
	}{
		{"no host", "7", "file:///Users/a/conch", "/Users/a/conch", true},
		{"localhost", "7", "file://localhost/tmp", "/tmp", true},
		{"LOCALHOST", "7", "file://LOCALHOST/tmp", "/tmp", true},
		{"this machine", "7", "file://" + me + "/w", "/w", me != ""},
		{"this machine, short name", "7", "file://" + short + ".lan/w", "/w", short != ""},
		{"spaces, percent-encoded", "7", "file:///Users/a/My%20Projects/x", "/Users/a/My Projects/x", true},
		{"cleaned", "7", "file:///a/b/../c/", "/a/c", true},
		{"root", "7", "file:///", "/", true},
		{"unicode", "7", "file:///tmp/caf%C3%A9", "/tmp/café", true},
		{"another machine (ssh)", "7", "file://busybox-not-this-host/home/a", "", false},
		{"not a file URL", "7", "https://example.com/a", "", false},
		{"kitty's own scheme", "7", "kitty-shell-cwd://localhost/a", "", false},
		{"no path", "7", "file://localhost", "", false},
		{"relative", "7", "file:a/b", "", false},
		{"empty", "7", "", "", false},
		{"malformed escape", "7", "file:///a%zz", "", false},
		{"control character", "7", "file:///a%1b%5d0;x", "", false},
		{"newline", "7", "file:///a%0Ab", "", false},
		{"overlong", "7", "file:///" + strings.Repeat("a", maxDir), "", false},
		{"a title, not a folder", "2", "file:///a", "", false},
		{"OSC 77", "77", "file:///a", "", false},
	} {
		got, ok := dirOf(oscSeq{num: c.num, data: c.data})
		if ok != c.ok || got != c.want {
			t.Errorf("%s: dirOf(%q) = %q, %v; want %q, %v", c.what, c.data, got, ok, c.want, c.ok)
		}
	}
}

// A shell that reports its folder as it cds: the last report is kept, a
// report split across two reads still counts, and another machine's is
// left alone.
func TestReportedDirFromAShell(t *testing.T) {
	p := startShell(t)
	if d := p.ReportedDir(); d != "" {
		t.Fatalf("before any report: %q", d)
	}
	p.SendText(`printf '\033]7;file://localhost/first\007'; echo said-1`+"\n", false)
	waitScreen(t, p, "said-1")
	waitFor(t, "first report", func() bool { return p.ReportedDir() == "/first" })

	// Split in two writes, with a pause between, so the reader sees two chunks.
	p.SendText(`printf '\033]7;file:///sec'; sleep 0.2; printf 'ond%%20dir\033\\'; echo said-2`+"\n", false)
	waitScreen(t, p, "said-2")
	waitFor(t, "second report", func() bool { return p.ReportedDir() == "/second dir" })

	p.SendText(`printf '\033]7;file://elsewhere-not-here/remote\007'; echo said-3`+"\n", false)
	waitScreen(t, p, "said-3")
	if d := p.ReportedDir(); d != "/second dir" {
		t.Fatalf("after another machine's report: %q, want the last of this one's", d)
	}
}

// The reported folder survives a reload, since the shell will not say it
// again until it next cds; a snapshot from an older server has none.
func TestReportedDirSurvivesReload(t *testing.T) {
	p := startShell(t)
	p.SendText(`printf '\033]7;file:///kept\007'; echo said`+"\n", false)
	waitScreen(t, p, "said")
	waitFor(t, "report", func() bool { return p.ReportedDir() == "/kept" })

	snap, ptmx, err := p.Detach()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Dir != "/kept" {
		t.Fatalf("snapshot Dir = %q", snap.Dir)
	}
	q, err := Adopt(snap, a5Dup(t, p, ptmx))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	if d := q.ReportedDir(); d != "/kept" {
		t.Fatalf("after reload: %q", d)
	}

	r := startShell(t)
	snap, ptmx, err = r.Detach()
	if err != nil {
		t.Fatal(err)
	}
	snap.Dir = "" // as an older server writes it
	o, err := Adopt(snap, a5Dup(t, r, ptmx))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(o.Close)
	if d := o.ReportedDir(); d != "" {
		t.Fatalf("from an older snapshot: %q", d)
	}
}

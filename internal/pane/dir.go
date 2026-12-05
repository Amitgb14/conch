package pane

import (
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"unicode"
)

// maxDir is the longest folder kept from a report.
const maxDir = 4096

// thisHost is the machine's name, which a shell puts in its OSC 7 report.
var thisHost = sync.OnceValue(func() string {
	h, _ := os.Hostname()
	return h
})

// dirOf is the folder an OSC 7 report names (`file://HOST/PATH`, the way
// a shell says where it has cd'd to), if the sequence is one and the
// folder is on this machine. A shell ssh'd elsewhere reports its own
// host's folder, which is no folder here, so that is not taken; neither
// is anything that is not an absolute path or carries a control
// character, since clients draw it.
func dirOf(seq oscSeq) (string, bool) {
	if seq.num != "7" || seq.data == "" || len(seq.data) > maxDir {
		return "", false
	}
	u, err := url.Parse(seq.data)
	if err != nil || u.Scheme != "file" || !localHost(u.Host) {
		return "", false
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") || strings.ContainsFunc(p, unicode.IsControl) {
		return "", false
	}
	return path.Clean(p), true
}

// localHost says whether a report's host is this machine: none,
// localhost, or this machine's name, whole or before its first dot (zsh's
// $HOST is one, `hostname` the other).
func localHost(h string) bool {
	if h == "" || strings.EqualFold(h, "localhost") {
		return true
	}
	me := thisHost()
	if me == "" {
		return false
	}
	short := func(s string) string { s, _, _ = strings.Cut(s, "."); return s }
	return strings.EqualFold(h, me) || strings.EqualFold(short(h), short(me))
}

// ReportedDir is the folder the program last said it is in (OSC 7), ""
// when it has said none. The server asks the system first; this is for a
// build that cannot (detect.ErrDirUnsupported).
func (p *Pane) ReportedDir() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reportedDir
}

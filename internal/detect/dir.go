package detect

import "errors"

// ErrDirUnsupported is a build that cannot ask the system where a process
// is: macOS without cgo, since proc_pidinfo is only reached through it. A
// pane's folder then comes from what its shell reports (OSC 7), if anything.
var ErrDirUnsupported = errors.New("detect: this build cannot read a process's folder")

// ProcessDir is the folder process pid is working in now — where a shell
// has cd'd to, or where the agent started in it runs — read from the
// system, so it needs nothing of the shell's configuration.
func ProcessDir(pid int) (string, error) {
	if pid <= 0 {
		return "", errors.New("detect: no process")
	}
	return processDir(pid)
}

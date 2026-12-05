//go:build darwin && cgo

package detect

/*
#include <libproc.h>
#include <string.h>
#include <sys/proc_info.h>

// cwd_of copies process pid's current folder into buf; -1 when it cannot
// be read (it has ended, or is another user's).
static int cwd_of(int pid, char *buf, int n) {
	struct proc_vnodepathinfo vpi;
	if (proc_pidinfo(pid, PROC_PIDVNODEPATHINFO, 0, &vpi, sizeof(vpi)) != (int)sizeof(vpi)) {
		return -1;
	}
	strlcpy(buf, vpi.pvi_cdir.vip_path, n);
	return 0;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

func processDir(pid int) (string, error) {
	var buf [C.MAXPATHLEN]C.char
	if C.cwd_of(C.int(pid), &buf[0], C.int(len(buf))) != 0 {
		return "", fmt.Errorf("detect: cannot read the folder of process %d", pid)
	}
	dir := C.GoString((*C.char)(unsafe.Pointer(&buf[0])))
	if dir == "" {
		return "", fmt.Errorf("detect: process %d has no folder", pid)
	}
	return dir, nil
}

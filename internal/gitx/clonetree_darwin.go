package gitx

import (
	"errors"

	"golang.org/x/sys/unix"
)

// osCloneTree is clonefile(2) on the folder: APFS clones a whole hierarchy
// in one call.
func osCloneTree(src, dst string) error {
	err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EXDEV) {
		return ErrNoClone
	}
	return err
}

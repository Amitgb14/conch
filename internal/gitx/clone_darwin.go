package gitx

import (
	"errors"

	"golang.org/x/sys/unix"
)

// osCloneFile is APFS's clonefile(2). Another filesystem (HFS+, a network
// share, FAT) answers ENOTSUP, and a different volume EXDEV.
func osCloneFile(src, dst string) error {
	err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EXDEV) {
		return ErrNoClone
	}
	return err
}

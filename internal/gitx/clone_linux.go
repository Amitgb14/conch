package gitx

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// osCloneFile is the FICLONE ioctl — a reflink, as cp --reflink makes — on
// Btrfs, XFS, bcachefs and the like. ext4 and tmpfs answer EOPNOTSUPP or
// EINVAL, and a different filesystem EXDEV; the empty file made for the
// attempt is removed again.
func osCloneFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm())
	if err != nil {
		return err
	}
	err = unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EXDEV) || errors.Is(err, unix.ENOTTY) {
			return ErrNoClone
		}
		return err
	}
	// The mode asked for at creation went through the umask.
	return os.Chmod(dst, st.Mode().Perm())
}

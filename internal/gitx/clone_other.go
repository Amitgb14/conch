//go:build !darwin && !linux

package gitx

func osCloneFile(src, dst string) error { return errNoClone }

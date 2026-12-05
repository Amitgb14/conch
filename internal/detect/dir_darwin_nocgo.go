//go:build darwin && !cgo

package detect

func processDir(int) (string, error) { return "", ErrDirUnsupported }

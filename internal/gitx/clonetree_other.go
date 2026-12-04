//go:build !darwin

package gitx

// osCloneTree clones a file at a time; Linux has no call for a folder.
func osCloneTree(src, dst string) error { return cloneTreeWalk(src, dst) }

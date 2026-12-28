//go:build !windows

package atomicfile

func isTransientRenameErr(error) bool {
	return false
}

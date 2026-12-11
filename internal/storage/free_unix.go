//go:build linux || darwin

package storage

import (
	"errors"
	"syscall"
)

// freeBytes reports the space available to the current user on the volume
// holding path.
func freeBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	// Field types differ between linux/arm and darwin; convert both.
	return uint64(st.Bavail) * uint64(st.Bsize), true
}

func isNoSpace(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.EFBIG)
}

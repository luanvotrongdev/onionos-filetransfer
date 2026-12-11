//go:build !linux && !darwin && !windows

package storage

import (
	"errors"
	"syscall"
)

func freeBytes(string) (uint64, bool) { return 0, false }

func isNoSpace(err error) bool { return errors.Is(err, syscall.ENOSPC) }

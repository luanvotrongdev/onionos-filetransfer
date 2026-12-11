//go:build linux || darwin

package platform

import "syscall"

// sysSync asks the kernel to write everything out. The device's SD card is
// FAT32 and users pull it without unmounting.
func sysSync() { syscall.Sync() }

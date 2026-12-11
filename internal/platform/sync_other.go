//go:build !linux && !darwin

package platform

// sysSync is a no-op here; each uploaded file is already flushed before it is
// moved into place.
func sysSync() {}

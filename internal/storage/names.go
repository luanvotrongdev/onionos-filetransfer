package storage

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxFileSize is the largest file FAT32 can hold. The device's SD card is
// always FAT32, and the same limit is applied everywhere so a check on a
// desktop behaves like the device.
const MaxFileSize = 4<<30 - 1

// TmpDirName is the directory under the root that holds uploads in progress.
const TmpDirName = ".filetransfer-tmp"

const maxNameUnits = 255 // FAT long-name limit, in UTF-16 code units

// ValidName reports whether a single path component can be created on FAT32.
// Names are rejected, never rewritten: a silently renamed ROM or save file is
// worse than a clear error.
func ValidName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if !utf8.ValidString(name) {
		return false
	}
	if last := name[len(name)-1]; last == '.' || last == ' ' {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			return false
		}
	}
	return len(utf16.Encode([]rune(name))) <= maxNameUnits
}

// splitPath turns a client path ("/Roms/GBA", "Roms//GBA/") into its
// components. It never resolves "." or "..": any such component is an error.
// With strict, every component must also pass ValidName; without, the path
// may name things that already exist with unusual names.
func splitPath(p string, strict bool) ([]string, error) {
	if !utf8.ValidString(p) || strings.ContainsRune(p, 0) {
		return nil, ErrBadName
	}
	var parts []string
	for _, c := range strings.Split(p, "/") {
		if c == "" {
			continue
		}
		if c == "." || c == ".." || strings.ContainsRune(c, '\\') {
			return nil, ErrBadName
		}
		if strict && !ValidName(c) {
			return nil, ErrBadName
		}
		parts = append(parts, c)
	}
	if len(parts) > 0 && strings.EqualFold(parts[0], TmpDirName) {
		return nil, ErrBadName
	}
	return parts, nil
}

// rel is the path handed to os.Root: "." for the root itself.
func rel(parts []string) string {
	if len(parts) == 0 {
		return "."
	}
	return strings.Join(parts, "/")
}

// display is the path shown to the client: always absolute, "/" for the root.
func display(parts []string) string {
	return "/" + strings.Join(parts, "/")
}

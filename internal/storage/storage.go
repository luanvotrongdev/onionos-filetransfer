// Package storage is the only code that touches the upload destination. All
// access goes through an os.Root, so a path supplied by a browser can never
// reach outside the root directory.
package storage

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	ErrBadName  = errors.New("name not allowed on the SD card")
	ErrExists   = errors.New("file already exists")
	ErrConflict = errors.New("a file and a folder have the same name")
	ErrTooBig   = errors.New("file is larger than 4 GB")
	ErrNotFound = errors.New("folder not found")
	ErrNoSpace  = errors.New("not enough free space")
	ErrShort    = errors.New("upload ended before the whole file arrived")
)

// MaxEntries caps a directory listing; ROM folders can hold many thousands of
// files and the page only needs enough to navigate.
const MaxEntries = 2000

type Store struct {
	root   *os.Root
	path   string
	tmpDir string

	mu  sync.Mutex
	seq uint64
}

type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

type Listing struct {
	Path      string  `json:"path"`
	Parent    string  `json:"parent"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated"`
}

// Open confines a Store to rootPath and clears leftovers of an earlier run
// that was cut short (power loss, SD card pulled).
func Open(rootPath string) (*Store, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		root.Close()
		return nil, err
	}
	s := &Store{root: root, path: rootPath, tmpDir: TmpDirName + "/" + hex.EncodeToString(suffix[:])}
	if err := root.RemoveAll(TmpDirName); err != nil {
		root.Close()
		return nil, fmt.Errorf("clear temporary folder: %w", err)
	}
	if err := root.MkdirAll(s.tmpDir, 0o755); err != nil {
		root.Close()
		return nil, fmt.Errorf("create temporary folder: %w", err)
	}
	return s, nil
}

// Close removes the temporary folder. Call it only after every Upload has
// been committed or aborted.
func (s *Store) Close() error {
	err := s.root.RemoveAll(TmpDirName)
	if cerr := s.root.Close(); err == nil {
		err = cerr
	}
	return err
}

// Free returns the free space under the root, if the OS can tell.
func (s *Store) Free() (uint64, bool) {
	return freeBytes(s.path)
}

// hidden names are kept out of listings: OnionOS and Miyoo system folders at
// the top level, and dot-entries everywhere.
func hidden(name string, top bool) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	if top {
		switch strings.ToLower(name) {
		case "miyoo", "system volume information":
			return true
		}
	}
	return false
}

// List returns the folders and files directly inside p.
func (s *Store) List(p string) (*Listing, error) {
	parts, err := splitPath(p, false)
	if err != nil {
		return nil, err
	}
	f, err := s.root.Open(rel(parts))
	if err != nil {
		return nil, mapErr(err)
	}
	defer f.Close()

	l := &Listing{Path: display(parts), Entries: []Entry{}}
	if len(parts) > 0 {
		l.Parent = display(parts[:len(parts)-1])
	}
	for {
		batch, err := f.ReadDir(256)
		for _, de := range batch {
			if hidden(de.Name(), len(parts) == 0) {
				continue
			}
			if !de.IsDir() && !de.Type().IsRegular() {
				continue
			}
			if len(l.Entries) >= MaxEntries {
				l.Truncated = true
				break
			}
			l.Entries = append(l.Entries, Entry{Name: de.Name(), Dir: de.IsDir()})
		}
		if l.Truncated || errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, mapErr(err)
		}
	}
	sort.Slice(l.Entries, func(i, j int) bool {
		a, b := l.Entries[i], l.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return l, nil
}

// MkdirAll creates p and any missing parents.
func (s *Store) MkdirAll(p string) error {
	parts, err := splitPath(p, true)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return nil
	}
	return s.mkdirAll(parts)
}

func (s *Store) mkdirAll(parts []string) error {
	if len(parts) == 0 {
		return nil
	}
	if err := s.root.MkdirAll(rel(parts), 0o755); err != nil {
		if s.underFile(parts, err) {
			return ErrConflict
		}
		return mapErr(err)
	}
	return nil
}

// underFile reports whether err, from an operation on parts, means that one
// of its parent folders is really a file. Linux says so with ENOTDIR, which
// mapErr already turns into ErrConflict. Windows reports the same case as
// "path not found", indistinguishable from a path that does not exist yet
// (Go matches that error to both fs.ErrNotExist and ENOTDIR), so there the
// parents are looked at, nearest first.
func (s *Store) underFile(parts []string, err error) bool {
	if runtime.GOOS != "windows" || !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	for i := len(parts) - 1; i > 0; i-- {
		fi, err := s.root.Lstat(rel(parts[:i]))
		if err == nil {
			return !fi.IsDir()
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return false
}

// Status values returned by Check.
const (
	StatusOK       = "ok"
	StatusExists   = "exists"
	StatusBadName  = "bad-name"
	StatusTooBig   = "too-big"
	StatusConflict = "conflict"
)

type CheckEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Dir  bool   `json:"dir"`
}

// Check reports, for each entry under dest, whether it can be uploaded as is.
// It is the place where skip/overwrite and naming problems are found, before
// any bytes are sent.
func (s *Store) Check(dest string, entries []CheckEntry) ([]string, error) {
	base, err := splitPath(dest, true)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = s.checkOne(base, e)
	}
	return out, nil
}

func (s *Store) checkOne(base []string, e CheckEntry) string {
	sub, err := splitPath(e.Path, true)
	if err != nil || len(sub) == 0 {
		return StatusBadName
	}
	if !e.Dir && (e.Size < 0 || e.Size > MaxFileSize) {
		return StatusTooBig
	}
	parts := append(append([]string{}, base...), sub...)
	fi, err := s.root.Lstat(rel(parts))
	switch {
	case err == nil:
		if fi.IsDir() != e.Dir {
			return StatusConflict
		}
		if e.Dir {
			return StatusOK
		}
		return StatusExists
	case s.underFile(parts, err):
		return StatusConflict
	case errors.Is(err, fs.ErrNotExist):
		return StatusOK
	// After ErrNotExist: on Windows "path not found" also matches ENOTDIR.
	case errors.Is(err, syscall.ENOTDIR):
		return StatusConflict
	default:
		return StatusBadName
	}
}

// Upload is a file being received. It lives in the temporary folder until
// Commit moves it into place, so a cancelled or failed transfer never leaves
// a partial file where a complete one is expected.
type Upload struct {
	s         *Store
	f         *os.File
	tmp       string
	parts     []string
	size      int64
	written   int64
	overwrite bool
	done      bool
}

// Create starts receiving a file of exactly size bytes at p.
func (s *Store) Create(p string, size int64, overwrite bool) (*Upload, error) {
	parts, err := splitPath(p, true)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, ErrBadName
	}
	if size < 0 || size > MaxFileSize {
		return nil, ErrTooBig
	}
	if err := s.checkTarget(parts, overwrite); err != nil {
		return nil, err
	}
	if free, ok := s.Free(); ok && uint64(size) > free {
		return nil, ErrNoSpace
	}
	if err := s.mkdirAll(parts[:len(parts)-1]); err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.seq++
	tmp := fmt.Sprintf("%s/%d.part", s.tmpDir, s.seq)
	s.mu.Unlock()

	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, mapErr(err)
	}
	return &Upload{s: s, f: f, tmp: tmp, parts: parts, size: size, overwrite: overwrite}, nil
}

func (s *Store) checkTarget(parts []string, overwrite bool) error {
	fi, err := s.root.Lstat(rel(parts))
	switch {
	case err == nil && fi.IsDir():
		return ErrConflict
	case err == nil && !overwrite:
		return ErrExists
	case s.underFile(parts, err):
		return ErrConflict
	case err == nil, errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return mapErr(err)
	}
}

func (u *Upload) Write(p []byte) (int, error) {
	if u.written+int64(len(p)) > u.size {
		return 0, fmt.Errorf("more data than the declared %d bytes", u.size)
	}
	n, err := u.f.Write(p)
	u.written += int64(n)
	if err != nil {
		return n, mapErr(err)
	}
	return n, nil
}

// Commit flushes the file to the card and moves it into place. FAT has no
// journal: without the flush, a power cut could leave a file of the right
// size filled with garbage, which a later "skip existing" would trust.
func (u *Upload) Commit(mtime time.Time) error {
	if u.done {
		return errors.New("upload already finished")
	}
	if u.written != u.size {
		u.Abort()
		return ErrShort
	}
	u.done = true
	err := u.f.Sync()
	if cerr := u.f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = u.s.checkTarget(u.parts, u.overwrite)
	}
	if err == nil {
		err = u.s.root.Rename(u.tmp, rel(u.parts))
	}
	if err != nil {
		u.s.root.Remove(u.tmp)
		return mapErr(err)
	}
	if !mtime.IsZero() {
		// Best effort: FAT keeps local time at 2-second resolution.
		_ = u.s.root.Chtimes(rel(u.parts), mtime, mtime)
	}
	return nil
}

// Abort discards the partial file. Safe to call after Commit.
func (u *Upload) Abort() {
	if u.done {
		return
	}
	u.done = true
	u.f.Close()
	u.s.root.Remove(u.tmp)
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrBadName), errors.Is(err, ErrExists), errors.Is(err, ErrConflict),
		errors.Is(err, ErrTooBig), errors.Is(err, ErrNoSpace), errors.Is(err, ErrShort):
		return err
	case isNoSpace(err):
		return ErrNoSpace
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, syscall.ENOTDIR), errors.Is(err, fs.ErrExist), errors.Is(err, syscall.EISDIR):
		return ErrConflict
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENAMETOOLONG):
		return ErrBadName
	}
	return err
}

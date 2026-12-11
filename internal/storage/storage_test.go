package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	// The root sits one level down so a successful escape would be visible
	// in the parent.
	parent := t.TempDir()
	root := filepath.Join(parent, "sd")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, root
}

func put(t *testing.T, s *Store, path, body string, overwrite bool) error {
	t.Helper()
	u, err := s.Create(path, int64(len(body)), overwrite)
	if err != nil {
		return err
	}
	if _, err := u.Write([]byte(body)); err != nil {
		u.Abort()
		return err
	}
	return u.Commit(time.Time{})
}

func tmpFiles(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	filepath.WalkDir(filepath.Join(root, TmpDirName), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = append(found, p)
		}
		return nil
	})
	return found
}

func TestValidName(t *testing.T) {
	good := []string{"a", "Pokémon (USA).gba", "日本語", ".hidden", " leading space", strings.Repeat("x", 255)}
	bad := []string{"", ".", "..", "a/b", `a\b`, "a:b", "a*b", "a?b", `a"b`, "a<b", "a>b", "a|b",
		"trailing.", "trailing ", "tab\tname", "nul\x00name", "\xff\xfe", strings.Repeat("x", 256)}
	for _, n := range good {
		if !ValidName(n) {
			t.Errorf("ValidName(%q) = false, want true", n)
		}
	}
	for _, n := range bad {
		if ValidName(n) {
			t.Errorf("ValidName(%q) = true, want false", n)
		}
	}
}

func TestTraversalIsRejected(t *testing.T) {
	s, root := newStore(t)
	for _, p := range []string{"../escape.txt", "a/../../escape.txt", "/..", "a/./b", `..\escape.txt`, "a/..", TmpDirName + "/x", strings.ToUpper(TmpDirName) + "/x"} {
		if err := put(t, s, p, "x", true); !errors.Is(err, ErrBadName) {
			t.Errorf("Create(%q) err = %v, want ErrBadName", p, err)
		}
		if err := s.MkdirAll(p); !errors.Is(err, ErrBadName) {
			t.Errorf("MkdirAll(%q) err = %v, want ErrBadName", p, err)
		}
	}
	if _, err := s.List("../"); !errors.Is(err, ErrBadName) {
		t.Errorf("List(../) err = %v, want ErrBadName", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); err == nil {
		t.Fatal("a file was written outside the root")
	}
}

func TestSymlinkCannotEscape(t *testing.T) {
	s, root := newStore(t)
	outside := filepath.Join(filepath.Dir(root), "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := put(t, s, "link/evil.txt", "x", true); err == nil {
		t.Error("write through an escaping symlink succeeded")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.txt")); err == nil {
		t.Fatal("a file was written outside the root through a symlink")
	}
}

func TestWriteCreatesParentsAndCleansUp(t *testing.T) {
	s, root := newStore(t)
	mtime := time.Date(2020, 5, 17, 10, 30, 0, 0, time.UTC)

	u, err := s.Create("/Roms/GBA/game.gba", 5, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Roms", "GBA", "game.gba")); err == nil {
		t.Fatal("file is visible at its destination before Commit")
	}
	if err := u.Commit(mtime); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(root, "Roms", "GBA", "game.gba"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("content = %q, %v", got, err)
	}
	fi, _ := os.Stat(filepath.Join(root, "Roms", "GBA", "game.gba"))
	if !fi.ModTime().Equal(mtime) {
		t.Errorf("mtime = %v, want %v", fi.ModTime(), mtime)
	}
	if left := tmpFiles(t, root); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func TestExistingFile(t *testing.T) {
	s, root := newStore(t)
	if err := put(t, s, "a.txt", "first", false); err != nil {
		t.Fatal(err)
	}
	if err := put(t, s, "a.txt", "second", false); !errors.Is(err, ErrExists) {
		t.Fatalf("second write err = %v, want ErrExists", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "first" {
		t.Fatalf("content changed without overwrite: %q", got)
	}
	if err := put(t, s, "a.txt", "second", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "second" {
		t.Fatalf("content after overwrite = %q", got)
	}
}

func TestFileFolderConflicts(t *testing.T) {
	s, _ := newStore(t)
	if err := s.MkdirAll("dir"); err != nil {
		t.Fatal(err)
	}
	if err := put(t, s, "file", "x", false); err != nil {
		t.Fatal(err)
	}
	if err := put(t, s, "dir", "x", true); !errors.Is(err, ErrConflict) {
		t.Errorf("file over folder err = %v, want ErrConflict", err)
	}
	if err := put(t, s, "file/child.txt", "x", true); !errors.Is(err, ErrConflict) {
		t.Errorf("file under a file err = %v, want ErrConflict", err)
	}
	if err := s.MkdirAll("file/sub"); !errors.Is(err, ErrConflict) {
		t.Errorf("folder under a file err = %v, want ErrConflict", err)
	}
}

func TestShortAndAbortedUploadsLeaveNothing(t *testing.T) {
	s, root := newStore(t)

	u, err := s.Create("short.bin", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	u.Write([]byte("only4"))
	if err := u.Commit(time.Time{}); !errors.Is(err, ErrShort) {
		t.Errorf("Commit of short upload err = %v, want ErrShort", err)
	}

	u, err = s.Create("aborted.bin", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	u.Write([]byte("abc"))
	u.Abort()
	u.Abort() // idempotent

	u, err = s.Create("long.bin", 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Write([]byte("too long")); err == nil {
		t.Error("writing more than the declared size succeeded")
	}
	u.Abort()

	for _, name := range []string{"short.bin", "aborted.bin", "long.bin"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s exists after a failed upload", name)
		}
	}
	if left := tmpFiles(t, root); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func TestTooBig(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.Create("huge.iso", MaxFileSize+1, false); !errors.Is(err, ErrTooBig) {
		t.Errorf("err = %v, want ErrTooBig", err)
	}
}

func TestOpenClearsStaleTemp(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, TmpDirName, "old")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(stale, "1.part"), []byte("junk"), 0o644)

	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("stale temporary folder survived Open")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, TmpDirName)); err == nil {
		t.Error("temporary folder survived Close")
	}
}

func TestList(t *testing.T) {
	s, root := newStore(t)
	for _, d := range []string{"Roms/GBA", "App", "miyoo", ".tmp_update"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "autorun.inf"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "Roms", "list.txt"), nil, 0o644)

	l, err := s.List("/")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range l.Entries {
		names = append(names, e.Name)
	}
	if got, want := strings.Join(names, ","), "App,Roms,autorun.inf"; got != want {
		t.Errorf("root entries = %s, want %s", got, want)
	}
	if l.Path != "/" || l.Parent != "" {
		t.Errorf("root path/parent = %q/%q", l.Path, l.Parent)
	}

	l, err = s.List("Roms//GBA/")
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != "/Roms/GBA" || l.Parent != "/Roms" {
		t.Errorf("path/parent = %q/%q", l.Path, l.Parent)
	}
	if _, err := s.List("/nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing folder err = %v, want ErrNotFound", err)
	}
}

func TestCheck(t *testing.T) {
	s, _ := newStore(t)
	s.MkdirAll("dest/sub")
	put(t, s, "dest/have.txt", "x", false)
	put(t, s, "dest/afile", "x", false)

	got, err := s.Check("/dest", []CheckEntry{
		{Path: "new.txt", Size: 1},
		{Path: "have.txt", Size: 1},
		{Path: "sub", Dir: true},
		{Path: "sub", Size: 1},
		{Path: "afile", Dir: true},
		{Path: "afile/inner.txt", Size: 1},
		{Path: "bad:name.txt", Size: 1},
		{Path: "../up.txt", Size: 1},
		{Path: "big.iso", Size: MaxFileSize + 1},
		{Path: "deep/new/tree/f.txt", Size: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{StatusOK, StatusExists, StatusOK, StatusConflict, StatusConflict, StatusConflict,
		StatusBadName, StatusBadName, StatusTooBig, StatusOK}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Check =\n %v, want\n %v", got, want)
	}
	if _, err := s.Check("/bad|dest", nil); !errors.Is(err, ErrBadName) {
		t.Errorf("bad dest err = %v, want ErrBadName", err)
	}
}

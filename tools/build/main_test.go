package main

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteZip(t *testing.T) {
	base := t.TempDir()
	appDir := filepath.Join(base, "App", appName)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		binName:       "binary",
		"launch.sh":   "#!/bin/sh\n",
		"config.json": "{}",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(appDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	zipPath := filepath.Join(base, appName+".zip")
	if err := writeZip(zipPath, base, "App"); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	want := map[string]fs.FileMode{
		"App/":                         fs.ModeDir | 0o755,
		"App/FileTransfer/":            fs.ModeDir | 0o755,
		"App/FileTransfer/" + binName:  0o755,
		"App/FileTransfer/launch.sh":   0o755,
		"App/FileTransfer/config.json": 0o644,
	}
	got := map[string]bool{}
	for _, f := range zr.File {
		mode, ok := want[f.Name]
		if !ok {
			t.Errorf("unexpected entry %q", f.Name)
			continue
		}
		got[f.Name] = true
		if f.Mode() != mode {
			t.Errorf("%s: mode %v, want %v", f.Name, f.Mode(), mode)
		}
		if f.Mode().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != files[filepath.Base(f.Name)] {
			t.Errorf("%s: body %q", f.Name, body)
		}
	}
	for name := range want {
		if !got[name] {
			t.Errorf("missing entry %q", name)
		}
	}

	// No temporary file may be left behind next to the zip.
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("base holds %d entries, want App and the zip", len(entries))
	}
}

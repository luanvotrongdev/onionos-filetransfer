// Command build is the project's only build entry point. It needs nothing
// but Go, so the same commands work from sh, cmd.exe and PowerShell; there is
// no Makefile, because make on Windows runs recipes through cmd.exe, which has
// no "VAR=value cmd" syntax and no cp, chmod, rm or zip.
//
//	go run ./tools/build test      # go vet + go test
//	go run ./tools/build run       # run here against ./sandbox (desktop platform)
//	go run ./tools/build device    # dist/App/FileTransfer/
//	go run ./tools/build package   # device, then dist/FileTransfer.zip
//	go run ./tools/build desktop   # dist/desktop/ binaries
//	go run ./tools/build clean     # remove dist/
//
// Arguments after "test" go to go test, and after "run" to the app:
//
//	go run ./tools/build test -run TestFolderRoundTrip ./internal/server
//	go run ./tools/build run --pin 123456
package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
)

const (
	appName = "FileTransfer"
	binName = "filetransfer"
	pkg     = "./cmd/filetransfer"
	dist    = "dist"
)

// appFiles are copied from app/<appName>/ next to the device binary.
var appFiles = []string{"config.json", "launch.sh", "icon.png"}

// executables get mode 0755 on disk and in the zip. Decided by name, because
// files written on Windows carry no execute bit to copy.
var executables = map[string]bool{binName: true, "launch.sh": true}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	target, extra := os.Args[1], os.Args[2:]
	if len(extra) > 0 && target != "test" && target != "run" {
		usage()
	}
	var err error
	if err = chdirModuleRoot(); err == nil {
		switch target {
		case "test":
			err = test(extra)
		case "run":
			err = run(extra)
		case "device":
			err = device()
		case "package":
			err = packageZip()
		case "desktop":
			err = desktop()
		case "clean":
			err = os.RemoveAll(dist)
		default:
			usage()
		}
	}
	if err != nil {
		// A failed child has already printed why; pass its exit code on.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "build:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: go run ./tools/build <target>

  test [go test args]   vet and test everything on this machine
  run [app flags]       run here against ./sandbox, standing in for the device
  device                cross-compile for the Miyoo Mini Plus into dist/App/FileTransfer
  package               device, then dist/FileTransfer.zip for the SD card
  desktop               standalone macOS, Windows and Linux binaries in dist/desktop
  clean                 remove dist`)
	os.Exit(2)
}

// goCmd runs the go tool attached to this terminal.
func goCmd(args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// test vets and tests the module. Extra arguments replace the default
// "./..." so a single package or test can be selected.
func test(extra []string) error {
	if err := goCmd("vet", "./..."); err != nil {
		return err
	}
	if len(extra) == 0 {
		extra = []string{"./..."}
	}
	return goCmd(append([]string{"test"}, extra...)...)
}

// run starts the app on this machine with the desktop platform. Ctrl+C
// reaches the app directly from the terminal; this process ignores it so it
// stays alive until the app has cleaned up and exited.
func run(extra []string) error {
	signal.Ignore(os.Interrupt)
	args := []string{"run", pkg, "--platform", "desktop", "--root", "sandbox"}
	return goCmd(append(args, extra...)...)
}

// chdirModuleRoot moves to the directory holding go.mod, so relative paths
// work whichever directory the command was started from.
func chdirModuleRoot() error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return os.Chdir(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("go.mod not found; run from inside the repository")
		}
		dir = parent
	}
}

// goBuild builds the app for one target with cgo off and release flags.
func goBuild(goos, goarch, goarm, out string) error {
	fmt.Printf("go build %s/%s -> %s\n", goos, goarch, out)
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", out, pkg)
	// Later entries override earlier ones, so these win over the caller's env.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	if goarm != "" {
		cmd.Env = append(cmd.Env, "GOARM="+goarm)
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// device builds for the Miyoo Mini Plus and assembles the app folder.
func device() error {
	out := filepath.Join(dist, "App", appName)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	if err := goBuild("linux", "arm", "7", filepath.Join(out, binName)); err != nil {
		return err
	}
	for _, name := range appFiles {
		if err := copyFile(filepath.Join("app", appName, name), filepath.Join(out, name)); err != nil {
			return err
		}
	}
	for name := range executables {
		if err := os.Chmod(filepath.Join(out, name), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// packageZip builds the device folder and zips it so that it unpacks onto
// the SD card root as App/<appName>.
func packageZip() error {
	if err := device(); err != nil {
		return err
	}
	zipPath := filepath.Join(dist, appName+".zip")
	if err := writeZip(zipPath, dist, "App"); err != nil {
		return err
	}
	fmt.Println("wrote", zipPath)
	return nil
}

// desktop builds standalone binaries for checking the app without the device.
func desktop() error {
	out := filepath.Join(dist, "desktop")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	targets := []struct{ goos, goarch, file string }{
		{"darwin", "arm64", binName + "-macos-arm64"},
		{"darwin", "amd64", binName + "-macos-amd64"},
		{"windows", "amd64", binName + "-windows-amd64.exe"},
		{"linux", "amd64", binName + "-linux-amd64"},
	}
	for _, t := range targets {
		if err := goBuild(t.goos, t.goarch, "", filepath.Join(out, t.file)); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// writeZip zips the tree base/sub into zipPath, naming entries relative to
// base with "/" separators on every OS. Entries are marked Unix-created so
// unzip on the device applies the modes. The zip is written to a temporary
// file and renamed into place, so a failed run never leaves a partial zip.
func writeZip(zipPath, base, sub string) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(zipPath), ".zip-*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()

	zw := zip.NewWriter(tmp)
	walkErr := filepath.WalkDir(filepath.Join(base, sub), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = path.Clean(filepath.ToSlash(rel))
		switch {
		case d.IsDir():
			hdr.Name += "/"
			hdr.Method = zip.Store
			hdr.SetMode(fs.ModeDir | 0o755)
		case executables[d.Name()]:
			hdr.Method = zip.Deflate
			hdr.SetMode(0o755)
		default:
			hdr.Method = zip.Deflate
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil || d.IsDir() {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	})
	if walkErr != nil {
		return walkErr
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), zipPath)
}

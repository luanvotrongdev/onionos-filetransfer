package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"onionos-filetransfer/internal/platform"
	"onionos-filetransfer/internal/storage"
)

var web = fstest.MapFS{"index.html": {Data: []byte("<title>File Transfer</title>")}}

func start(t *testing.T, ctx context.Context, f *platform.Fake, mutate func(*Config)) <-chan error {
	t.Helper()
	cfg := Config{Platform: f, Addr: "127.0.0.1:0", PIN: "123456", Web: web, Logf: t.Logf}
	if mutate != nil {
		mutate(&cfg)
	}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg) }()
	return done
}

// waitShown returns the "url pin" of the n-th time the session screen came up.
func waitShown(t *testing.T, f *platform.Fake, n int) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		shown, errs, _, _, _ := f.Snapshot()
		if len(shown) >= n {
			return shown[n-1]
		}
		if len(errs) > 0 {
			t.Fatalf("error shown instead of session: %v", errs)
		}
		if time.Now().After(deadline) {
			t.Fatalf("session screen shown %d times, want %d", len(shown), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func wait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func TestSessionLifecycle(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sd")
	f := platform.NewFake(root)
	done := start(t, context.Background(), f, nil)

	url, pin, _ := strings.Cut(waitShown(t, f, 1), " ")
	if pin != "123456" || !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("shown url=%q pin=%q", url, pin)
	}
	resp, err := http.Get(url + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(root, storage.TmpDirName)); err != nil {
		t.Errorf("temporary folder missing while serving: %v", err)
	}

	// Dismissed by accident: "keep running" brings the screen back.
	f.Dismiss <- struct{}{}
	f.Stop <- false
	if again := waitShown(t, f, 2); again != url+" "+pin {
		t.Errorf("second screen shows %q", again)
	}
	if resp, err := http.Get(url + "/"); err != nil {
		t.Errorf("server down after 'keep running': %v", err)
	} else {
		resp.Body.Close()
	}

	f.Dismiss <- struct{}{}
	f.Stop <- true
	if err := wait(t, done); err != nil {
		t.Fatalf("Run = %v", err)
	}

	_, errs, synced, awake, released := f.Snapshot()
	if len(errs) != 0 {
		t.Errorf("errors shown: %v", errs)
	}
	if synced == 0 {
		t.Error("storage was not flushed on exit")
	}
	if !awake || !released {
		t.Errorf("keep-awake taken=%v released=%v", awake, released)
	}
	if _, err := http.Get(url + "/"); err == nil {
		t.Error("server still answering after stop")
	}
	if _, err := os.Stat(filepath.Join(root, storage.TmpDirName)); err == nil {
		t.Error("temporary folder left behind")
	}
}

func TestSignalStopsWithoutAsking(t *testing.T) {
	f := platform.NewFake(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	done := start(t, ctx, f, nil)
	waitShown(t, f, 1)

	cancel()
	if err := wait(t, done); err != nil {
		t.Fatalf("Run after cancel = %v", err)
	}
	_, errs, synced, _, released := f.Snapshot()
	if len(errs) != 0 || synced == 0 || !released {
		t.Errorf("errs=%v synced=%d released=%v", errs, synced, released)
	}
}

func TestPreflightFailure(t *testing.T) {
	f := platform.NewFake(t.TempDir())
	f.PreflightErr = errors.New("Wi-Fi is turned off.")
	err := wait(t, start(t, context.Background(), f, nil))
	if err == nil {
		t.Fatal("Run succeeded despite failed preflight")
	}
	shown, errs, _, awake, _ := f.Snapshot()
	if len(shown) != 0 || len(errs) != 1 || errs[0] != "Wi-Fi is turned off." {
		t.Errorf("shown=%v errs=%v", shown, errs)
	}
	if awake {
		t.Error("keep-awake taken although nothing is served")
	}
}

func TestNoAddress(t *testing.T) {
	f := platform.NewFake(t.TempDir())
	f.AddrErr = errors.New("Not connected to a Wi-Fi network.")
	if err := wait(t, start(t, context.Background(), f, nil)); err == nil {
		t.Fatal("Run succeeded without an address")
	}
	_, errs, _, _, released := f.Snapshot()
	if len(errs) != 1 || !released {
		t.Errorf("errs=%v released=%v", errs, released)
	}
}

func TestPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	root := t.TempDir()
	f := platform.NewFake(root)
	err = wait(t, start(t, context.Background(), f, func(c *Config) { c.Addr = l.Addr().String() }))
	if err == nil {
		t.Fatal("Run succeeded on a port that is taken")
	}
	_, errs, _, _, _ := f.Snapshot()
	if len(errs) != 1 || !strings.Contains(errs[0], "Cannot start the server") {
		t.Errorf("errs = %v", errs)
	}
	if _, err := os.Stat(filepath.Join(root, storage.TmpDirName)); err == nil {
		t.Error("temporary folder left behind after failing to start")
	}
}

func TestServerFailureEndsSession(t *testing.T) {
	f := platform.NewFake(t.TempDir())
	serveErr := make(chan error, 1)
	done := make(chan error, 1)
	go func() { done <- session(context.Background(), f, "http://127.0.0.1:1", "000000", serveErr) }()
	waitShown(t, f, 1)

	// The server dies while the screen is up and nobody touches the device.
	serveErr <- errors.New("listener closed")
	err := wait(t, done)
	if err == nil || !strings.Contains(err.Error(), "The server stopped") {
		t.Fatalf("session = %v", err)
	}
}

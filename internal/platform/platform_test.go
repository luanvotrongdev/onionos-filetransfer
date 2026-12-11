package platform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// stub writes an executable shell script standing in for one of Onion's
// helper programs.
func stub(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the device helpers are stubbed with shell scripts")
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func testOnion(t *testing.T) (*Onion, string) {
	t.Helper()
	dir := t.TempDir()
	o := NewOnion()
	o.ModelFile = filepath.Join(dir, "deviceModel")
	o.StayAwake = filepath.Join(dir, "stay_awake")
	o.Root = dir
	o.IPWait = 50 * time.Millisecond
	o.JSONVal = stub(t, dir, "jsonval", `echo 1`)
	// The stubs record their arguments one per line, then exit with the
	// code found in <name>.code (default 0).
	record := `for a in "$@"; do printf '%s\n' "$a"; done > "$0.args"; exit $(cat "$0.code" 2>/dev/null || echo 0)`
	o.InfoPanel = stub(t, dir, "infoPanel", record)
	o.Prompt = stub(t, dir, "prompt", record)
	os.WriteFile(o.ModelFile, []byte("354"), 0o644)
	return o, dir
}

func args(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path + ".args")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func TestOnionPreflight(t *testing.T) {
	o, dir := testOnion(t)
	if err := o.Preflight(); err != nil {
		t.Fatalf("Wi-Fi model with Wi-Fi on: %v", err)
	}

	os.WriteFile(o.ModelFile, []byte("283"), 0o644)
	if err := o.Preflight(); err == nil || !strings.Contains(err.Error(), "Miyoo Mini Plus") {
		t.Errorf("model without Wi-Fi: err = %v", err)
	}
	os.Remove(o.ModelFile)
	if err := o.Preflight(); err == nil {
		t.Error("missing model file accepted")
	}

	os.WriteFile(o.ModelFile, []byte("354\n"), 0o644)
	o.JSONVal = stub(t, dir, "jsonval-off", `echo 0`)
	if err := o.Preflight(); err == nil || !strings.Contains(err.Error(), "Wi-Fi is turned off") {
		t.Errorf("Wi-Fi off: err = %v", err)
	}
}

func TestOnionShowSession(t *testing.T) {
	o, _ := testOnion(t)
	const url, pin = "http://192.168.100.200:8686", "123456"

	for _, code := range []string{"0", "255"} { // A, or B/MENU
		os.WriteFile(o.InfoPanel+".code", []byte(code), 0o644)
		if err := o.ShowSession(context.Background(), url, pin); err != nil {
			t.Errorf("infoPanel exit %s: %v", code, err)
		}
	}
	got := args(t, o.InfoPanel)
	if len(got) != 4 || got[0] != "--title" || got[1] != "File Transfer" || got[2] != "--message" {
		t.Fatalf("infoPanel args = %q", got)
	}
	msg := got[3]
	if !strings.Contains(msg, url) || !strings.Contains(msg, pin) {
		t.Errorf("message lacks URL or PIN: %q", msg)
	}
	if !strings.Contains(msg, `\n`) || strings.Contains(msg, "\n") {
		t.Errorf("message must use literal backslash-n line breaks: %q", msg)
	}
	if len(msg) >= 255 {
		t.Errorf("message is %d bytes; infoPanel cuts it at 255", len(msg))
	}

	os.WriteFile(o.InfoPanel+".code", []byte("1"), 0o644)
	if err := o.ShowSession(context.Background(), url, pin); err == nil {
		t.Error("infoPanel failure not reported")
	}
	o.InfoPanel = "/nonexistent/infoPanel"
	if err := o.ShowSession(context.Background(), url, pin); err == nil {
		t.Error("missing infoPanel not reported")
	}
}

func TestOnionShowSessionCancel(t *testing.T) {
	o, dir := testOnion(t)
	marker := filepath.Join(dir, "terminated")
	// Like the real program: stays up until a button or SIGTERM.
	o.InfoPanel = stub(t, dir, "infoPanel-blocking",
		`trap 'echo yes > "`+marker+`"; exit 0' TERM; echo up > "`+marker+`.started"; while :; do sleep 0.05; done`)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- o.ShowSession(ctx, "http://10.0.0.2:8686", "000000") }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker + ".started"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stub never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ShowSession did not return after cancel")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the panel was not asked to exit with SIGTERM (it would leave the screen in a bad state)")
	}
}

func TestOnionConfirmStop(t *testing.T) {
	o, _ := testOnion(t)
	for code, want := range map[string]bool{"0": false, "1": true, "255": false} {
		os.WriteFile(o.Prompt+".code", []byte(code), 0o644)
		got, err := o.ConfirmStop(context.Background())
		if err != nil || got != want {
			t.Errorf("prompt exit %s: stop = %v, %v; want %v", code, got, err, want)
		}
	}
	got := args(t, o.Prompt)
	want := []string{"-r", "-m", "Stop file transfer?", "Keep running", "Stop"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("prompt args = %q, want %q", got, want)
	}
}

func TestOnionKeepAwakeAndAddr(t *testing.T) {
	o, _ := testOnion(t)
	release := o.KeepAwake()
	if _, err := os.Stat(o.StayAwake); err != nil {
		t.Error("stay-awake flag not created")
	}
	release()
	if _, err := os.Stat(o.StayAwake); err == nil {
		t.Error("stay-awake flag not removed")
	}

	o.lookup = func(...string) (netip.Addr, bool) { return netip.Addr{}, false }
	if _, err := o.LANAddr(); err == nil {
		t.Error("no address, but LANAddr succeeded")
	}
	calls := 0
	want := netip.MustParseAddr("192.168.1.77")
	o.IPWait = 5 * time.Second
	o.lookup = func(names ...string) (netip.Addr, bool) {
		calls++
		if strings.Join(names, ",") != "wlan0,wlan1" {
			t.Errorf("looked at interfaces %v", names)
		}
		return want, calls > 1 // Wi-Fi still connecting on the first try
	}
	if got, err := o.LANAddr(); err != nil || got != want {
		t.Errorf("LANAddr = %v, %v", got, err)
	}
}

func TestOnionShowError(t *testing.T) {
	o, _ := testOnion(t)
	o.ShowError("line one\nline two")
	if got := args(t, o.InfoPanel); got[3] != `line one\nline two` {
		t.Errorf("message = %q", got[3])
	}
}

func TestDesktop(t *testing.T) {
	in, feed := io.Pipe()
	var out bytes.Buffer
	d := &Desktop{In: in, Out: &out, Err: io.Discard}

	if err := d.Preflight(); err != nil {
		t.Fatal(err)
	}
	if addr, err := d.LANAddr(); err != nil || !addr.Is4() {
		t.Errorf("LANAddr = %v, %v", addr, err)
	}

	go feed.Write([]byte("\n"))
	if err := d.ShowSession(context.Background(), "http://127.0.0.1:8686", "654321"); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "http://127.0.0.1:8686") || !strings.Contains(s, "654321") {
		t.Errorf("output lacks URL or PIN: %q", s)
	}

	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, "\n": false, "n\n": false} {
		go feed.Write([]byte(answer))
		got, err := d.ConfirmStop(context.Background())
		if err != nil || got != want {
			t.Errorf("answer %q: stop = %v, %v; want %v", answer, got, err, want)
		}
	}

	// With no terminal, only cancellation ends the session.
	feed.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := d.ShowSession(ctx, "u", "p"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ShowSession without input: err = %v, want deadline exceeded", err)
	}
}

func TestSelect(t *testing.T) {
	if p, err := Select("desktop"); err != nil || p.Name() != "desktop" {
		t.Errorf("Select(desktop) = %v, %v", p, err)
	}
	if p, err := Select("onion"); err != nil || p.Name() != "onion" {
		t.Errorf("Select(onion) = %v, %v", p, err)
	}
	if _, err := Select("playstation"); err == nil {
		t.Error("unknown platform accepted")
	}
}

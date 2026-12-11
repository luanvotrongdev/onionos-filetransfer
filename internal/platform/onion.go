package platform

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Onion drives the real device through the files and helper programs that
// OnionOS provides. Every path and command is a field so the behaviour can be
// tested off-device with stand-ins.
type Onion struct {
	ModelFile string   // holds the device model id
	WifiModel string   // model id of the Wi-Fi capable device
	JSONVal   string   // prints a key of the system settings
	InfoPanel string   // Onion's message panel
	Prompt    string   // Onion's option picker
	StayAwake string   // flag file that keeps keymon from hibernating
	Root      string   // SD card mount point
	Ifaces    []string // Wi-Fi client and hotspot interfaces
	IPWait    time.Duration
	Title     string

	// lookup finds the address; replaced in tests.
	lookup func(names ...string) (netip.Addr, bool)
}

func NewOnion() *Onion {
	return &Onion{
		ModelFile: "/tmp/deviceModel",
		WifiModel: "354",
		JSONVal:   "/customer/app/jsonval",
		InfoPanel: "infoPanel",
		Prompt:    "prompt",
		StayAwake: "/tmp/stay_awake",
		Root:      "/mnt/SDCARD",
		Ifaces:    []string{"wlan0", "wlan1"},
		IPWait:    15 * time.Second,
		Title:     "File Transfer",
		lookup:    ifaceAddr,
	}
}

func (o *Onion) Name() string        { return "onion" }
func (o *Onion) DefaultRoot() string { return o.Root }

func (o *Onion) Preflight() error {
	model, err := os.ReadFile(o.ModelFile)
	if err != nil || strings.TrimSpace(string(model)) != o.WifiModel {
		return errors.New("This app needs Wi-Fi, which only the Miyoo Mini Plus has.")
	}
	out, err := exec.Command(o.JSONVal, "wifi").Output()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		return errors.New("Wi-Fi is turned off. Turn it on in Settings, then open this app again.")
	}
	return nil
}

// LANAddr waits for the interface to get an address, since Wi-Fi may still be
// connecting when the app is opened.
func (o *Onion) LANAddr() (netip.Addr, error) {
	deadline := time.Now().Add(o.IPWait)
	for {
		if addr, ok := o.lookup(o.Ifaces...); ok {
			return addr, nil
		}
		if !time.Now().Before(deadline) {
			return netip.Addr{}, errors.New("Not connected to a Wi-Fi network. Connect in Settings, then open this app again.")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (o *Onion) KeepAwake() func() {
	if f, err := os.Create(o.StayAwake); err == nil {
		f.Close()
	}
	return func() { os.Remove(o.StayAwake) }
}

// ShowSession runs infoPanel, which draws the text and exits when A, B or
// MENU is pressed (exit code 0 or 255). infoPanel cuts its message at 255
// bytes and turns a literal backslash-n into a line break.
func (o *Onion) ShowSession(ctx context.Context, url, pin string) error {
	msg := fmt.Sprintf(`On your PC, open\n%s\n \nPIN: %s\n \nPress A to stop`, url, pin)
	return o.panel(ctx, msg)
}

// ConfirmStop runs prompt, whose exit code is the index of the chosen option.
func (o *Onion) ConfirmStop(ctx context.Context) (bool, error) {
	code, err := o.run(ctx, o.Prompt, "-r", "-m", "Stop file transfer?", "Keep running", "Stop")
	if err != nil {
		return false, err
	}
	return code == 1, nil
}

func (o *Onion) ShowError(msg string) {
	msg = strings.ReplaceAll(msg, "\n", `\n`)
	_ = o.panel(context.Background(), msg)
}

func (o *Onion) Sync() { sysSync() }

func (o *Onion) panel(ctx context.Context, msg string) error {
	code, err := o.run(ctx, o.InfoPanel, "--title", o.Title, "--message", msg)
	if err != nil {
		return err
	}
	if code != 0 && code != 255 {
		return fmt.Errorf("%s exited with code %d", o.InfoPanel, code)
	}
	return nil
}

// run starts a helper and waits for it. On cancellation it sends SIGTERM,
// which Onion's SDL programs handle by restoring the screen before exiting.
func (o *Onion) run(ctx context.Context, name string, args ...string) (int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second

	err := cmd.Run()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 0, err
	}
	return 0, nil
}

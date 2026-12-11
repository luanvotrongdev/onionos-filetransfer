package platform

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"sync"
)

// Desktop runs the app in a terminal on macOS, Windows or Linux. It stands in
// for the device so the server and web page can be checked without it.
type Desktop struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer

	once  sync.Once
	lines chan string // closed when In reaches EOF
}

func NewDesktop() *Desktop {
	return &Desktop{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
}

func (d *Desktop) Name() string        { return "desktop" }
func (d *Desktop) Preflight() error    { return nil }
func (d *Desktop) DefaultRoot() string { return "sandbox" }
func (d *Desktop) KeepAwake() func()   { return func() {} }
func (d *Desktop) Sync()               {}

func (d *Desktop) LANAddr() (netip.Addr, error) {
	if addr, ok := ifaceAddr(); ok {
		return addr, nil
	}
	return netip.AddrFrom4([4]byte{127, 0, 0, 1}), nil
}

func (d *Desktop) ShowSession(ctx context.Context, url, pin string) error {
	fmt.Fprintf(d.Out, "\nFile Transfer\n  Open on your PC: %s\n  PIN:             %s\n\nPress Enter to stop.\n", url, pin)
	select {
	case _, ok := <-d.input():
		if !ok {
			// No terminal to read from: only a signal can stop us.
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Desktop) ConfirmStop(ctx context.Context) (bool, error) {
	fmt.Fprint(d.Out, "Stop file transfer? [y/N] ")
	select {
	case line, ok := <-d.input():
		if !ok {
			return true, nil
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes", nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (d *Desktop) ShowError(msg string) {
	fmt.Fprintln(d.Err, "File Transfer:", msg)
}

// input starts a single reader over In. Reads cannot be cancelled, so one
// goroutine owns the reader and everything else selects on the channel.
func (d *Desktop) input() <-chan string {
	d.once.Do(func() {
		d.lines = make(chan string)
		go func() {
			defer close(d.lines)
			sc := bufio.NewScanner(d.In)
			for sc.Scan() {
				d.lines <- sc.Text()
			}
		}()
	})
	return d.lines
}

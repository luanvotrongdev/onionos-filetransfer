package platform

import (
	"context"
	"errors"
	"net/netip"
	"sync"
)

// Fake is a scripted Platform for tests. Each ShowSession call waits for a
// value on Dismiss; each ConfirmStop call takes the next answer from Stop.
type Fake struct {
	PreflightErr error
	RootDir      string
	Addr         netip.Addr
	AddrErr      error

	Dismiss chan struct{} // send to dismiss the session screen
	Stop    chan bool     // answers for ConfirmStop

	mu       sync.Mutex
	Shown    []string // "url pin" per ShowSession call
	Errors   []string
	Synced   int
	Awake    bool
	Released bool
}

func NewFake(root string) *Fake {
	return &Fake{
		RootDir: root,
		Addr:    netip.AddrFrom4([4]byte{127, 0, 0, 1}),
		Dismiss: make(chan struct{}),
		Stop:    make(chan bool),
	}
}

func (f *Fake) Name() string        { return "fake" }
func (f *Fake) Preflight() error    { return f.PreflightErr }
func (f *Fake) DefaultRoot() string { return f.RootDir }

func (f *Fake) LANAddr() (netip.Addr, error) { return f.Addr, f.AddrErr }

func (f *Fake) KeepAwake() func() {
	f.mu.Lock()
	f.Awake = true
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.Released = true
		f.mu.Unlock()
	}
}

func (f *Fake) ShowSession(ctx context.Context, url, pin string) error {
	f.mu.Lock()
	f.Shown = append(f.Shown, url+" "+pin)
	f.mu.Unlock()
	select {
	case <-f.Dismiss:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *Fake) ConfirmStop(ctx context.Context) (bool, error) {
	select {
	case stop, ok := <-f.Stop:
		if !ok {
			return false, errors.New("no more answers")
		}
		return stop, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (f *Fake) ShowError(msg string) {
	f.mu.Lock()
	f.Errors = append(f.Errors, msg)
	f.mu.Unlock()
}

func (f *Fake) Sync() {
	f.mu.Lock()
	f.Synced++
	f.mu.Unlock()
}

// Snapshot returns copies of the recorded calls.
func (f *Fake) Snapshot() (shown, errs []string, synced int, awake, released bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Shown...), append([]string(nil), f.Errors...), f.Synced, f.Awake, f.Released
}

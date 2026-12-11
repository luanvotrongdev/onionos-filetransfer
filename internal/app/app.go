// Package app runs one file-transfer session from start to finish. It knows
// nothing about the machine it runs on; everything device-specific goes
// through platform.Platform.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"syscall"

	"onionos-filetransfer/internal/auth"
	"onionos-filetransfer/internal/platform"
	"onionos-filetransfer/internal/server"
	"onionos-filetransfer/internal/storage"
)

type Config struct {
	Platform platform.Platform
	Root     string // empty: the platform's default
	Addr     string // listen address, e.g. ":8686"
	PIN      string // empty: a random one
	Web      fs.FS
	Logf     func(format string, args ...any)
}

// Run serves until the user stops the session on the device, the server
// fails, or ctx is cancelled. Problems the user can act on are shown through
// the platform before Run returns them.
func Run(ctx context.Context, cfg Config) error {
	p := cfg.Platform
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	fail := func(err error) error {
		p.ShowError(err.Error())
		return err
	}

	if err := p.Preflight(); err != nil {
		return fail(err)
	}
	release := p.KeepAwake()
	defer release()

	root := cfg.Root
	if root == "" {
		root = p.DefaultRoot()
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fail(fmt.Errorf("Cannot use folder %s: %v", root, err))
	}
	store, err := storage.Open(root)
	if err != nil {
		return fail(fmt.Errorf("Cannot use folder %s: %v", root, err))
	}
	// Deferred calls run last-in first-out: remove the temporary folder,
	// then flush everything to the card.
	defer p.Sync()
	defer store.Close()

	addr, err := p.LANAddr()
	if err != nil {
		return fail(err)
	}
	pin := cfg.PIN
	if pin == "" {
		if pin, err = auth.NewPIN(); err != nil {
			return fail(err)
		}
	}

	l, err := net.Listen("tcp", cfg.Addr)
	if errors.Is(err, syscall.EADDRINUSE) {
		return fail(fmt.Errorf("Cannot start the server: %s is already in use by another program.", cfg.Addr))
	}
	if err != nil {
		return fail(fmt.Errorf("Cannot start the server on %s: %v", cfg.Addr, err))
	}
	port := l.Addr().(*net.TCPAddr).Port
	url := "http://" + net.JoinHostPort(addr.String(), strconv.Itoa(port))

	srv := server.New(server.Config{
		Store: store,
		Auth:  auth.New(pin),
		Web:   cfg.Web,
		Sync:  p.Sync,
		Logf:  cfg.Logf,
	})
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(l) }()
	cfg.Logf("serving %s on %s (platform %s)", root, url, p.Name())

	runErr := session(ctx, p, url, pin, serveErr)

	// Uploads must be finished or aborted before the deferred store.Close
	// removes the temporary folder.
	srv.Shutdown()

	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return fail(runErr)
	}
	return nil
}

// session keeps the URL and PIN on screen until the user confirms stopping.
// The screen runs in its own goroutine so a server failure or a signal is
// noticed while it is up.
func session(ctx context.Context, p platform.Platform, url, pin string, serveErr <-chan error) error {
	for {
		showCtx, cancel := context.WithCancel(ctx)
		shown := make(chan error, 1)
		go func() { shown <- p.ShowSession(showCtx, url, pin) }()

		select {
		case err := <-shown:
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return fmt.Errorf("Cannot show the connection details: %v", err)
			}
		case err := <-serveErr:
			cancel()
			<-shown
			if err == nil {
				err = errors.New("stopped unexpectedly")
			}
			return fmt.Errorf("The server stopped: %v", err)
		case <-ctx.Done():
			cancel()
			<-shown
			return ctx.Err()
		}

		stop, err := p.ConfirmStop(ctx)
		if err != nil || stop {
			if errors.Is(err, context.Canceled) {
				return err
			}
			return nil
		}
	}
}

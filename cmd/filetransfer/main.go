// Command filetransfer receives folders from a PC over the local network.
//
// On an OnionOS device it is started by launch.sh and uses the device's own
// screen helpers. On macOS, Windows or Linux it runs in a terminal against a
// sandbox folder, so the server and the web page can be checked without the
// device.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"onionos-filetransfer/internal/app"
	"onionos-filetransfer/internal/platform"
	"onionos-filetransfer/web"
)

func main() {
	var (
		platformName = flag.String("platform", "auto", "where this is running: auto, onion or desktop")
		root         = flag.String("root", "", "folder that receives uploads (default: the SD card on the device, ./sandbox on a desktop)")
		addr         = flag.String("addr", ":8686", "address to listen on")
		pin          = flag.String("pin", "", "use this PIN instead of a random one (for testing)")
		verbose      = flag.Bool("v", false, "log server activity to stderr")
	)
	flag.Parse()

	p, err := platform.Select(*platformName)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	logf := func(string, ...any) {}
	if *verbose {
		logf = log.New(os.Stderr, "filetransfer: ", log.LstdFlags).Printf
	}

	// keymon sends SIGTERM when the device is powered off.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err = app.Run(ctx, app.Config{
		Platform: p,
		Root:     *root,
		Addr:     *addr,
		PIN:      *pin,
		Web:      web.FS,
		Logf:     logf,
	})
	if err != nil {
		// The platform has already shown the reason to the user.
		logf("%v", err)
		os.Exit(1)
	}
}

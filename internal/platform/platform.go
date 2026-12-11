// Package platform hides everything that differs between the OnionOS device
// and a desktop machine, so the rest of the app can be run and checked on
// macOS, Windows or Linux without the handheld.
package platform

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
)

// Platform is the only way the app touches the machine it runs on, apart from
// plain file and network I/O.
type Platform interface {
	// Name identifies the implementation ("onion", "desktop", "fake").
	Name() string
	// Preflight reports why the app cannot serve right now, in words that can
	// be shown to the user. nil means go ahead.
	Preflight() error
	// DefaultRoot is the directory uploads may land in when none is given.
	DefaultRoot() string
	// LANAddr is the address a PC on the same network should connect to.
	LANAddr() (netip.Addr, error)
	// KeepAwake stops the machine from sleeping until release is called.
	KeepAwake() (release func())
	// ShowSession shows the URL and PIN and blocks until the user dismisses
	// it (nil) or ctx is cancelled (ctx.Err()).
	ShowSession(ctx context.Context, url, pin string) error
	// ConfirmStop asks whether to stop serving.
	ConfirmStop(ctx context.Context) (bool, error)
	// ShowError tells the user why the app is giving up.
	ShowError(msg string)
	// Sync flushes written data to the storage medium.
	Sync()
}

// OnionMarker exists only on a device running OnionOS.
const OnionMarker = "/mnt/SDCARD/.tmp_update"

// Select returns the platform for name: "onion", "desktop", or "auto", which
// picks onion when OnionMarker exists.
func Select(name string) (Platform, error) {
	switch name {
	case "onion":
		return NewOnion(), nil
	case "desktop":
		return NewDesktop(), nil
	case "", "auto":
		if _, err := os.Stat(OnionMarker); err == nil {
			return NewOnion(), nil
		}
		return NewDesktop(), nil
	}
	return nil, fmt.Errorf("unknown platform %q (want auto, onion or desktop)", name)
}

// ifaceAddr returns the first usable IPv4 address. With names it looks only
// at those interfaces, in order; without, at every interface that is up and
// not a loopback, preferring private (LAN) addresses.
func ifaceAddr(names ...string) (netip.Addr, bool) {
	var ifaces []net.Interface
	if len(names) > 0 {
		for _, n := range names {
			if ifc, err := net.InterfaceByName(n); err == nil {
				ifaces = append(ifaces, *ifc)
			}
		}
	} else {
		ifaces, _ = net.Interfaces()
	}

	var fallback netip.Addr
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipnet.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if !addr.Is4() || addr.IsLinkLocalUnicast() {
				continue
			}
			if addr.IsPrivate() {
				return addr, true
			}
			if !fallback.IsValid() {
				fallback = addr
			}
		}
	}
	return fallback, fallback.IsValid()
}

# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this repository is

An OnionOS application (OnionOS = custom firmware for the Miyoo Mini / Mini Plus handhelds). The app is a Go HTTP server, bootstrapped by a `sh` launcher, that runs on the device and lets another PC on the same LAN pick a destination directory on the device and send a folder to it recursively.

**State as of this file's creation: no implementation exists yet.** The repo contains only the `Onion/` submodule. There is no `go.mod`, no build script, and no tests. Do not assume any layout or command beyond what is written here; when the first code lands, update this file with the real build/test commands.

## The `Onion/` submodule is reference material only

`Onion/` is a shallow submodule of https://github.com/OnionUI/Onion.git. It exists so the firmware's conventions can be read locally. Never edit it, never build it, and do not import anything from it — this app ships as a standalone package that is copied onto the SD card, not as a patch to Onion.

After a fresh clone: `git submodule update --init --depth 1`

Where to look inside it:

- `Onion/static/packages/App/*/App/*/` — every stock app's `config.json` + `launch.sh`. The canonical examples of app packaging.
- `Onion/static/build/.tmp_update/runtime.sh` — the main loop that launches apps (`launch_main_ui` → `launch_game`).
- `Onion/static/build/.tmp_update/script/network/update_networking.sh` — how the firmware starts/stops its own network services, checks Wi-Fi, and reads the IP.
- `Onion/src/infoPanel`, `Onion/src/prompt`, `Onion/src/pressMenu2Kill` — small on-device UI/helper binaries a launcher script can call.
- `Onion/website/docs/07-apps/03-network-features` — user-facing docs for the built-in network services.

## How OnionOS runs an app (constraints the design must respect)

- An app is a directory at `/mnt/SDCARD/App/<Name>/` containing `config.json` (`label`, `icon`, `launch`, `description`) and the script named by `launch` (always `launch.sh` in stock apps). Icons are referenced as `../../Icons/Default/app/<x>.png` or an absolute `/mnt/SDCARD/...` path.
- Launching is not a fork from the menu. MainUI writes the command to `/tmp/cmd_to_run.sh` and **exits**; `runtime.sh` then runs that command in the foreground and relaunches MainUI when it returns. Consequences:
  - While `launch.sh` runs, the app owns the screen and input; nothing else draws. The launcher must show something (the URL to open on the PC) and must provide a way to quit.
  - When `launch.sh` returns, the user is back in the menu. A server that should stop on exit must be killed by the launcher; a server meant to outlive the app must be backgrounded deliberately.
  - Exit codes ≥128 (other than 143 and 255) make `runtime.sh` show a "Fatal error occurred" panel, so exit cleanly.
- Environment set by `runtime.sh` and inherited by the launcher: `PATH` includes `/mnt/SDCARD/.tmp_update/bin`, `LD_LIBRARY_PATH` includes the Onion/Miyoo lib dirs. Stock launchers conventionally define `sysdir=/mnt/SDCARD/.tmp_update` and `cd` before running.
- Shell is BusyBox `sh`. Write POSIX sh, no bashisms, and prefer the tools the stock scripts already use (`pgrep`, `killall`, `ifconfig`, `awk`, `sed`).
- UI building blocks available from sh without writing any graphics code: `infoPanel --title … --message … [--auto|--persistent]`, `prompt`, and `st -q -e sh <script>` (terminal emulator used by the OTA updater to show script output). `pressMenu2Kill <name>` kills a process when MENU is pressed.
- `touch /tmp/stay_awake` stops `keymon` from hibernating the device during a long operation; remove it on exit (see the FFplay, GMU and OTA launchers).
- Logging convention: source `$sysdir/script/log.sh` after setting `logfile`; it only writes when `$sysdir/config/.logging` exists.

## Network facts

- Only the Miyoo Mini Plus has Wi-Fi (`/tmp/deviceModel` contains `354`; the original Mini is `283`). The app should fail gracefully on a 283 or when Wi-Fi is off.
- Wi-Fi state: `/customer/app/jsonval wifi` returns `1`/`0`. Client interface is `wlan0`; hotspot mode uses `wlan1`. The firmware reads the address with `ifconfig wlan0 | grep 'inet addr:' | cut -d: -f2 | cut -d' ' -f1`.
- Ports already taken by stock services when enabled in Tweaks: 21 (bftpd), 22 (dropbear), 23 (telnetd), 80 (filebrowser HTTP file server), 445 (smbd). Pick a different port.
- `runtime.sh` kills `dropbear bftpd filebrowser telnetd smbd` when a game starts (unless `.keepServicesAlive` is set). A process with another name is not in that list — if this app's server is ever left running in the background, it must manage its own lifetime.
- The SD card is the only sizeable writable storage and is mounted at `/mnt/SDCARD` (FAT32/exFAT: no symlinks, no Unix permissions, case-insensitive names, 4 GB file limit on FAT32). Uploaded paths must be confined to it; treat client-supplied paths as untrusted and reject traversal.

## Building for the device

The device is a 32-bit ARM Cortex-A7 (armhf, hard-float, NEON) running Linux. Onion's own C code uses the `aemiii91/miyoomini-toolchain` Docker image, but this project does not need it: build a static pure-Go binary, exactly like the `filebrowser` binary Onion already ships (`statically linked, Go BuildID`).

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o <output> <package>
```

Keep `CGO_ENABLED=0` — linking against the device's libc would require Onion's Docker cross toolchain. This rules out cgo dependencies (e.g. SDL bindings, cgo SQLite). The device has very little RAM, shared with everything else: stream uploads to disk rather than buffering them.

Because the server is plain Go with no device-specific syscalls, it should also build and run natively on the dev machine (`go run`, `go test ./...`, `go test ./<pkg> -run <TestName>`) so that everything except the launcher script can be developed and tested without hardware.

## Deploying

Copy the app directory (binary + `launch.sh` + `config.json` + icon) to `/mnt/SDCARD/App/<Name>/` — via SD card reader, or over the network using Onion's own FTP/SSH/HTTP/Samba services if they are enabled in Tweaks → Network. The app appears in the Apps list after returning to the main menu.

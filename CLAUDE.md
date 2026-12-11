# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this repository is

An OnionOS application (OnionOS = custom firmware for the Miyoo Mini / Mini Plus handhelds). Opening the app on the device starts an HTTP server; a PC on the same LAN opens the shown URL in a browser, enters the PIN shown on the device, picks a destination folder on the SD card and uploads a local folder recursively. Uploads only (PC → device); the server runs only while the app is open.

One pure-Go binary with the web page embedded, bootstrapped by a POSIX `sh` launcher. No cgo, no third-party modules, no JS build step.

## Commands

```bash
go run ./tools/build test       # go vet ./... && go test ./...
go run ./tools/build run        # run on this machine against ./sandbox (desktop platform)
go run ./tools/build device     # cross-compile for the device into dist/App/FileTransfer/
go run ./tools/build desktop    # standalone macOS / Windows / Linux binaries in dist/desktop/
go run ./tools/build package    # dist/FileTransfer.zip, unzips onto the SD card root
go run ./tools/build clean      # remove dist/
```

`tools/build` is the only build entry point: a stdlib-only Go program, so Go is the single requirement and the commands are identical in sh, cmd.exe and PowerShell. There is deliberately no Makefile (make on Windows runs recipes through `cmd.exe`, which has no `VAR=x cmd`, `cp`, `rm` or `zip`); add new build steps to `tools/build`, not to shell scripts. The zip is written with `/` separators and Unix modes (0755 for `filetransfer` and `launch.sh`) on every OS.

Arguments after `test` go to `go test`, and after `run` to the app: `go run ./tools/build test -run TestFolderRoundTrip ./internal/server`, `go run ./tools/build run --pin 123456` (also `--addr`, `--root`, `-v`). Plain `go test ./internal/server -run TestFolderRoundTrip` works too. `scripts/run.sh` / `scripts\run.cmd` are older shortcuts for the same `run`.

The device build is `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7`. Keep cgo off: linking the device's libc would need Onion's Docker toolchain. After changing anything OS-specific, also run `GOOS=windows go build ./...` — Windows is a supported check platform but is only ever compiled here, never run.

## Architecture

```
cmd/filetransfer   flags, signal handling; picks the platform and calls app.Run
internal/app       one session from start to stop; platform-agnostic
internal/platform  Platform interface + onion, desktop, fake implementations
internal/server    routes, guard middleware, upload handler
internal/storage   all file access, confined to the root; FAT32 rules
internal/auth      PIN, sessions, lockout
web/               index.html, app.js, style.css (go:embed)
app/FileTransfer/  config.json, launch.sh, icon.png — the on-device package
tools/build        the build command: test, run, device, desktop, package, clean (not part of the app)
```

**The platform layer is the central design rule.** Everything that differs between the handheld and a desktop goes through `platform.Platform` (preflight checks, default root, LAN address, keep-awake, showing the URL/PIN, the stop confirmation, error display, sync). `onion` implements it by running Onion's own `infoPanel` and `prompt` binaries and touching its flag files; `desktop` uses the terminal; `fake` is scripted for tests. Nothing outside `internal/platform` may reference device paths or helper programs. Plain OS differences that are not about the device (free disk space, `sync`, disk-full errors) are split by build tag next to their users instead (`storage/free_*.go`, `platform/sync_*.go`).

This is why `launch.sh` is only a bootstrap: the Go process is the parent of the on-screen helpers, so it notices a server failure while the panel is up and needs no ready-file or flag-file handshake with the shell.

**Session flow** (`app.Run`): preflight → keep-awake → open store → find address → listen → loop { show URL+PIN; when dismissed, confirm stop } → `server.Shutdown` (aborts in-flight uploads and waits for them) → deferred `store.Close` (removes the temp folder) → `Sync`.

**Upload path** — the parts that are easy to break:

- The page settles skip/overwrite, bad names, size and free space through `POST /api/check` *before* sending. A `PUT` rejected before its body is read reaches a browser as a network error, not a status, so the status codes on `PUT /api/files` are only a safety net.
- `server.New` sets ordinary timeouts, but `handleUpload` uses its own copy loop that moves the read deadline before every read (`http.ResponseController`). `WriteTimeout` is armed when headers are read, so without this any upload longer than the timeout could not be answered. Do not replace the loop with `io.Copy`.
- `storage.Upload` writes into `/.filetransfer-tmp/<random>/`, fsyncs, then renames into place. The fsync is deliberate: FAT has no journal, and a power cut could otherwise leave a right-sized file of garbage that "skip existing" would later trust.
- All paths go through `os.Root`; `storage.splitPath` rejects `.`/`..` rather than resolving them. FAT32 name rules and the 4 GiB − 1 limit are enforced on every platform so desktop checks match the device. Names are rejected, never rewritten.
- `server.guard` requires `Host` to be an IP literal (or `localhost`) and state-changing requests to carry `Origin == http://<Host>`. The page is plain HTTP on a LAN IP, so the browser's usual cross-site protections (and `http.CrossOriginProtection`) do not apply; this is the defence against other sites open on the PC and DNS rebinding. Never add CORS headers.

**Web page**: vanilla JS in one file. Folder selection uses `<input webkitdirectory>` and drag-and-drop via `webkitGetAsEntry()` (entries must be collected synchronously in the drop handler; `readEntries` returns batches and must be looped). `showDirectoryPicker` is unavailable because a plain-HTTP LAN origin is not a secure context. Uploads use `XMLHttpRequest` because `fetch` has no upload progress. The CSP is `default-src 'self'`: no inline scripts or styles.

## Testing

- Go tests cover every package natively; the onion platform is tested with stub shell scripts standing in for `infoPanel`/`prompt`/`jsonval` (skipped on Windows).
- Browser behaviour is checked by running the desktop platform and driving the page. Native file dialogs cannot be automated; call the page's `setSource(files, dirs)` with constructed `File` objects, or dispatch a synthetic `drop` with fake entry objects, then inspect the sandbox on disk.
- Not verifiable from a dev machine: that the binary starts on the device's kernel, how `infoPanel`/`prompt` behave as children of a Go process, per-file fsync cost on a real SD card, and actually running on Windows.

## Where OnionOS conventions come from

The firmware is not vendored here. When a platform fact needs checking, read the upstream source at https://github.com/OnionUI/Onion (the facts below were taken from commit `07505ea`, Onion v4.4.0-beta). It used to be a submodule here and was removed on purpose; use a temporary shallow clone outside this repo instead, and do not copy code from it.

Where to look in that repo:

- `static/packages/App/*/App/*/` — stock apps' `config.json` + `launch.sh`.
- `static/build/.tmp_update/runtime.sh` — the loop that launches apps.
- `static/build/.tmp_update/script/network/update_networking.sh` — the firmware's own network services and Wi-Fi checks.
- `src/infoPanel`, `src/prompt`, `src/common/utils/apps.h` — the helpers this app runs, and how MainUI builds the launch command.

## OnionOS facts the code depends on

- An app is `/mnt/SDCARD/App/<Name>/` with `config.json` (`label`, `icon`, `launch`, `description`). MainUI writes `cd <dir>; ./launch.sh` unquoted, so the directory name must not contain spaces.
- MainUI exits before the app runs; `runtime.sh` runs `launch.sh` in the foreground and reopens the menu when it returns. The app owns the screen meanwhile. Exit codes ≥128 (except 143, 255) trigger a "Fatal error" panel, which is why `launch.sh` always exits 0.
- `infoPanel --title T --message M` blocks until A (exit 0) or B/MENU (exit 255). It cannot update its text while shown, truncates the message at 255 bytes, and turns a literal `\n` into a line break. `prompt -r -m Q opt0 opt1` exits with the chosen index. Both restore the screen on SIGTERM, so cancel them with SIGTERM, not SIGKILL.
- `/tmp/stay_awake` stops `keymon` from hibernating. `keymon` SIGTERMs the app on power-off.
- Wi-Fi exists only on the Mini Plus (`/tmp/deviceModel` = `354`); `/customer/app/jsonval wifi` prints `1`/`0`; interfaces are `wlan0` (client) and `wlan1` (hotspot).
- Stock services use ports 21, 22, 23, 80 and 445. This app uses 8686.
- Shell is BusyBox `sh`: POSIX only. Logging convention: write to `/mnt/SDCARD/.tmp_update/logs/` only when `.tmp_update/config/.logging` exists.
- The SD card is FAT32 at `/mnt/SDCARD`, and the device has very little RAM: stream, never buffer whole files, and keep request bodies small (`MaxCheckEntries`).

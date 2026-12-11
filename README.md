# OnionOS File Transfer

Send a folder from a PC to a Miyoo Mini Plus running [OnionOS](https://github.com/OnionUI/Onion), over Wi-Fi, using only a web browser on the PC.

> **Status:** tested on macOS in desktop mode. Not yet confirmed on a real Miyoo Mini Plus — if you install it, the first launch is that test.

## Requirements

- **Miyoo Mini Plus.** The original Miyoo Mini has no Wi-Fi; the app will say so and exit.
- **OnionOS** already installed on the SD card (FAT32, as Onion requires).
- The device and the PC on the **same Wi-Fi network**.
- To build the package: [Go](https://go.dev/dl/) 1.27 or newer. Nothing else — no Docker, no cross toolchain.

## Install on the Miyoo Mini Plus

### 1. Build the app package

```bash
go run ./tools/build package
```

Go is the only tool needed, and the command is the same on Windows, macOS and Linux. It creates:

```
dist/FileTransfer.zip          ← ready to unzip onto the SD card
dist/App/FileTransfer/         ← the same files, unzipped
    filetransfer               the program (ARM build for the device)
    launch.sh
    config.json
    icon.png
```

### 2. Copy it to the SD card

The goal is a folder named exactly `FileTransfer` inside the `App` folder at the top of the SD card:

```
SD card
├── App
│   ├── FileTransfer        ← this app
│   │   ├── filetransfer
│   │   ├── launch.sh
│   │   ├── config.json
│   │   └── icon.png
│   └── … (your other apps)
├── Roms
└── …
```

Pick whichever way is easier.

**Option A — SD card reader**

1. Turn the device off and move the SD card to your PC.
2. Unzip `dist/FileTransfer.zip` at the top level of the card. It merges into the existing `App` folder. (Or copy `dist/App/FileTransfer` into the card's `App` folder yourself.)
3. Eject the card safely and put it back in the device.

**Option B — over Wi-Fi, without removing the card**

Onion has its own file services. On the device go to **Apps › Tweaks › Network** and enable one of:

- **HTTP: Web-based file sync** — then open the device's IP address in a browser on the PC (the IP is shown at the top of that Network page), open the `App` folder and upload the `FileTransfer` folder from `dist/App/`.
- **FTP: File server** or **Samba: Network file share** — connect with your usual client and copy `dist/App/FileTransfer` into `App`.

Exit Tweaks afterwards so the setting takes effect.

### 3. Launch it

1. Make sure Wi-Fi is on and connected (device **Settings**).
2. Go back to the main menu, open **Apps**, and start **File Transfer**. If it is not in the list yet, leave the Apps list and open it again, or restart the device.
3. The screen shows an address like `http://192.168.1.50:8686` and a 6-digit PIN.

## Use it

1. On the PC, open the address from the device screen in a browser and enter the PIN.
2. **Destination on the device** — click through the folders of the SD card to where the folder should go. **New folder** creates one.
3. **Folder to send** — drop a folder onto the page, or click **Choose folder…**.
4. Choose what happens to files that already exist (**Skip it** / **Replace it**) and press **Send**.
5. Wait for *"Everything received is saved; you can close the app on the device."*
6. On the device press **A**, then choose **Stop**. Choosing **Keep running** brings the address back, in case the button was pressed by accident.

The server only runs while the app is open on the device, and the PIN changes every time it is opened.

### Good to know

- The folder keeps its name: sending `MyGames` to `/Roms/GBA` creates `/Roms/GBA/MyGames/…`.
- The SD card is FAT32, so names containing `\ / : * ? " < > |`, names ending in a dot or space, and files of 4 GB or more cannot be stored. They are listed before anything is sent, and nothing is renamed silently.
- `.DS_Store`, `._*`, `Thumbs.db` and similar system files are left out.
- A file appears at its destination only once it has arrived completely and been written to the card. Cancelled or interrupted uploads leave nothing behind.
- The device will not go to sleep while the app is open.
- The connection is plain HTTP. The PIN keeps other devices on the network from writing to the card, but someone able to capture traffic on that network could read it. Use it on a network you trust.

## Troubleshooting

| What you see | What to do |
|---|---|
| File Transfer is not in the Apps list | Check the folder is `App/FileTransfer` and contains the four files directly — not `App/FileTransfer/FileTransfer` or `App/App/FileTransfer`. |
| "This app needs Wi-Fi, which only the Miyoo Mini Plus has." | The device is an original Miyoo Mini. The app cannot work on it. |
| "Wi-Fi is turned off." | Turn Wi-Fi on in the device Settings, then open the app again. |
| "Not connected to a Wi-Fi network." | Wi-Fi is on but has no address yet. Connect to your network, wait a few seconds, open the app again. |
| "Cannot start the server: :8686 is already in use" | Another copy is still running. Restart the device. |
| The app closes immediately or shows nothing | Turn on **Apps › Tweaks › Advanced › Diagnostics › Enable logging**, open the app again, then read `.tmp_update/logs/filetransfer.log` on the SD card. |
| The browser cannot open the address | Use `http://`, not `https://`. Confirm the PC is on the same network as the device; guest networks often block devices from reaching each other. |
| "Open this page using the address shown on the device." | The page was opened through a name instead of the numeric address. Use the address exactly as shown. |
| "Too many wrong PINs." | Wait for the countdown, or close and reopen the app on the device for a new PIN. |
| "Lost the connection to the device." | The app was closed or Wi-Fi dropped. Reopen it, press **Retry unsent files**, and enter the new PIN. |

## Update or remove

- **Update:** build again and replace the `App/FileTransfer` folder on the SD card.
- **Remove:** delete `App/FileTransfer`. The app stores nothing anywhere else. (While running it uses a hidden `.filetransfer-tmp` folder at the top of the card and deletes it on exit; if the device lost power mid-transfer, the folder is cleared the next time the app starts and is safe to delete by hand.)

## Try it without the device

The same program runs on macOS, Windows and Linux. It prints the address and PIN in the terminal and writes uploads into `./sandbox` instead of an SD card.

```bash
go run ./tools/build run
```

Flags after `run` are passed to the app, for example `go run ./tools/build run --pin 123456`:

| Flag | Meaning |
|---|---|
| `--root DIR` | Folder that receives uploads |
| `--addr :8686` | Address to listen on |
| `--pin 123456` | Fixed PIN instead of a random one (for testing) |
| `--platform auto\|onion\|desktop` | Force a platform; `auto` detects the device |
| `-v` | Log server activity |

`go run ./tools/build desktop` builds standalone binaries for macOS, Windows and Linux into `dist/desktop/`.

## Development

Everything goes through one Go command; there is no Makefile.

| Command | What it does |
|---|---|
| `go run ./tools/build test` | `go vet` and `go test` for the whole project |
| `go run ./tools/build run` | Run on this machine against `./sandbox` |
| `go run ./tools/build device` | Cross-compile for the device into `dist/App/FileTransfer/` |
| `go run ./tools/build package` | The device build plus `dist/FileTransfer.zip` |
| `go run ./tools/build desktop` | Standalone binaries in `dist/desktop/` |
| `go run ./tools/build clean` | Remove `dist/` |

See [CLAUDE.md](CLAUDE.md) for the architecture and the platform constraints.

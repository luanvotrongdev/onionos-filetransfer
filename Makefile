PKG := ./cmd/filetransfer

# device, desktop, package and clean live in tools/build so they need only Go
# and work the same when make runs recipes through cmd.exe on Windows.
BUILD := go run ./tools/build

.PHONY: test run device desktop package clean

# Vet and test everything on this machine.
test:
	go vet ./...
	go test ./...

# Run on this machine against ./sandbox, standing in for the device.
run:
	go run $(PKG) --platform desktop --root ./sandbox

# Cross-compile for the Miyoo Mini Plus and assemble dist/App/FileTransfer.
device:
	$(BUILD) device

# Standalone macOS / Windows / Linux binaries in dist/desktop.
desktop:
	$(BUILD) desktop

# dist/FileTransfer.zip, which unpacks onto the SD card root as App/FileTransfer.
package:
	$(BUILD) package

clean:
	$(BUILD) clean

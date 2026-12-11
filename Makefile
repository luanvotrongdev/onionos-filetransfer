APP_NAME := FileTransfer
BIN      := filetransfer
PKG      := ./cmd/filetransfer
DIST     := dist
APP_OUT  := $(DIST)/App/$(APP_NAME)
GOFLAGS_RELEASE := -trimpath -ldflags="-s -w"

.PHONY: test run device desktop package clean

# Vet and test everything on this machine.
test:
	go vet ./...
	go test ./...

# Run on this machine against ./sandbox, standing in for the device.
run:
	go run $(PKG) --platform desktop --root ./sandbox

# Cross-compile for the Miyoo Mini Plus and assemble the app folder.
device:
	mkdir -p "$(APP_OUT)"
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build $(GOFLAGS_RELEASE) -o "$(APP_OUT)/$(BIN)" $(PKG)
	cp app/$(APP_NAME)/config.json app/$(APP_NAME)/launch.sh app/$(APP_NAME)/icon.png "$(APP_OUT)/"
	chmod a+x "$(APP_OUT)/launch.sh" "$(APP_OUT)/$(BIN)"

# Standalone binaries for checking the app without the device.
desktop:
	mkdir -p $(DIST)/desktop
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build $(GOFLAGS_RELEASE) -o $(DIST)/desktop/$(BIN)-macos-arm64 $(PKG)
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build $(GOFLAGS_RELEASE) -o $(DIST)/desktop/$(BIN)-macos-amd64 $(PKG)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GOFLAGS_RELEASE) -o $(DIST)/desktop/$(BIN)-windows-amd64.exe $(PKG)
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build $(GOFLAGS_RELEASE) -o $(DIST)/desktop/$(BIN)-linux-amd64 $(PKG)

# Zip that unpacks onto the SD card root as App/FileTransfer.
package: device
	cd $(DIST) && rm -f $(APP_NAME).zip && zip -r -q $(APP_NAME).zip App

clean:
	rm -rf $(DIST)

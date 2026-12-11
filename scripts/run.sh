#!/bin/sh
# Runs the app on macOS or Linux against ./sandbox, standing in for the
# device. Extra arguments are passed through, e.g.  scripts/run.sh --pin 123456
cd "$(dirname "$0")/.." || exit 1
exec go run ./cmd/filetransfer --platform desktop --root ./sandbox "$@"

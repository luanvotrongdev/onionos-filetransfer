#!/bin/sh
# Bootstrap only: everything else, including what is shown on screen, is done
# by the filetransfer binary through Onion's infoPanel and prompt helpers.
sysdir=/mnt/SDCARD/.tmp_update
appdir=$(cd "$(dirname "$0")" && pwd)

cd "$appdir" || exit 0
chmod a+x ./filetransfer 2> /dev/null

# The device has very little memory; keep the Go heap small.
export GOMEMLIMIT=32MiB
export GOGC=50

if [ -f "$sysdir/config/.logging" ]; then
    mkdir -p "$sysdir/logs"
    ./filetransfer -v >> "$sysdir/logs/filetransfer.log" 2>&1
else
    ./filetransfer > /dev/null 2>&1
fi

# Always report success: runtime.sh shows a "Fatal error" panel for exit
# codes of 128 and above, and the app has already explained any failure.
exit 0

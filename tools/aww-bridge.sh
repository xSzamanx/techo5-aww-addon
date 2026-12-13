#!/bin/sh
# Starts aww-bridge as root, for the techo5-aww add-on. Add to /data/techo5-linux/rc.local after
# the lines that bind /proc, /sys and /dev into the firmware chroot (/data/aww-engine):
#
#   /data/techo5-aww-bridge/aww-bridge.sh &
#
# It restarts the bridge if it ends, and logs to /data/techo5-aww-bridge/bridge.log (kept small).
DIR=/data/techo5-aww-bridge
BIN=$DIR/aww-bridge
LOG=$DIR/bridge.log
[ -e "$DIR/disabled" ] && exit 0
while :; do
	[ -f "$LOG" ] && [ "$(wc -c <"$LOG")" -gt 262144 ] && mv "$LOG" "$LOG.1"
	"$BIN" >>"$LOG" 2>&1
	sleep 10
done

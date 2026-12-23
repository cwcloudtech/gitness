#!/bin/sh
set -e

# $1 is "upgrade" (deb) or 1 (rpm) when another version comes.
case "$1" in
  upgrade|1) exit 0 ;;
esac
if [ -d /run/systemd/system ]; then
  systemctl disable gitness-runner.service || true
  systemctl stop --no-block gitness-runner.service || true
  sleep 1
  # The second signal stops the running jobs.
  systemctl kill --kill-who=main --signal=TERM gitness-runner.service 2> /dev/null || true
  systemctl stop gitness-runner.service || true
fi

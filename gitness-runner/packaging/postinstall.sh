#!/bin/sh
set -e

home=/var/lib/gitness-runner
if ! id -u gitness-runner > /dev/null 2>&1; then
  # No skeleton: the .bash_logout of some distributions makes the jobs fail.
  useradd --system --user-group --shell /bin/bash --comment "gitness-runner" --home-dir "$home" --create-home --skel /dev/null gitness-runner
fi
mkdir -p "$home"
chown gitness-runner:gitness-runner "$home"
chmod 0750 "$home"

if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  # An upgrade: the running jobs finish first, without blocking the package manager.
  systemctl try-restart --no-block gitness-runner.service || true
fi
if ! grep -Eq '^GITNESS_RUNNER_(REGISTRATION_)?TOKEN=.+' /etc/gitness-runner/gitness-runner.env; then
  echo "gitness-runner: set the address of the server and the token in /etc/gitness-runner/gitness-runner.env, then run: systemctl enable --now gitness-runner"
fi

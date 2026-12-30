#!/bin/sh
# Builds the program, copies it to a Linux machine and restarts it there.
# If the new version does not start, the old one goes back.
# Usage: sh deploy.sh user@host      (GOARCH=arm64 sh deploy.sh user@host for ARM)
set -eu
host=${1:?usage: sh deploy.sh user@host}
cd "$(dirname "$0")"

CGO_ENABLED=0 GOOS=linux GOARCH=${GOARCH:-amd64} go build -trimpath -ldflags="-s -w" -o bin/inbox-linux .

ssh "$host" 'mkdir -p bin .config/systemd/user'
scp -q bin/inbox-linux "$host:bin/inbox.new"
scp -q run/inbox.service run/inbox-backup.service run/inbox-backup.timer "$host:.config/systemd/user/"

ssh "$host" 'sh -eu' <<'EOF'
if [ ! -f .config/inbox.env ]; then # first time: make a random token
	(umask 077; echo "INBOX_TOKEN=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')" > .config/inbox.env)
fi
if [ -f bin/inbox ]; then # keep the running version, and a copy of the notes, to go back to
	cp -p bin/inbox bin/inbox.old
	(set -a; . ./.config/inbox.env; bin/inbox backup backups/inbox-deploy >/dev/null) || echo "warning: no backup before this deploy" >&2
fi
mv bin/inbox.new bin/inbox

systemctl --user daemon-reload
systemctl --user enable -q inbox.service inbox-backup.timer
systemctl --user start inbox-backup.timer
if systemctl --user restart inbox.service; then
	echo "inbox is running"
else
	journalctl --user -u inbox.service -n 5 --no-pager || true
	if [ -f bin/inbox.old ]; then
		mv bin/inbox.old bin/inbox
		systemctl --user restart inbox.service
		echo "the new version did not start, the old one is back" >&2
	fi
	exit 1
fi
if [ "$(loginctl show-user "$(id -un)" -p Linger --value)" != yes ]; then
	echo "to start it at boot, run once on the server: sudo loginctl enable-linger $(id -un)"
fi
EOF

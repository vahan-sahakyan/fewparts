#!/bin/sh
# Builds the program, copies it to a Linux machine and restarts it there.
# If the new version does not start, the old one goes back.
# Usage: sh deploy.sh user@host      (GOARCH=arm64 sh deploy.sh user@host for ARM)
set -eu
host=${1:?usage: sh deploy.sh user@host}
cd "$(dirname "$0")"

CGO_ENABLED=0 GOOS=linux GOARCH=${GOARCH:-amd64} go build -trimpath -ldflags="-s -w" -o bin/fewparts-linux .

ssh "$host" 'mkdir -p bin .config/systemd/user'
scp -q bin/fewparts-linux "$host:bin/fewparts.new"
scp -q run/fewparts.service run/fewparts-backup.service run/fewparts-backup.timer "$host:.config/systemd/user/"

ssh "$host" 'sh -eu' <<'EOF'
if [ ! -f .config/fewparts.env ]; then # first time: make a random token
	(umask 077; echo "FEWPARTS_TOKEN=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')" > .config/fewparts.env)
fi
if [ -f bin/fewparts ]; then # keep the running version, and a copy of the memory, to go back to
	cp -p bin/fewparts bin/fewparts.old
	(set -a; . ./.config/fewparts.env; bin/fewparts backup backups/fewparts-deploy >/dev/null) || echo "warning: no backup before this deploy" >&2
fi
mv bin/fewparts.new bin/fewparts

systemctl --user daemon-reload
systemctl --user enable -q fewparts.service fewparts-backup.timer
systemctl --user start fewparts-backup.timer
if systemctl --user restart fewparts.service; then
	echo "fewparts is running"
else
	journalctl --user -u fewparts.service -n 5 --no-pager || true
	if [ -f bin/fewparts.old ]; then
		(set -a; . ./.config/fewparts.env # an older version may not know the newer file
			bin/fewparts.old say /help >/dev/null 2>&1 || bin/fewparts back)
		mv bin/fewparts.old bin/fewparts
		systemctl --user restart fewparts.service
		echo "the new version did not start, the old one is back" >&2
	fi
	exit 1
fi
if [ "$(loginctl show-user "$(id -un)" -p Linger --value)" != yes ]; then
	echo "to start it at boot, run once on the server: sudo loginctl enable-linger $(id -un)"
fi
EOF

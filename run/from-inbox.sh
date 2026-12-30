#!/bin/sh
# fewparts used to be a notes program called inbox. This moves one over, with its memory and its settings.
# Run it once on the server, as the user that inbox runs as, when the new program is in ~/bin/fewparts
# and its units are in ~/.config/systemd/user. Nothing of the old program is changed or deleted.
set -eu
cd "$HOME"
new=.config/fewparts.env
db=.local/share/fewparts/memory.db
[ -x bin/fewparts ] || { echo "bin/fewparts is missing" >&2; exit 1; }
for f in "$new" "$db"; do
	[ ! -e "$f" ] || { echo "$f is already there, so nothing was done" >&2; exit 1; }
done

# Only one program may ask Telegram for messages, and nothing new may come in after the copy.
systemctl --user stop inbox.service inbox-backup.timer

back() {
	systemctl --user disable -q --now fewparts.service fewparts-backup.timer || true
	rm -rf "$new" "$db" "$db-wal" "$db-shm" "$copy"
	systemctl --user start inbox.service inbox-backup.timer
	echo "that did not work, so inbox is running again" >&2
	exit 1
}
copy=$(mktemp -d)
from=$(sed -n 's/^INBOX_DB=//p' .config/inbox.env)
(if [ -n "$from" ]; then export INBOX_DB="$from"; fi; bin/inbox backup "$copy" >/dev/null) || back # a checked copy
mkdir -p "$(dirname "$db")" && chmod 700 "$(dirname "$db")"
mv "$copy"/backup-*.db "$db" || back
rmdir "$copy"
(umask 077; grep -v '^INBOX_DB=' .config/inbox.env | sed 's/^INBOX_/FEWPARTS_/' >"$new") || back

systemctl --user daemon-reload
systemctl --user enable -q fewparts.service fewparts-backup.timer || back
systemctl --user restart fewparts.service || back
systemctl --user start fewparts-backup.timer || back
systemctl --user disable -q inbox.service inbox-backup.timer
echo "fewparts is running. The way back, without what was saved since:"
echo "  systemctl --user disable --now fewparts.service fewparts-backup.timer"
echo "  systemctl --user enable --now inbox.service inbox-backup.timer"

# One small service

**Go + SQLite + systemd.** This is how fewparts itself runs.

**Use it when** one machine is enough, and the data fits on its disk.

**Not when** several machines must write to the same data, or an hour without the service while you replace the machine is not acceptable.

## What it costs

Measured under systemd 255 on Ubuntu 24.04 in a container, with 8 clients saving over HTTP, before the program became a harness. The storage is the same.

| | |
|---|---|
| Binary | 11.6 MB, nothing else to install |
| Memory, idle | 11 MB |
| Memory, with 10,000 items | 23 MB |
| Saves | about 2,400 a second, each one flushed to disk |
| Slowest 1% of saves | over 54 ms, because writers take turns |
| One search in 10,000 items | 2 to 11 ms |

The save rate depends mostly on how fast the disk confirms a write. Expect far less on an old disk.

## What happened when it broke

| | |
|---|---|
| `kill -9` during saves, 10 times | 5,293 confirmed items, none lost, back in about 3 seconds |
| A version that cannot start | The deploy failed and the old version went back |
| A restart of the container | The service and the backup timer came back by themselves |

**Not tested:** a power cut, and the 64 MB memory limit in `run/fewparts.service`, which the test container could not enforce.

If a new version changes the schema and then fails, the old one refuses to open the newer file.
Put back the copy that `deploy.sh` left in `~/backups/fewparts-deploy`.

A backup on the same disk does not survive that disk. Copy it off the machine: `rsync -a user@host:backups/ backups/`

## Switch when

- Several machines must write: [PostgreSQL](postgres.md).
- Writers wait too long for their turn: group writes into one transaction first, then PostgreSQL.

# Several machines writing at once

**PostgreSQL**, as a second adapter for the same interfaces. The code is in [`postgres/`](postgres/postgres.go), in a module of its own.

**Use it when** programs on more than one machine write to the same data, or many writers cannot take turns.
SQLite allows [one writer at a time](https://www.sqlite.org/whentouse.html) for each file.

**Not when** you have one machine and only expect to grow. The interface keeps the door open.

## What it costs

- A second program to run, update and back up. Idle, version 16 used about 31 MB here, before any client connected.
- A network between your program and its data, with new ways to fail.
- Backups are now yours to set up: `sqlite.Backup` does not come along. Start with `pg_dump` on a timer.

## Tested

The adapter passed the same tests as SQLite, for memory and for reminders, on PostgreSQL 16. It was not run under load.
GitHub runs this test on every push, on version 17.

```sh
cd recipes/postgres
DATABASE_URL=postgres://user@localhost/empty_database go test -v .
```

To use it, copy `postgres.go` into a `postgres/` folder of your program, run `go mod tidy`, and change the line in `main.go` that opens the storage.
The commands `backup` and `back` go away with SQLite.

## Switch when

You rarely need to. One PostgreSQL server goes a long way.

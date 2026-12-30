# fewparts

A small Go service, under 2,000 lines, that you can read in one sitting, copy, and run on one cheap Linux machine.
Next to it are short recipes: which tools to combine, what they cost, and when to switch.

- **One binary, one database file.** SQLite is built in. No containers, no C compiler.
- **Swap only what you will swap.** Storage and the model sit behind small interfaces. The rest is plain code.
- **A shared test for every adapter.** If a new adapter passes it, the swap is safe.
- **Deploy with one command** over SSH. If the new version does not start, the old one goes back.

## Try it

You need Go 1.26 or newer.

```sh
git clone https://github.com/vahan-sahakyan/fewparts && cd fewparts
go build -o bin/inbox .

bin/inbox save "The spare key is under the flowerpot"
bin/inbox find spare keys
bin/inbox ask "Where is my spare key?"
```

The example program, `inbox`, keeps notes. `ask` can use a small language model to answer from them.
Without a model it shows you the matching notes, so nothing here depends on one.

## What is where

| File | What it does |
|---|---|
| `core/core.go` | The rules and the two interfaces. Knows nothing about SQLite or HTTP |
| `core/coretest/` | The shared tests for adapters |
| `sqlite/` | Storage, word search, schema changes, backups |
| `llm/` | Any server with an OpenAI-style API: llama.cpp, Ollama, paid services |
| `main.go` | Settings, commands, and the lines that pick the adapters |
| `web.go` | The HTTP API |
| `chat/` | What a message means and what to answer, for any messenger |
| `telegram/`, `bot.go` | A Telegram bot that answers only you. Off until you connect one |
| `run/`, `deploy.sh` | systemd units and the deploy script |
| `recipes/` | Combinations of tools, tested or clearly marked as not |
| `choosing.md` | Five questions to ask before you add any tool |

## Put it on a server

```sh
sh deploy.sh user@host      # GOARCH=arm64 sh deploy.sh user@host for ARM
```

It needs SSH access and systemd, and no root. The first run makes a random token in `~/.config/inbox.env` on the server,
and tells you the one `sudo` command that lets the program start at boot. Backups run every night and before each deploy.

The API listens on `127.0.0.1:8080` of the server. From your own machine:

```sh
ssh -N -L 8080:127.0.0.1:8080 user@host &
curl -H "Authorization: Bearer $TOKEN" -d '{"text":"Buy lamp oil"}' localhost:8080/notes
curl -H "Authorization: Bearer $TOKEN" "localhost:8080/notes?q=lamp"
```

To use it from your phone without opening anything, [connect a Telegram bot](recipes/telegram.md).
To open it to the internet, see [HTTPS](recipes/https.md).

## Make it yours

1. Copy it under your own name:
   `go run golang.org/x/tools/cmd/gonew@latest github.com/vahan-sahakyan/fewparts example.com/you/app`
2. Replace the rules in `core/core.go` and the table in `sqlite/sqlite.go` with your own.
3. Change `coretest` to say what your storage must do, then make the adapter pass it.
4. Rename `inbox` in `main.go`, `run/` and `deploy.sh`.
5. Delete what you don't use. `llm/`, `chat/` with `telegram/` and `bot.go`, and `recipes/` go without breaking anything else, apart from the lines in `main.go` that mention them.

## What a swap looks like

[PostgreSQL instead of SQLite](recipes/postgres.md) is one new file and one changed line in `main.go`:

```go
db, err := postgres.Open(ctx, os.Getenv("DATABASE_URL"))
```

It passes the same test as SQLite. Moving from a local model to a paid one changes only `MODEL_URL`, `MODEL_NAME` and `MODEL_KEY`.

## Tests

```sh
go vet ./... && go test ./...
```

GitHub runs them on every push, together with the PostgreSQL recipe.

## Licence

MIT

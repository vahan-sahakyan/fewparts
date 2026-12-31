# fewparts

A small, efficient harness for language models, in Go: the loop, the memory and the tools around a model, made so that even a 1-billion-parameter model on an old computer is useful.

Big assistants send a model thousands of tokens of instructions before you say a word. A small model on a slow machine can't afford that, and doesn't choose well from a long list anyway.
So fewparts turns it around: **code does what code can do, and the model does only the rest.** Give it a bigger model, and the same loop lets the model do more.

- **One loop.** It builds a prompt that fits, asks the model, checks and runs a tool, and gives the result back. You can read all of it in `core/`.
- **Every part swaps.** Model, memory, tools and the chat app sit behind small interfaces. A shared test for each one makes a swap safe.
- **Real tool calls**, checked before they run. A bad call never runs, and the model gets one more try. If it isn't sure which tool you mean, it asks.
- **No false claims.** A small model says "I've saved that" when nothing was saved. So the program keeps what you tell it, and marks the message. No mark means that it wasn't kept, whatever the model says. It also knows which tools ran, and takes out what claims more.
- **It reads little.** A conversation only grows at its end, so a model server that keeps what it read has to read only your new message.
- **One binary, one file.** About 5,500 lines, about 20 MB of memory, no containers. SQLite is built in.

```
you ──> way in ──────> loop ──────> model
        Telegram       │   ▲        llama.cpp, Ollama, a paid API
        HTTP           ▼   │
        terminal     check, ask,
                     run a tool ──> tools      remember, find, status, checks, remind, yours
                         │
                         ├────────> memory     SQLite, by words and by meaning
                         └────────> reminders  the same file, and an alarm that wakes the program
```

The program in `main.go` is an assistant built from these parts. It runs at home, talks over Telegram, remembers what you tell it, looks at its server and reminds you of things.

## Try it

You need Go 1.26 or newer.

```sh
git clone https://github.com/vahan-sahakyan/fewparts && cd fewparts
go build -o bin/fewparts .

bin/fewparts say "Remember that the spare key is under the flowerpot"
bin/fewparts say "/find spare keys"
MODEL_URL=http://127.0.0.1:8081/v1 bin/fewparts chat
```

The last line needs a model server. [A small local one](recipes/local-model.md) is enough.
Without a model, commands and messages that start with "remember" still work.

## Who chooses the tool

| | `TOOL_CALLS=off`, the default | `TOOL_CALLS=on` |
|---|---|---|
| Who chooses | the program: by a command, by how a message starts, or by its meaning | the model, with tool calls |
| What the model does | fills in a form, if the tool needs one. The server makes sure that it fits | chooses the tool and writes the arguments |
| Costs | nothing for messages without a tool | the model reads every tool's description once for a conversation |
| Good for | about 1 to 4 billion parameters | models that are good at tool calls |

Don't guess which one your model needs. `go test -v ./measure` tries both on your machine and prints the score.

## Write a tool

A tool is one small type with three methods. This one is complete:

```go
type Dice struct{}

func (Dice) About() core.About {
	return core.About{
		Name:     "dice",
		What:     "Roll a dice.",
		Examples: []string{"roll a dice", "give me a number from 1 to 6", "let luck decide"},
	}
}

func (Dice) Check(context.Context, core.Call) (string, error) { return "Roll a dice", nil }

func (Dice) Run(context.Context, core.Call) (core.Outcome, error) {
	return core.Outcome{Text: fmt.Sprint(1 + rand.IntN(6)), Final: true}, nil
}
```

Add it to the list in `main.go`, and test it with `coretest.Tool`. It works with `/dice` and with tool calls, and by its meaning if [a model for meanings](recipes/local-model.md) is connected.

- `Args` is a JSON schema, for a tool that needs a model to fill something in. First try to do without: [`remind/`](remind/remind.go) finds the time and the rest in the person's own words.
- `Keeps: true` is for a tool that saves the person's own words. The harness offers it when a message wasn't kept.
- `Offer` is a question like "Should I save that?", for when a message is only close to the examples. `Verbs` are what a model says when it only pretends to have used the tool, like "saved".
- `Others` are messages that only sound like it. They make a wrong guess rarer. A tool can also have a method `Fits`, which rules a message out: without a time in it, nobody wants a reminder.
- Return `core.Unclear` from `Check` to ask the person something. Their next message comes with the call in `More`. If a tool finds out only while it runs, `Unclear: true` in the outcome does the same.
- `Asks: true` makes the harness ask the person first. Set it for everything that is hard to undo.
- `Final: false` gives the text to the model, which then answers with it. Do that only if the model is good enough not to change your numbers.

## What is where

| File | What it does |
|---|---|
| `core/agent.go` | The loop: commands, choosing a tool, tool calls, asking first |
| `core/honest.go` | Takes out what a model only claims to have done |
| `core/talk.go` | The conversation and the prompt: what goes in, what gets cut and when |
| `core/core.go`, `core/meaning.go` | The interfaces: `Model`, `Memory`, `Tool`, `Meaning`, `Picker` |
| `core/coretest/` | The shared test for each interface |
| `tools/` | Remember, find, forget, status, and checks: fixed commands that look at your machine, from [a list you write](recipes/checks.md) |
| `remind/` | Reminders: reading when and how often, setting them, saying them on time |
| `systemd/` | Lets the system wake the program for the next reminder, if you want that |
| `llm/` | Any server with an OpenAI-style API: llama.cpp, Ollama, paid services |
| `sqlite/` | Memory in one file: search, schema changes, backups |
| `telegram/`, `bot.go`, `web.go` | Ways in |
| `measure/` | How good are your models at this, on your machine? |
| `main.go` | Settings, and the lines that pick the parts |
| `run/`, `deploy.sh` | systemd units and the deploy script |
| `recipes/` | Building blocks around it, tested or clearly marked as not |
| `choosing.md` | Five questions to ask before you add any tool |

## Put it on a server

```sh
sh deploy.sh user@host      # GOARCH=arm64 sh deploy.sh user@host for ARM
```

It needs SSH access and systemd, and no root. The first run makes a random token in `~/.config/fewparts.env` on the server,
and tells you the one `sudo` command that lets the program start at boot. Backups run every night and before each deploy.

[Connect a Telegram bot](recipes/telegram.md) to talk to it from your phone. Nothing has to be opened to the internet for that.
Other programs use HTTP, on `127.0.0.1:8080` of the server:

```sh
ssh -N -L 8080:127.0.0.1:8080 user@host &
curl -H "Authorization: Bearer $TOKEN" -d '{"text":"Where is the spare key?"}' localhost:8080/say
```

## What a swap looks like

[PostgreSQL instead of SQLite](recipes/postgres.md) is one new file and one changed line in `main.go`. It passes the same test.
A bigger model is `MODEL_URL`, `MODEL_CONTEXT` and `TOOL_CALLS`. Another messenger is a package like `telegram/` that calls `Agent.Reply`.

What wakes the program for a reminder swaps too. It wakes itself unless you set `REMIND_ALARM=systemd`. An alarm only knows the next time, never what for,
and the program looks at what is due when it starts and once a minute anyway. So an alarm that fails makes a reminder late, and never loses it.

## Whose ideas these are

The code is new, the ideas are not:

- [Hermes Agent](https://github.com/NousResearch/hermes-agent): earlier conversations are searched without a model, and nothing that was sent is changed afterwards.
- [OpenClaw](https://github.com/openclaw/openclaw/blob/main/docs/concepts/memory-search.md): search by meaning and by words together, and keep the person's own words when a conversation gets shortened.
- [PicoClaw](https://github.com/sipeed/picoclaw): one Go binary, and a call is checked against its schema before it runs.
- [little-coder](https://github.com/itayinbarr/little-coder) and [SmallCode](https://github.com/Doorman11991/smallcode): with a small model, the program chooses, and guidance goes to the end of the prompt.

## Tests

```sh
go vet ./... && go test ./...
```

GitHub runs them on every push, together with the PostgreSQL recipe.

## Licence

MIT

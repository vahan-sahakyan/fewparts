# fewparts

A small, efficient harness for language models, in Go: the loop, the memory and the tools around a model, made so that even a 1-billion-parameter model on an old computer is useful.

Big assistants send a model thousands of tokens of instructions before you say a word. A small model on a slow machine can't afford that, and doesn't choose well from a long list anyway.
So fewparts turns it around: **code does what code can do, and the model does only the rest.** Give it a bigger model, and the same loop lets the model do more.

- **One loop.** It builds a prompt that fits, asks the model, checks and runs a tool, and gives the result back. You can read all of it in `core/`.
- **Every part swaps.** Model, memory, tools and the chat app sit behind small interfaces. A shared test for each one makes a swap safe.
- **Real tool calls**, one after the other, checked before they run. A bad call never runs, and the model gets another try.
- **No false claims.** A small model says "I've saved that" when nothing was saved. So the program keeps what you tell it, and marks the message. A strong model decides what of it is worth keeping, but your words are kept and not the model's. No mark means that it wasn't kept, whatever the model says. It also knows which tools ran, and takes out what claims more.
- **It reads little.** A conversation only grows at its end, so a model server that keeps what it read has to read only your new message.
- **One binary, one file.** About 12,000 lines, about 20 MB of memory, no containers. SQLite is built in.

```
you ──> way in ──────> loop ──────> model
        Telegram       │   ▲        llama.cpp, Ollama, a paid API
        HTTP           ▼   │
        terminal     check, ask,
                     run a tool ──> tools      remember, find, status, run, read, handbook, remind, yours
                         │
                         ├────────> memory     SQLite, by words and by meaning
                         └────────> reminders  the same file, and an alarm that wakes the program
```

The program in `main.go` is an assistant built from these parts. It runs at home, talks over Telegram or Slack, remembers what you tell it, looks at its server and reminds you of things.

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

That depends on the model, and the program can have two of them.

| | A strong model, at `DRIVER_URL` | A small one, at `MODEL_URL` |
|---|---|---|
| Who chooses | the model. It calls tools, reads what they say, and goes on until it can answer | the program: by a command, by how a message starts, or by its meaning. The model only talks |
| What you see | word for word what the tools said, and then what the model says about it | what the tool said, or an answer |
| Costs | it reads the list of tools once for a conversation | nothing for a message that is for a tool |

Every message goes to the strong model if it is there, and otherwise to the small one. So the strong one can run on a laptop that sleeps and travels.
The program asks it for a sign of life before each message and while it works. If it fails before a tool ran, the small one starts over with the message. After a tool ran, nobody does, or it could run twice. `/help` and `/status` say who answers, and you get a line when that changes.

The program keeps a strong model honest, too:

- **It looks before it says no.** If it answers without a look, and a tool seems right for the message, it gets one hint and one more try.
- **It knows what is whose.** Each result carries the name of its tool and says whether you can read it too. So the model doesn't take one result for the other, and doesn't have to retell a list.
- **Your words stay yours.** What a model keeps has to stand in the conversation, word for word. What is in memory comes from the program and says so, and a time that only the model wrote is no reason to ask you anything.
- **It doesn't go in circles.** A model that asks the same again has to answer with what it has.
- **It draws only what is there.** A model names the bars, and the program draws them, but only if each number stands in your words, in memory or in what a tool printed. A number that the model made up, or put beside the wrong name, is refused.
- **It claims nothing that no tool did.** Such a sentence gets a remark, and goes if that doesn't help.
- **Taking something away needs your yes**, for exactly the call that you see. The program asks, not the model. After a tool brought in text that others wrote, adding something needs a yes as well, because such a text can talk a model into things.

How good is yours? `FULL=on go test -v -run 'Drive$|Crowd' ./measure` counts it, in half an hour or so. After a change of the program, `go test -v -run Quick ./measure` is enough: 40 messages, and never more than 10 minutes. `TOOL_CALLS=on` lets the model at `MODEL_URL` call tools as well.

## Write a tool

A tool is one small type with three methods. This one is complete:

```go
type Dice struct{}

func (Dice) About() core.About {
	return core.About{
		Name:     "dice",
		What:     "Roll a dice.",
		Does:     core.Looks,
		Examples: []string{"roll a dice", "give me a number from 1 to 6", "let luck decide"},
	}
}

func (Dice) Check(context.Context, core.Call) (string, error) { return "Roll a dice", nil }

func (Dice) Run(context.Context, core.Call) (core.Outcome, error) {
	return core.Outcome{Text: fmt.Sprint(1 + rand.IntN(6)), Final: true}, nil
}
```

Add it to the list in `main.go`, and test it with `coretest.Tool`. It works with `/dice` and with tool calls, and by its meaning if [a model for meanings](recipes/local-model.md) is connected.

- `Does` is what it does to the world: `core.Looks`, `core.Adds` for what is easy to undo, or `core.Changes`. The program asks the person by that. If you leave it out, it counts as `Changes`.
- `Outside: true` is for a tool that brings in text which others wrote, like a file, a page or the output of a command.
- `Chart` in the outcome shows the person a chart below the answer. Each way in shows it as well as it can: Slack draws it, Telegram gets a picture, and a terminal gets the numbers in words.
- `Args` is a JSON schema for what a model may fill in when it calls the tool. A small model never does, so the tool should also work with the person's own words: [`remind/`](remind/remind.go) finds the time in them.
- `Keeps: true` is for a tool that saves the person's own words. The harness offers it when a message wasn't kept.
- `Offer` is a question like "Should I save that?", for when a message is only close to the examples. `Verbs` are what a model says when it only pretends to have used the tool, like "saved".
- `Others` are messages that only sound like it. They make a wrong guess rarer. A tool can also have a method `Fits`, which rules a message out: without a time in it, nobody wants a reminder.
- Return `core.Unclear` from `Check` to ask the person something. Their next message comes with the call in `More`. If a tool finds out only while it runs, `Unclear: true` in the outcome does the same.
- A tool can have a method `Wanted`, which says that the person's own words ask for exactly this call. Then it needs no yes after a text from others.
- `Final: true` shows the person the text as it is. Without it, only a model that calls tools gets it, and `Source` tells the person where it has looked.

## What is where

| File | What it does |
|---|---|
| `core/agent.go` | Commands, choosing a tool for a small model, asking first |
| `core/drive.go` | The loop for a model that calls tools itself |
| `core/honest.go` | Takes out what a model only claims to have done |
| `core/talk.go` | The prompt: what goes in, what gets cut and when |
| `core/conversation.go` | Several conversations, each with its own context, and the interface `Talks` that keeps them over a restart |
| `core/core.go`, `core/meaning.go` | The interfaces: `Model`, `Memory`, `Tool`, `Meaning`, `Picker` |
| `core/log.go` | The interface `Log`: what is kept of a conversation, and what goes when you forget something |
| `core/coretest/` | The shared test for each interface |
| `tools/` | Remember, find, forget, status, and checks: fixed commands that look at your machine, from [a list you write](recipes/checks.md). And [any command](recipes/commands.md), after your yes. And [pages of the web](recipes/web.md) |
| `handbook/` | Short pages about your machine and its projects, from [a folder that somebody keeps up to date](recipes/handbook.md). The program puts the lines that fit beside each question, and the model can open a whole page |
| `remind/` | Reminders: reading when and how often, setting them, saying them on time |
| `tools/chart.go`, `draw/` | Charts, and a picture of them for a messenger that draws none |
| `hands/` | Runs a program somewhere and says what it prints: here, or as another user or on another machine over SSH |
| `pages/` | Reads a page of the web as short text, in Chromium if it needs JavaScript, and reaches nothing at home |
| `systemd/` | Lets the system wake the program for the next reminder, if you want that |
| `llm/` | Any server with an OpenAI-style API: llama.cpp, Ollama, paid services. And a line of them, the best one first |
| `sqlite/` | Memory in one file: search, conversations, schema changes, backups |
| `jsonl/` | Whole conversations as text files, to look up [why an answer was bad](recipes/conversations.md). Off until you want it |
| `telegram/`, `slack/`, `bot.go`, `web.go` | Ways in. `pieces/` cuts what is too long for one message |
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

[Connect a Telegram bot](recipes/telegram.md) to talk to it from your phone, or [a Slack app](recipes/slack.md) for a thread per conversation. Nothing has to be opened to the internet for that.
Other programs use HTTP, on `127.0.0.1:8080` of the server:

```sh
ssh -N -L 8080:127.0.0.1:8080 user@host &
curl -H "Authorization: Bearer $TOKEN" -d '{"text":"Where is the spare key?"}' localhost:8080/say
```

Add `"talk":"garden"` to have a conversation apart from the others. Any name will do.

## What a swap looks like

[PostgreSQL instead of SQLite](recipes/postgres.md) is one new file and one changed line in `main.go`. It passes the same test.
A bigger model is `DRIVER_URL` and `DRIVER_CONTEXT`. Another messenger is a package like `telegram/` or `slack/` that calls `Agent.Reply`.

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

# Looks at your machine

**A list of checks** that the assistant may run on the machine it lives on. The code is [`tools/check.go`](../tools/check.go), and an example is [`run/checks.json`](../run/checks.json).

**Use it when** you want to ask "are there updates?" or "when did the last backup run?" from your phone.

**Not when** something has to change. A check only looks. **Not when** you want to be told by itself that something broke: this answers only when you ask.

`/status` needs none of this. It shows load, temperature, memory, disk and your services that failed on any Linux machine.

## Set it up

The list belongs to the machine, so it's a file there and not in the program:

```sh
scp run/checks.json user@host:.config/fewparts-checks.json
ssh user@host 'bin/fewparts checks'                  # runs each one and shows what comes out
ssh user@host 'systemctl --user restart fewparts'    # reads the list again
```

The example is for Debian or Ubuntu with systemd. One check looks like this:

```json
{
  "name": "updates",
  "what": "List the updates that are waiting.",
  "run": ["apt", "-qq", "list", "--upgradable"],
  "none": "Updates: none waiting, as far as the machine knew when it last looked for some.",
  "examples": ["are there updates for the server?", "which packages can be upgraded?", "is the machine up to date?"],
  "others": ["any news from Aram?", "a package arrived for me"]
}
```

| | |
|---|---|
| `name` | One word. `/updates` always runs it, and `/help` lists it |
| `what` | One sentence that starts with a verb. "Should I list the updates that are waiting?" is made from it |
| `run` | The program and its arguments. No shell, so no `|`, `*` or `~` |
| `none` | What it means when nothing is printed. A check with `none` lists things, one on a line, and `/status` counts them |
| `examples` | Messages for it, at least 3. The rest is recognised by its meaning, with [a model for meanings](local-model.md). Without examples, it runs only by its name and with `/status` |
| `others` | Messages that only sound like it |

A mistake in the list stops the program at the start and says where it is. So run `fewparts checks` before you restart.

## What it can and can't do

- **The command is fixed.** Neither the model nor your message adds a word to it, and no chat model is needed.
- **The answer is what the command printed**, up to 30 lines. If the command fails, it says so, and never "nothing found".
- **It's your list.** The program can't see whether a command only looks, so write only ones that do. They run as your user. With the unit in `run/`, `sudo` doesn't work for them.
- **Commands don't get the program's settings.** Its tokens stay out of their environment.
- **The limit is 20 seconds.** With the unit in `run/`, a command that takes too much memory should stop alone, and the program goes on. That is from the manual of systemd and **not tested**.
- What a check prints goes through your messenger, like every other answer. Leave out what shouldn't be there.

## More checks, worse guesses?

Every example is one more thing that a message can be near. This tries all test messages with and without your list, and prints each one that changed:

```sh
FEWPARTS_CHECKS=~/.config/fewparts-checks.json EMBED_URL=http://127.0.0.1:8082/v1 go test -v -count=1 -run Checks ./measure
```

If a check gets in the way, take out its examples. `/name` still works.

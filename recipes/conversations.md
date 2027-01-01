# Conversations to look into

**One file a day, one line of JSON for each message.** The code is [`jsonl/`](../jsonl/jsonl.go), and what a line holds is [`core.Entry`](../core/log.go).

**Use it when** an answer was bad and you want to see why: what the model got to read, what it wrote before the program corrected it, which tools ran, and which model it was.

**Not when** you want to find something that you told it. That is what memory is for, and the assistant never answers from these files.

It is off until you set `LOG_DAYS`, because it writes down everything that you say.

## Set it up

```sh
LOG_DAYS=30        # or: forever
```

in `~/.config/fewparts.env`, and then `systemctl --user restart fewparts`. The files are in `conversations/`, next to the database. Only your account can read them, and a file goes when it is older than those days. With `forever`, only `/forget` takes something out.
If you take the setting out, nothing new is written. What is there stays until you delete it.

## Look into them

You need [jq](https://jqlang.org).

```sh
cd ~/.local/share/fewparts/conversations

# read along
tail -f $(date +%F).jsonl | jq -r '"\n> \(.said // "")\n\(.answer)"'

# the newest answer, with everything on the way to it
tail -n 1 $(date +%F).jsonl | jq .

# everything about one word
grep -hi lamp *.jsonl | jq -r '"\(.at)  \(.said // "") -> \(.answer)"'

# how long each model takes
jq -r '.steps[]? | select(.model) | "\(.model) \(.seconds)"' *.jsonl | sort | awk '{n[$1]++; s[$1]+=$2} END {for (m in n) print m, n[m], "answers,", s[m]/n[m], "s each"}'

# where the program had to correct a model
jq -c 'select(any(.steps[]?; .remark)) | [.said, (.steps[] | .remark // empty)]' *.jsonl
```

One step in a line is one of these:

| It has | It is |
|---|---|
| `picked` | the tool that the program found by meaning, and whether it was `sure` |
| `model` | what a model `wrote` and which tools it `calls`, before any correction, or how it `failed` |
| `tool` | what became of a call: `how` is `ran`, `refused`, `skipped` (nothing had to be done, or only the model got to know) or `asked`, `by` is who wanted it, and `said` is what came out |
| `remark` | what the program told the model about its answer |
| `told` | a reminder that came before this message, which the model then sees too |

## What /forget does here

It takes out, before the item itself goes:

- every line with the item in it. The program knows by the number which items went along with a message
- every line with its words in it, also if they only stand in an answer. Of a long text, eight words in a row are enough
- every line for which the model still had such a line in view, because it may have said the same in other words

The answer says how many lines that were. Three things to know:

- **An item of one word** takes every line with that word along. **A pinned text** goes along with every message, so without it hardly a line is left.
- **What you told it in other words**, without the item in view, stays. Look with `grep`.
- **The backups** of the database still have the item until they are too old, a week with the usual timer. They never have these files, but they do have the conversations that you can still go on with, see below.

## The conversations that go on

These files are only for you to look into. The bot goes on with a conversation after a restart from the database, with or without `LOG_DAYS`. That has what was said and answered, and what the tools said,
until `/new`. `/forget` reaches it by the same rules. Nobody has to read it, so it is in no form that is nice to read.

## What it costs

Nothing for the model, and one write for each message. A message took about 1 KB in the tests, and one with a long list from a tool up to 5 KB or so. `/forget` reads all of it: three years with 30 long messages a day took 2.4 seconds here. The start of the program reads none of it. A lock keeps several programs from writing over each other, but not on Windows.

**Switch when** you want to ask questions about months of conversations. Then SQLite can read the lines with its JSON functions, and `core.Log` is the interface to write a second adapter for.

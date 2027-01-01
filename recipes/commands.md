# Let it run commands

**When:** you want to ask for things that no tool was written for: "which python is this?", "what is big in /var/log?"
**When not:** you always want the same few looks. [Checks](checks.md) are fixed, need no yes, and no second user.

```sh
COMMANDS=on HANDS=lab@127.0.0.1 fewparts serve
```

## Where the wall is

**In the user that runs them, and not in the program.** Nobody can tell from a command what it does. A list of forbidden words stops `rm`, but not the thousand other ways to delete a file. So there is no such list. The commands run as another user, who owns nothing, over SSH to the same machine. The program refuses to start with its own user, because then a command could read its token and its memory.

What you need: a user without a password, without `sudo`, in no group that gives rights (`docker` is as good as root), with its own SSH key, and limits for memory and processes. Your home folder has to be closed to it.

## What you see

> This would run as lab@127.0.0.1:
>
> du -sh /var/log/* | sort -h | tail -3
>
> Should I? Answer yes, no, or always, if exactly this never needs a yes again.

In Telegram, these are three buttons.

- **One yes is for one command**, exactly as it stands there. If the model wants another one, it asks again. If it wants five, put them into one line, and you read that line.
- **Only a clear yes counts.** "ok, but later" and "please don't" run nothing. Neither does a yes that comes after something else.
- **always** is for this text, letter by letter. `/disallow` shows what is allowed, and takes it back. Think twice before you allow a script: what counts is its name, and its content can change.
- What a command prints is text from others. It can't answer the question for you, and after it, saving something needs a yes too.
- After your yes, the model reads what came out and goes on. You see up to 25 lines, the first five and the end. The model can read all of it, in parts.
- `/run df -h` runs at once, because you typed it.
- The model knows from the system who runs its commands, and that your home folder is closed to that user. So "nothing found" comes with a word about what it couldn't see.

## Limits

| | |
|---|---|
| Time | 60 seconds. Then the command and what it started are stopped. Some of it may have happened by then |
| Output | 64 KB from the beginning and 64 KB from the end. The command isn't stopped because it talks much |
| Questions | Nobody can type an answer. A program that asks gets an empty one. `top` and editors don't work |
| Length | 1,500 bytes, so that the question fits into one message. Signs that nobody can see are refused |
| Stopping | Only the 60 seconds. While a command runs, the bot reads no other message |

Nothing here keeps something alive in the background. A command that gets away from its 60 seconds with `setsid` lives on, inside the limits of its user. `sudo pkill -u lab` ends them all.

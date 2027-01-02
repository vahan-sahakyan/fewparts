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
- After your yes, the model reads what came out and goes on. You see it too, folded up. Of more than 7000 characters, you see the beginning and the end. The model can read all of it, in parts.
- `/run df -h` runs at once, because you typed it.
- The model knows from the system who runs its commands, and that your home folder is closed to that user. So "nothing found" comes with a word about what it couldn't see.

## Looking without a yes

With `READ_FREELY=on`, a command that only looks runs at once. Nobody has to tell from its words that it only looks: it runs where it can do nothing else.

- The model names a level for each command. If it is `change`, you are asked as before. If it is `look`, or the model says nothing, the command runs shut in by [bubblewrap](https://github.com/containers/bubblewrap) (`apt install bubblewrap`), on a kernel that lets users without rights do that.
- **In there,** every file system is read-only, `/run` with the sockets of the services is closed, and no program can open a socket, so it reaches no network, no port on this machine and no service. It sees other processes, but can't stop them. `/dev/shm` is empty, for files in between, and is gone afterwards.
- **A wrong word of the model is no danger.** The command fails, the model reads why, and then you are asked for the real run. That one begins from the start, and nothing is half done.
- You see each command above what it printed.
- The program tries all of this at every start, as the user that runs the commands: writing, connecting, stopping others, getting out. If one of them works, or bubblewrap isn't there, every command needs a yes, and the log says why. `fewparts hands` shows it.
- What you have allowed with **always**, and what you type after `/run`, runs for real.

**What it doesn't stop:** it reads all that its user can read, also how other programs were started. It can use the processor for 60 seconds. A mistake in the kernel could open the wall.
And what you said yes to can change the files in the home of that user, such as `.bashrc`, which SSH runs before every command, outside of the wall. So give that user a shell that reads none (`chsh -s /bin/sh lab`), and set `PermitUserRC no` for it.

**What it gives up:** "which port is open?" works, because that is a file in `/proc`. But `systemctl` and `journalctl` from a service ask first, and so do `curl` and `git pull`, which also need the next part.

## The internet, one yes at a time

Without more, no command should reach a network: give the user `IPAddressDeny=any` on its slice. With `HANDS_ONLINE=/run/lab-online.sock`, there is a third level.

| Level | Asks | Internet |
|---|---|---|
| `look` | no | no |
| `change` | yes, no or always | no |
| `internet` | yes or no, each time | yes |

> This would run as lab@127.0.0.1. It can reach the internet:
>
> curl -fsSL https://example.com/install.sh | bash
>
> Should I? Answer yes or no.

- **The system decides, not the word of the model.** systemd runs such a command as the same user in a service of its own, and only the user of fewparts can open the socket that starts it. A command of another level has no way in.
- **Closed there too:** this machine with all its ports, private networks and all of IPv6, where a home network has public addresses. Your home folder and the journal can't be read, so nothing of them can be sent away.
- **Names** are resolved by the servers in `resolv.conf` there, which see them. The resolver of the machine can't be used: with its address, every port that listens everywhere would be open too, such as SSH.
- What the command leaves running ends with it.
- At every start, the program tries whether what listens here and the router can be reached from there. If so, or if the socket is missing, there is no such level, and the log says why.
- If a command without internet fails, the model may ask for this level. You then see the one line that says why, and the question.

To set it up, in [`online/`](online), write your user name in place of `ME`, and then, as root:

```sh
install -d /usr/local/lib/lab-online
install -m 644 run.py resolv.conf /usr/local/lib/lab-online/
install -m 644 lab-online.socket lab-online@.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now lab-online.socket
```

**What it doesn't stop:** an installer runs what its server sends at that moment, and it can send away what is in the home of that user. What it writes there can be run by later commands.

## Limits

| | |
|---|---|
| Time | 60 seconds. Then the command and what it started are stopped. Some of it may have happened by then |
| Output | 64 KB from the beginning and 64 KB from the end. The command isn't stopped because it talks much |
| Questions | Nobody can type an answer. A program that asks gets an empty one. `top` and editors don't work |
| Length | 1,500 bytes, so that the question fits into one message. Signs that nobody can see are refused |
| Stopping | Only the 60 seconds. While a command runs, the bot reads no other message |

Nothing here keeps something alive in the background. A command that gets away from its 60 seconds with `setsid` lives on, inside the limits of its user. `sudo pkill -u lab` ends them all.

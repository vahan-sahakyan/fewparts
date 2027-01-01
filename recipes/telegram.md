# From your phone, with Telegram

**A Telegram bot** as a way in to the harness. The code is in [`telegram/`](../telegram/bot.go) and `bot.go`,
and what a message means is decided in [`core/`](../core/agent.go).

**Use it when** you want your program in your pocket, for you alone. The program asks Telegram for new messages, so no port is opened and no domain is needed.

**Not when** the texts must stay private. They pass through Telegram's servers, and bot chats are not end-to-end encrypted. Keep passwords out of it.

## Set it up

1. In Telegram, open **@BotFather** and send `/newbot`. Pick a name, then a username that ends in `bot`. It answers with a token. Treat it like a password.
2. In a terminal, after `deploy.sh` ran once:

   ```sh
   ssh -t user@host 'bin/fewparts telegram && systemctl --user restart fewparts'
   ```

   Paste the token when it asks. It stays invisible, and it is in no command and no history.
3. The terminal shows a code. Send it to your bot from your own account. The bot answers "Paired", and from then on it answers only you.

The token and your account number are now in `~/.config/fewparts.env`, which only your user can read.

## A topic for each conversation

You can have several conversations, each with a context of its own, and come back to one days later. What you only tell in one stays in it. What you save with "remember ...", and what a strong model finds worth keeping, is for all of them, and so are the reminders and the tools. A search goes through everything, and says what is from another conversation.

1. In **@BotFather**, open its app with the button next to the text field, choose your bot, and switch on **Threaded mode** in its settings. Let users create topics too, if it asks.
2. That is all. The program looks for itself, and needs no restart.

| You write | It does |
|---|---|
| outside of any topic | opens a new one, answers there, and leaves you a link. Telegram's own apps may open the topic for you, and then you are in it already |
| in a topic | goes on there, and knows what was said there |
| a command like `/find` outside | answers right there, because that is no conversation |
| `yes`, `did you do it?`, `/new` | is about this topic only |

A reminder comes back to the topic where you set it. If you deleted that one, the reminder gets a new one. Deleting a topic in Telegram doesn't delete what the program has of it, because Telegram tells nobody. Send `/new` in it first.

If topics are off, or Telegram refuses one, the whole chat is one conversation.
Telegram takes [15% of what a bot with topics sells for Stars](https://telegram.org/tos/bot-developers). This one sells nothing.

## Use it

You just write to it:

| You send | It does |
|---|---|
| `What could I cook tonight?` | talks to you, with the conversation so far and what fits from memory |
| `Remember the lamp is on the top shelf` | keeps it in your own words, and offers an undo. `Հիշիր` and `Запомни` work too |
| `Where is the lamp?` | answers with what is in memory, and shows it below the answer |
| `Remind me tomorrow at 9 to call mom` | sets it right away, says when it comes, and offers an undo. If the time is missing or could mean two things, it asks |
| `Remind me every weekday at 8:15 to pack lunch` | the same, again and again. Also `every 2 hours`, `every monday and friday`, `every month on the 5th` or `every 14 march` |
| `Did you remind me?` | tells you what came and what is still to come, from the reminders themselves |
| something it isn't sure about | gets a question like `Should I save that?`. Press a button, or type yes or no |
| `What can you do?`, `which model are you?` | says what it runs in, which model answers, how much is in memory, and lists its tools, all from what is really there. `/help` always works |
| `What do you have memorized?` | shows the entries, as they are. With a strong model, also `what did I tell you since Monday?` |
| `How is the server doing?` | needs a strong model or a [model for meanings](local-model.md). `/status` always works. For more, like waiting updates, [write a list of checks](checks.md) |
| `/find`, `/find lamp`, `/forget 12`, `/pin TEXT`, `/reminders`, `/cancel 7` | without the model |
| `/new` | forgets this conversation, but not what is in memory |

Under every question with fixed answers stand buttons, and under what can be taken back stands **Undo**. A press counts once, and only for the question above it:
after an answer, a newer question, `/new` or a restart, an old button does nothing and says so. After a press, the message shows what you chose. Typing works as before.

What a command said is folded up below the answer: tap it to read all of it. If the model has nothing to add, you get the output alone. Code, bold words and headings of the model look like that, and not like stars and backticks.

Ask for a chart of something, and it comes as a picture below the answer. Every number in it stands in the conversation: you wrote it, it was in memory, or a tool printed it. `/chart` draws what you type behind it, a name and a number in each line: `Monday,5`. The font has Latin, Greek and Cyrillic letters. With others, the numbers come in words.

Tell the model who it is, and set your time zone, in `~/.config/fewparts.env`:

```sh
MODEL_ABOUT="Your name is Ada. You run on a small server at home."
TZ=Europe/Paris
```

What you tell the bot goes into memory by itself, on your own machine, so that it still knows it next week. The message gets a ✍ from the program.
**Go by that mark and not by the model's words**, because a small model says "noted" whenever it likes. Everything you write is kept, except questions and short courtesies like "thank you". Those get no mark. If a strong model answers, it also leaves out what doesn't look worth keeping.
It goes along with a later message only if it fits better than anything the bot knows about its tools and about small talk.
`/find` shows what is there, and `/forget` deletes it. With `KEEP_SAID=off`, only what you save is kept, and below everything else the program says that it isn't saved.

A small model makes things up. What stands below an answer, after "From memory", is what you really told it.

## How it keeps every message

Telegram keeps a message until the program says that it is done, for [at most 24 hours](https://core.telegram.org/bots/api#getting-updates).
The program says so only after it saved the note and sent the reply. A crash in between means that the same message comes again,
so each thing that is saved carries a key, and the same key is saved once.
A reminder is marked as done only after it was sent, so in the worst moment for a crash it comes twice.

## What it costs

| | |
|---|---|
| Dependencies | none for the messages. For pictures, [`golang.org/x/image`](https://pkg.go.dev/golang.org/x/image) from the makers of Go, with the font in it |
| Binary | 0.2 MB of 11.9 MB, and 0.9 MB more for pictures |
| Memory of the whole program, with the bot working | 19 MB |

## What happened when it broke

Against a stand-in for Telegram, over HTTPS:

| | |
|---|---|
| `kill -9` while messages kept coming, 91 times | 350 things to remember sent, 350 saved, none twice. Some replies came twice |
| `kill -9` between setting a reminder and its time | the reminder came, once |
| Lost connections, errors and "too many requests" at every step | nothing lost, nothing twice |
| Strangers, and the owner in a group | no reply, nothing read, nothing saved |
| The model stopped | you get what is in memory instead |
| A model that took long | "typing" until the answer, and a message after 20 seconds |
| The token | in no log and no error message |

**Not tested:** Telegram itself, topics and pictures above all, and several days without a restart.

Good to know:

- If the program is off for more than 24 hours, Telegram drops what you sent before that.
- Messages are handled one by one. What you send while the model works waits for the answer.
- Times are read by code, in English, Armenian and Russian. A reminder that repeats has no end: cancel it when you've had enough.
- If the program was off for days, a reminder that repeats comes once, late, and then goes on as usual.
- If Telegram refuses a reminder, it stays set and is tried again, at most every 10 minutes.
- Only text is read. Photos, voice messages and edits get a reply that says so.
- The token got out? Get a new one from @BotFather, then repeat step 2.

## Switch when

- Others should use it too: then memory needs an owner, and the bot needs a list of accounts.
- The texts must not pass through Telegram: put a web page on `web.go`, behind an SSH tunnel or a private network.

## Another messenger

`core/` knows nothing about Telegram. [Slack](slack.md) is the second one. For Signal or anything else, write a package next to them that

1. receives messages, and lets through only yours,
2. keeps one `*core.Agent` and calls its `Reply` with the text, the time, a key that stays the same when a message is delivered again, and a name for the conversation. The name can be anything, as long as it begins with the messenger's own.
   If it has buttons or a menu, it calls `Answer` in place of `Reply`, and shows its `Choices` and `Charts`,
3. sends the reply, and tells the messenger that the message is done only after that, if it allows it,
4. gives `remind.Worker` a function that sends a text to a conversation and returns an error if it did not arrive, if you want reminders there.

Then start it in `bot.go`, next to the other two.

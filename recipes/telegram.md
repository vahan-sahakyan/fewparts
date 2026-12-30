# From your phone, with Telegram

**A Telegram bot** that calls the same core as the command line and the HTTP API. The code is in [`telegram/`](../telegram/bot.go) and `bot.go`,
and what a message means is decided in [`chat/`](../chat/chat.go).

**Use it when** you want your program in your pocket, for you alone. The program asks Telegram for new messages, so no port is opened and no domain is needed.

**Not when** the texts must stay private. They pass through Telegram's servers, and bot chats are not end-to-end encrypted. Keep passwords out of it.

## Set it up

1. In Telegram, open **@BotFather** and send `/newbot`. Pick a name, then a username that ends in `bot`. It answers with a token. Treat it like a password.
2. In a terminal, after `deploy.sh` ran once:

   ```sh
   ssh -t user@host 'bin/inbox telegram && systemctl --user restart inbox'
   ```

   Paste the token when it asks. It stays invisible, and it is in no command and no history.
3. The terminal shows a code. Send it to your bot from your own account. The bot answers "Paired", and from then on it answers only you.

The token and your account number are now in `~/.config/inbox.env`, which only your user can read.

## Use it

With a model, you just write to it:

| You send | It does |
|---|---|
| `What could I cook tonight?` | talks to you, and remembers the last few messages |
| `Remember the lamp is on the top shelf` | saves it, and offers an undo. `Հիշիր` and `Запомни` work too |
| `Where is the lamp?` | answers with your notes in mind, and shows the notes that match |
| `/ask where is the lamp` | answers from the notes alone, or says that nothing is saved |
| `/find lamp` | lists the notes with that word, without the model |
| `/pin TEXT`, `/save TEXT`, `/delete 12` | as on the command line |
| `/new` | forgets the conversation, but not the notes |

Tell the model who it is, and set your time zone, in `~/.config/inbox.env`:

```sh
MODEL_ABOUT="Your name is Ada. You run on a small server at home."
TZ=Europe/Paris
```

In a conversation a small model makes things up. `/ask` does that less, because it sees nothing but your notes, and it isn't called at all when none match.

Without a model, a question mark means a question, and everything else is saved as a note.

The conversation is kept in memory only, about 1,800 bytes of it. A restart forgets it.

## How it keeps every message

Telegram keeps a message until the program says that it is done, for [at most 24 hours](https://core.telegram.org/bots/api#getting-updates).
The program says so only after it saved the note and sent the reply. A crash in between means that the same message comes again,
so each note carries a key, and the same key is saved once.

## What it costs

| | |
|---|---|
| Dependencies | none |
| Binary | 0.2 MB more |
| Memory of the whole program, with the bot working | 19 MB |

## What happened when it broke

Against a stand-in for Telegram, over HTTPS:

| | |
|---|---|
| `kill -9` while messages kept coming, 91 times | 350 notes sent, 350 saved, none twice. Some replies came twice |
| Lost connections, errors and "too many requests" at every step | nothing lost, nothing twice |
| Strangers, and the owner in a group | no reply, nothing read, nothing saved |
| The model stopped | you get the matching notes instead |
| A model that took long | "typing" until the answer, and a message after 20 seconds |
| The token | in no log and no error message |

**Not tested:** Telegram itself, and several days without a restart.

Good to know:

- If the program is off for more than 24 hours, Telegram drops what you sent before that.
- Messages are handled one by one. A note sent while the model works is saved after the answer.
- About a minute after a save, the model gives the note a hidden title with other words for it, so that `I'm locked out` can find the spare key.
  Your own words count double, and a poor title only means that the note is found by its own words, or now and then when it shouldn't be.
- Only text is read. Photos, voice messages and edits get a reply that says so.
- The token got out? Get a new one from @BotFather, then repeat step 2.

## Switch when

- Others should use it too: then notes need an owner, and the bot needs a list of accounts.
- The texts must not pass through Telegram: put a web page on `web.go`, behind an SSH tunnel or a private network.

## Another messenger

`chat/` knows nothing about Telegram, and `core/` knows nothing about chats. For Slack, Signal or anything else, write a package next to `telegram/` that

1. receives messages, and lets through only yours,
2. keeps one `&chat.Chat{Core: c}` and calls its `Reply` with the text, the time and a key that stays the same when a message is delivered again,
3. sends the reply, and tells the messenger that the message is done only after that, if it allows it.

Then start it in `main.go`, next to the Telegram bot. No other messenger was built or tested yet.

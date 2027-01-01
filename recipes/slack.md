# From Slack, with a thread for each conversation

**A Slack app** as a way in to the harness, beside [Telegram](telegram.md) or in place of it. The code is in [`slack/`](../slack/bot.go) and `bot.go`.

**Use it when** you want many conversations next to each other, each with a context of its own. Every message in a channel begins one, and its thread goes on with it.
Memory, reminders and tools are the same as in every other way in. The program opens the connection to Slack itself ([Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode/)), so no port is opened and no domain is needed.

**Not when** the texts must stay private. They pass through Slack's servers, and whoever runs the workspace may be able to read them. On a computer that a company looks after, others may read along too. Keep passwords out of it.

## Set it up

**1. A place for you alone.** A workspace of its own is best: [create one](https://slack.com/help/articles/206845317-Create-a-Slack-workspace), and invite nobody. One email address [works for several](https://slack.com/help/articles/212681477-Sign-in-to-Slack). A private channel in another workspace works as well.
Make a **private** channel there, for example `lab`.

**2. The app.** At [api.slack.com/apps](https://api.slack.com/apps), choose **Create New App**, then **From a manifest**, pick the workspace, and paste this as YAML. Change the two names if you like.

```yaml
display_information:
  name: Fewparts
  description: My own assistant, for me alone
features:
  app_home:
    home_tab_enabled: false
    messages_tab_enabled: true
    messages_tab_read_only_enabled: false
  bot_user:
    display_name: Fewparts
    always_online: false
oauth_config:
  scopes:
    bot:
      - chat:write
      - groups:history
      - groups:read
      - im:history
      - reactions:write
settings:
  event_subscriptions:
    bot_events:
      - message.groups
      - message.im
  interactivity:
    is_enabled: true
  org_deploy_enabled: false
  socket_mode_enabled: true
  token_rotation_enabled: false
```

| It may | For |
|---|---|
| `chat:write` | answers and buttons |
| `groups:history`, `im:history` | what you write in private channels where it is, and to it directly. It gets nothing from public channels |
| `groups:read` | to see whether anybody else is in the channel |
| `reactions:write` | ✍ when something was kept, and an hourglass while it works |

**3. Two tokens.** Treat both like passwords.

- **App-level token:** under **Basic Information**, **App-Level Tokens**, generate one with the scope `connections:write`. It begins with `xapp-`.
- **Bot token:** under **Install App**, install it to the workspace. It begins with `xoxb-`.

**4. Connect it,** after `deploy.sh` ran once:

```sh
ssh -t user@host 'bin/fewparts slack && systemctl --user restart fewparts'
```

Paste the two tokens when it asks. They stay invisible, and they are in no command and no history. Then it shows a code. Open the app in Slack under **Apps**, and send it the code. It answers "Paired", and from then on it answers only you.
The tokens and your user are now in `~/.config/fewparts.env`, which only your own account can read.

If Slack was connected before, stop the service first, or the code may reach the program that still runs.

**5. Bring it in:** write `/invite @Fewparts` in your channel.

## Use it

| You write | It does |
|---|---|
| in the channel | begins a conversation, and answers in the thread of your message |
| in a thread | goes on there, and knows what was said there, also days later |
| to the app directly | the same: each message begins a conversation, and its thread goes on |
| a command, with `!` in place of `/`: `!find lamp` | as in Telegram. Slack takes what begins with `/` for a command of its own, and never sends it here. So all texts show `!` in Slack |

Questions have buttons, and so has what can be taken back. A press counts once, and only for the question above it. Typing works as well.
What a command said is folded up below the answer.

A [chart](https://docs.slack.dev/reference/block-kit/blocks/data-visualization-block) is drawn by Slack itself, so the app needs no right to upload files. It takes 20 rows, and names of 20 characters. Longer ones lose their middle. If Slack refuses a chart, the numbers come in words.

A reminder comes back to the thread where you set it. If that one is gone, or somebody else has come into the channel, it comes to you directly. If Telegram is connected too, each reminder goes to the one where you set it.

## Who gets an answer

You, where nobody else can read it. Everybody else gets nothing, and their presses do nothing. If there is a third member in the channel, a person or another app, it doesn't answer you there either, because what it finds on your computer is for you. It looks at every message.
A new member can read what was said before, as in every private channel.

## How it keeps every message

Slack wants to hear within three seconds that a message has arrived, and no model is that quick. So the program says so at once, and answers after that.

- **The same message twice** is handled once. After a restart, a thing that was saved is not saved again, and no old yes counts.
- **If the program is killed while it works on a message,** that one gets no answer. Send it again. Telegram is better at this, because there a message counts as done only after the answer.
- **If it is off,** Slack tries again [three times within about five minutes](https://docs.slack.dev/apis/events-api/). What you write during a longer stop gets no answer.
- **Slack closes every connection** after some hours. The program opens the next one.

## What it costs

| | |
|---|---|
| Dependencies | one, [`github.com/coder/websocket`](https://github.com/coder/websocket), which needs no others. Socket Mode needs WebSocket, and Go has none of its own. A client by hand would be a few hundred lines about frames and closing, which others have tested for years |
| Binary | 0.3 MB of 12.9 MB |
| Slack | nothing. The [free plan](https://slack.com/help/articles/27204752526611-Feature-limitations-on-the-free-version-of-Slack) shows the last 90 days, and deletes after a year. The program keeps its conversations itself |

## Tested

Against a stand-in for Slack that sends again what nobody confirmed: threads apart and after a restart, strangers, bots and public channels, a third member who comes in after the question, two fingers on one button, old buttons, cut connections, errors and "too many requests", a deleted thread, pairing, and that no token is in a log or an error.

**Not tested:** Slack itself. Above all how the folded output, a chart and the model's Markdown look there. If Slack refuses an answer with buttons and blocks, it comes as plain text.

## Switch when

- Others should use it too: then memory needs an owner, and the bot needs a list of users.
- No message may get lost: use Telegram.

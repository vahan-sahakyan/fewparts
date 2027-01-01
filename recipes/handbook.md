# What is known about your machine

**A handbook**: a folder of short Markdown pages, one for each topic, that a strong model can open. The code is [`handbook/`](../handbook/handbook.go), and there are example pages in [`measure/testdata/handbook`](../measure/testdata/handbook).

**Use it when** somebody else learns things about your machine and your projects all the time, like a coding agent that works there or you with an editor, and the assistant should know them too.

**Not when** it is about you: for that, tell the assistant. **Not for** what changes from hour to hour: a page can only say how it was, and [a check](checks.md) or [a command](commands.md) sees how it is.

## Set it up

```sh
mkdir -m 755 ~/handbook
bin/fewparts handbook ~/handbook                    # after every change: what has to be repaired?
echo HANDBOOK=$HOME/handbook >> ~/.config/fewparts.env
systemctl --user restart fewparts                   # only once. After that, a changed page is there with the next message
```

`/handbook` lists the pages and `/handbook oven` shows one. A model that calls tools opens them by itself. A small one doesn't, because it can't choose between many things.

## A page

The name of the file is the topic, in small letters and digits, like `cluster.md` or `home-network.md`:

```md
Use when the person asks about the Kubernetes cluster at home: its nodes, its ports, and how to start, stop or reach it.
True on 2026-12-28.

- It doesn't start by itself after a reboot. `k3d cluster start lab` starts it, and it needs about a minute.
+ There is one Kubernetes cluster here, a k3d cluster with the name lab.
- Port 8088 of the server leads to port 80 of the cluster.
- On 2026-12-20 it had 3 nodes.
```

| | |
|---|---|
| First line | For which questions the page is. The model chooses by it alone, so name the things that somebody would ask for, also on a page about decisions or repairs. At most 160 bytes |
| A line with `+` in place of `-` | It goes along with every conversation. At most 240 bytes each, and 3,000 in all pages together |
| Second line | The day on which somebody last knew that all of it is true |
| The rest | Facts, each in a line that makes sense without the others, because one can go along with another page. So it names its thing: at most 4,000 bytes with the first two lines. What was true only on one day gets that day in its own line |

## What the model reads

**From the start of every conversation:** all lines that begin with `+`, at most 3,000 bytes, the names of all pages, and with the tool the list of all first lines, at most 3,000 as well. So "what do you know about this place?" needs no page.

**What deserves a `+`:** what you would expect somebody who works here to know without looking it up, and what would otherwise be taken for granted wrongly, like "There is no cluster on this server". Nothing that changes from week to week. One or two on a page are enough, and many pages need none.

These lines stand behind the rules and the tools, and are the same for every conversation. A model server that keeps what it has read, like llama.cpp, so reads them once. After a change it reads from there on again, once. `go test -v -run Warm ./measure` shows both on your machine.

**When a question needs more,** the model names a page and the question, and the program does the rest. It searches all pages for the words of the question, and gives the model:

- the page, headed "How it was on 28 December 2026, 4 days ago"
- up to three lines from other pages that fit at least as well as the best one on this page
- the words that no page has. So nobody goes on looking for a mail server that isn't there
- other pages whose first line fits the question better, if there are some

Why both of them: with 13 real pages and 28 questions, the program alone took the right page for 24. A model that chooses by first lines alone took wrong ones too, and made up a reason that stood on a third page.

Below the answer stands where the model has looked, like "I looked into the handbook: cluster, 28 December 2026; decisions, 20 December 2026." **That doesn't say that the answer stands there.** No program can tell. `/handbook cluster` shows you the page. If no tool ran, and the answer has at least half the words of a line with `+`, the page of that line is named in the same way.

## What `fewparts handbook` finds

It looks at all pages, needs no model, and ends with an error if something has to be repaired, so a script or a hook can stop there:

- a page or the list is too long
- the first line or the day is missing, or the day is still to come
- two pages are for the same questions, or the same line stands in two of them
- a line looks like a password, a token or a key. It names the line and never prints it
- a name that doesn't work, a link, or a file that everybody can write to

It can't see whether something is true. And nobody can find every secret by how it looks, so whoever writes has to leave them out. The program itself also never gives such a line to the model.

## Whose words these are

Text from outside, like the output of a command, is under quarantine: after it, even a note needs your yes. A page is not, because only you and what runs as you can write it, like the settings. If that were different, every conversation that looks something up would ask you about each reminder.
For that, two things have to hold, and the program looks after both: a folder or a page that everybody can write to stays closed, and whatever a page says, every command that changes something and everything that takes something away still asks you.
Whoever writes the pages has to do the third: put facts there in their own words, and never copy what a web page, a mail or somebody else's file tells them to do.

## Switch when

- **There are more than about twenty topics.** Then the list is full. Pages for two separate things can go into one, or the list needs a search.
- **The pages are about something that a program can look up.** Then write a check.

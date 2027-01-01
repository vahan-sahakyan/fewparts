# A small local model

**llama.cpp + LFM2.5-1.2B-Instruct**, behind the `Model` interface.

**Use it when** the job is narrow (short talk, answer from given text), the data should stay at home, and some seconds are fine.

**Not when** plain code can do it, or the task needs real reasoning. Use a bigger machine or a paid API then. Only the settings change.

## What it costs on a weak machine

Measured on an Intel Pentium Gold 5405U: 2 cores, 4 threads, no AVX, 3.7 GB of RAM. llama.cpp build b13815, the ready-made Ubuntu x64 one.

| File format | Threads | Reads, tokens/s | Writes, tokens/s |
|---|---|---|---|
| **Q4_0** | 4 | **14.8** | **9.8** |
| Q4_0 | 2 | 13.9 | 8.9 |
| Q4_K_M | 4 | 6.2 | 4.9 |
| Q4_K_M | 2 | 5.8 | 4.5 |

250 tokens read, 50 written, 3 repeats.

As a server, with Q4_0 and 4 threads:

| | |
|---|---|
| One answer from about 210 words of notes | 23.5 to 24.9 seconds, 22 of them spent reading |
| Memory, at its peak | 767 MiB |
| Memory, asleep | 52 MiB |
| Correct answers | 3 of 3, which is too few to judge quality |

What that teaches:

- **Without AVX, take Q4_0.** Q4_K_M, the usual default, was less than half as fast.
- **Send less text.** Reading is nearly all of the wait.

## Run it

Put `llama-server` and the model in `~/llama`, the model as `model.gguf`. Copy `run/model.service` to `~/.config/systemd/user/`, then:

```sh
systemctl --user enable --now model
echo "MODEL_URL=http://127.0.0.1:8081/v1" >> ~/.config/fewparts.env
systemctl --user restart fewparts
```

llama.cpp picks its own number of threads. If a test shows that another number is faster, as 4 was here, set it with
`systemctl --user edit model` and these two lines: `[Service]` and `Environment=LLAMA_ARG_THREADS=4`.

The program cuts what it sends to fit `MODEL_CONTEXT`, 2,048 tokens unless you say otherwise. It has to be the same number as `-c` in the unit.

Check the connection from the repository: `MODEL_URL=http://127.0.0.1:8081/v1 go test -v ./llm`

The unit changes defaults that hurt here: a short context (`-c 2048`), one request at a time (`-np 1`),
little memory for other conversations (`--cache-ram 128`, see below), and the two that matter for reading less:

## Read less

Reading is most of the wait, and llama.cpp keeps what it has read. But this family of models can't step back in what it read, only go on from the end
or from a restore point. So the harness never changes what it already sent. We counted what the server read again, with llama.cpp b13815 and a tiny model
of the same type with random weights. It writes nonsense, but the counting is the same:

| | Read for a new message in a conversation |
|---|---|
| Older messages change a little, LFM2.5 | up to 516 tokens, plus the new message |
| Older messages stay as they were | the new message |
| The same, with a list of tools in the prompt | the new message |

Two things do change what was sent, on purpose: a sentence that claims what no tool did leaves the conversation, and so does a remark of the program to a model.
A small model would copy the one and believe the other. The next message then reads about 70 tokens and the changed answer again.

- `--prompt-hints off`: llama.cpp adds a remark about tools to your last message, and takes it out again with the next one. Then it reads again from there.
- `-ub 64`: the restore point is that much, and 4 more, before the end of the prompt. The default is 512. This makes it cheap when a prompt does change.
  Smaller steps may make reading a little slower. **Not measured yet** on the Pentium.

The unit does not let the model unload when it is idle. That would free about 700 MiB, and the next message would read the whole conversation again:
in a count like the one above, 908 tokens instead of 63. If you need the memory more, add `--sleep-idle-seconds 300`.

### Several conversations

With one slot, the server has read one conversation. When you change to another, it reads that one from its beginning, and again when you come back.
`--cache-ram 128` lets it put the last ones aside, in 128 MiB at most. The same count, with two conversations of 7 to 9 messages:

| | Read for the first message after a change |
|---|---|
| `--cache-ram 0` | the whole conversation, 751 to 978 tokens |
| `--cache-ram 128` | the new message, 54 tokens |

llama.cpp puts a conversation aside only if the next one shares less than half of it. The list of tools is the same in all of them, so for a model that calls tools
a short conversation is read again, and only a long one is put aside. `FULL=on go test -v -run Switch ./measure` measures it on your machine.

## A second model, for meanings

"I'm locked out" and "The spare key is under the flowerpot" share no word. A model that turns texts into vectors knows that they belong together.
It writes nothing, and it is quick because it is small. Put one in `~/llama/embed.gguf`, copy `run/embed.service` as above, and add this to `~/.config/fewparts.env`.
The two prefixes are for EmbeddingGemma. Other models want other ones, or none:

```sh
EMBED_URL=http://127.0.0.1:8082/v1
EMBED_QUESTION="task: search result | query: "
EMBED_TEXT="title: none | text: "
```

Then let it show you how near is near enough, and set `EMBED_LEAST` for memory, and `EMBED_LEAST_TOOL`, `EMBED_MARGIN` and `EMBED_UNSURE` for choosing a tool.
Between sure and not at all, the assistant asks, so a number that is a little off costs you a question and not a wrong step:

```sh
EMBED_URL=http://127.0.0.1:8082/v1 EMBED_QUESTION="task: search result | query: " EMBED_TEXT="title: none | text: " \
  go test -v -count=1 -run 'Find|Pick' ./measure
```

On the Pentium, EmbeddingGemma 300M (Q8_0) needs 0.4 seconds for a message and 388 MiB at its peak. Words alone find 6 of the 18 notes in that test.
With it and `EMBED_LEAST=0.4`, the default, it is 9, and it stays quiet for 18 of 22 messages that no note fits.
When the program starts, it needs about half a minute more, for the examples of the tools.

## A model that thinks first

Its thoughts stay out of the replies and out of the conversation. Give it room for them: `-n 200` in the unit is too little, and so were 700 for a 1.7B model that thinks.
At `DRIVER_URL` a quarter of `DRIVER_CONTEXT` stays free for thoughts and the answer, so 2,048 tokens of 8,192. Don't set `-n` on that server below it.
If a model uses all of that up without an answer, it gets one nudge. If that doesn't help, the next model takes the message. If you can turn thinking off, try that too: it's faster, and may choose worse.

**Tested:** `model.service` and the `llm` adapter, with a real llama-server and a tiny model of random weights. That proves the connection, the tool messages, and what a sleep costs.
**Not tested:** the memory limit in `model.service`.

llama.cpp changes daily, so keep the build that works. The model has its own licence with conditions for large companies. Read it before commercial use.

## Switch when

- Answers are wrong too often: compare models with `FULL=on go test -v ./measure` first.
- It is too slow: fewer notes in the prompt, then a faster machine, then a paid API.

## A stronger model on another computer

The small model can talk. A strong one can use the tools by itself, but it needs more memory than an old server has. A laptop will do, also if it isn't always there:

```sh
DRIVER_URL=http://127.0.0.1:8090/v1   # in ~/.config/fewparts.env on the server
DRIVER_CONTEXT=16384                  # what the model server was started with, at least 8192
```

The address is on the server itself, because the laptop opens a tunnel to it, and so its model server needs no open port:

```sh
ssh -N -R 127.0.0.1:8090:127.0.0.1:8080 user@server    # on the laptop
```

When the laptop is gone, the small model answers within a few seconds. Then the program picks the tools again.
Measure the strong one first, on the laptop: `FULL=on MODEL_URL=http://127.0.0.1:8080/v1 go test -v -count=1 -timeout 60m -run 'Drive$|Crowd' ./measure`

**Tested** with stand-ins for both servers, also one that falls asleep in the middle of an answer. **Not yet** with a real laptop.

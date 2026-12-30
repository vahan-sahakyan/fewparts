# A small local model

**llama.cpp + LFM2.5-1.2B-Instruct**, behind the `Model` interface.

**Use it when** the job is narrow (answer from given text, pull out fields, sort into groups), the data should stay at home, and half a minute is fine.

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
echo "MODEL_URL=http://127.0.0.1:8081/v1" >> ~/.config/inbox.env
systemctl --user restart inbox
```

llama.cpp picks its own number of threads. If a test shows that another number is faster, as 4 was here, set it with
`systemctl --user edit model` and these two lines: `[Service]` and `Environment=LLAMA_ARG_THREADS=4`.

For `ask`, the program sends at most 600 bytes of the question and 2,500 of notes, best match first, so that the prompt fits and the wait stays bearable.
In a chat it sends at most 1,000 of each, after about 1,800 bytes of what was said before.

Check the connection from the repository: `MODEL_URL=http://127.0.0.1:8081/v1 go test -v ./llm`

The unit changes four defaults that hurt on a small machine: a short context (`-c 2048`), one request at a time (`-np 1`),
no prompt cache (`--cache-ram 0`), and unloading when idle (`--sleep-idle-seconds 300`).

**Tested:** `model.service` and the `llm` adapter, with a real llama-server and a tiny model of random weights. That proves the connection, the idle sleep, and that you still get your notes while the model is down.
**Not tested:** the program and LFM2.5 together, and the memory limit in `model.service`.

llama.cpp changes daily, so keep the build that works. The model has its own licence with conditions for large companies. Read it before commercial use.

## Switch when

- Answers are wrong too often: write 20 fixed questions first, then compare models on them.
- It is too slow: fewer notes in the prompt, then a faster machine, then a paid API.

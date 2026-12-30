# Something kept the way you described it

You have a list of what should exist (DNS records, containers, users, files), and reality drifts away from it.

**Start with a loop.** The code is in [`desired/`](desired/desired.go), about 70 lines. It is what a Kubernetes operator does inside.

**Use it when** things change behind your back, or a change can fail halfway.

**Not when** you do it once. Then a script is enough.

## The four rules

1. **Compare the whole picture every time.** Do not try to remember which events you have seen.
2. **Every step is safe to repeat.**
3. **One failure does not stop the rest.** The next round tries again.
4. **If you cannot read the wish list, change nothing.** Otherwise a missing file means "delete everything".

The test breaks every second change, edits a setting by hand and makes the list unreadable. The loop recovers from the first two and leaves things alone in the third.

```sh
go test -v ./recipes/desired
```

## When Kubernetes earns its cost (advice, not tested here)

An operator is this loop plus a place to store the wish list, permissions, and one leader at a time when there are several copies.
If you already run Kubernetes, write an operator and get all of that. If you don't, this loop is not a reason to start.

- **systemd** already restarts a program and limits its memory. For a few programs on one machine, stop there.
- **Docker Compose** fits when most of what you run is other people's software that ships as containers.
- **k3s** fits when you have many services on several machines, or when learning Kubernetes is the goal.
  Its server asks for at least [2 cores and 2 GB of RAM](https://docs.k3s.io/installation/requirements), before your own programs.

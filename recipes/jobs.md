# Background jobs

**A table in the database you already have.** The code is in [`jobs/`](jobs/jobs.go), about 50 lines.

**Use it when** work can wait or must be retried: sending mail, calling slow services, making reports.

**Not when** many different programs need the same stream of events, or need to read old ones again.

## How it works

A worker claims a job by moving its `run_at` a minute into the future. When it finishes, it deletes the job.
If it dies, the minute passes and someone else gets the job. So a job can run twice, and has to be safe to repeat.

Because it is the same database, you can save an order and its "send the receipt" job in one transaction. With a separate queue, one of the two can get lost.

## What it costs

No new program. 4 workers finished about 3,200 empty jobs a second, and each of 2,000 jobs ran exactly once.
Workers have to ask for work, so a job waits up to one polling interval.

```sh
go test -v ./recipes/jobs
```

## Switch when (advice, not tested here)

- **NATS JetStream**, when several programs on several machines need the messages. It is one small binary, and it can store and replay streams.
- **Kafka**, when the history of events is the product: many teams reading the same long log, each at its own pace. It brings brokers, partitions and disk planning with it.

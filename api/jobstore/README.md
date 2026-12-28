# SQL storage for resource API jobs

Use `github.com/gratiflow/flint-go/api/jobstore` with Laravel Go's SQLite,
PostgreSQL or MySQL driver. Register the migration with the host and share the
same table and application key across web and worker processes.

```go
store, err := jobstore.New("flint_api_jobs")
if err != nil {
    return err
}
options.Migrations = append(options.Migrations, store.Migration())
cfg.Jobs = &api.Jobs{Store: store, Version: "v1", Restore: restoreOwner}
```

Here `options` is a `laravel.Options` and `cfg` is an `api.Config`. The host's
`restoreOwner` must verify the original credential and current permissions.
Run the migration before accepting requests. Configure a durable Laravel queue
or provide `Jobs.Dispatch`. Schedule `server.RedispatchJobs(ctx, 100)` to retry
undelivered IDs and recover expired attempts.

Choose a table name of 1–51 lowercase ASCII letters, digits and underscores,
starting with a letter. Reserve the names `<table>_pending` for the shared
dispatch cursor and `<table>_pending_idx` for the index on status, readiness
time and ID. The longest index name fits PostgreSQL's 63-byte limit.
Run `migrate --force` when upgrading an existing jobs table as well. The
migration creates missing objects, preserves existing rows and resumes safely
after interrupted MySQL DDL. Repeating it keeps the cursor position.

The store encrypts the command and result with Laravel's application key.
The job ID, status, attempt number and readiness timestamp remain visible
in SQL. The cursor holds just the last and final readiness times and IDs of
the current pass. Keep old keys available while retained jobs need them.
The host owns retention.

`Pending` moves the cursor in a writer transaction shared by all schedulers.
It visits ready jobs by readiness time and then ID, bounding each pass at
the last ready job so new arrivals cannot delay retries indefinitely. A
short batch can wrap to the beginning. Failed delivery or an unavailable
key cannot keep the first job at the front of every batch. Scanning never
claims a job or changes its lease. A stopped scheduler can resume on another
host, and a missed delivery is eligible again on the next pass.

Claims use the writer and increment the attempt atomically. Only the current
unexpired attempt can finish or call `Defer(ctx, job, delay)`. Pass the running
job unchanged. The store immediately releases its lease and queues the same
attempt until the store clock reaches the time of deferral plus the delay.
Earlier deliveries cannot claim it and `Pending` skips it. A zero delay allows
immediate retry. The next claim increments the attempt. An abandoned running
job still becomes eligible at lease expiry.

Deferral reuses `ready_at` without a schema change. Upgrade all workers and
schedulers before enabling delayed retries because older versions treat every
queued job as immediately ready. Synchronize worker clocks and make external
effects idempotent using `Record.JobID` because a job can run more than once.

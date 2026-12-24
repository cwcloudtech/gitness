---
tags:
  - gitness
---

# Run several instances of the API

You can start as many instances of `gitness-api` as you want behind a load balancer. They only share the database and the directory of the data. There is no Redis and no other queue.

| What is shared | Where |
|---|---|
| Sessions | `gitness_sessions` |
| Background jobs (webhooks, deletions, what follows a push) | `gitness_jobs` |
| Periodic tasks, run by one instance at a time | `gitness_schedules` |
| Locks (two merges in the same branch, for instance) | `gitness_locks` |
| Repositories | the mounted directory |
| Artifacts, job logs, uploads, LFS | the mounted directory, or an [object storage](./configuration.md#object-storage) |

When an instance stops, it finishes the jobs it has begun, and the others take the rest. When it dies, its jobs are taken again by another instance two minutes later at most. A job may then run twice: a webhook can be received a second time.

A job which fails is tried again, with a longer and longer delay, then stays seven days in `gitness_jobs` with its error:

```sql
SELECT kind, last_error, failed_at FROM gitness_jobs WHERE failed_at IS NOT NULL ORDER BY failed_at DESC;
```

## The directory of the data

All the instances must see the same directory, mounted in read and write. On one machine it's the same volume. On several machines it has to be a network file system such as NFS, and git is slower on it. An object storage takes the other files away from it, but not the repositories. Several instances on different machines were not tested yet.

## The SSH host keys

The first instance creates the SSH host keys in the shared directory, and the others read them there. With `GITNESS_SSH_HOST_KEY_DIR`, give the same keys to all of them.

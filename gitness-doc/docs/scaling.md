---
title: "Scale out: run several instances of the API"
sidebar_label: "Run several instances of the API"
description: "Run several instances of the Gitness API behind a load balancer, with PostgreSQL and a shared directory or an S3 object storage, and without Redis."
tags:
  - gitness
---

# Run several instances of the API

You can start as many instances of `gitness-api` as you want behind a load balancer. They only share the database and the directory of the data, or an object storage in its place. There is no Redis and no other queue.

| What is shared | Where |
|---|---|
| Sessions | `gitness_sessions` |
| Background jobs (webhooks, deletions, what follows a push) | `gitness_jobs` |
| Periodic tasks, run by one instance at a time | `gitness_schedules` |
| Locks (two merges in the same branch, for instance) | `gitness_locks` |
| Repositories of the git projects | the mounted directory |
| Repositories of the scion projects | the mounted directory, or a [bucket](./scion.md#storage-in-a-bucket) |
| Artifacts, job logs, uploads, LFS | the mounted directory, or an [object storage](./configuration.md#object-storage) |

When an instance stops, it finishes the jobs it has begun, and the others take the rest. When it dies, its jobs are taken again by another instance two minutes later at most. A job may then run twice: a webhook can be received a second time.

A job which fails is tried again, with a longer and longer delay, then stays seven days in `gitness_jobs` with its error:

```sql
SELECT kind, last_error, failed_at FROM gitness_jobs WHERE failed_at IS NOT NULL ORDER BY failed_at DESC;
```

## Without a shared directory

The instances share no directory when all this is true:

1. all the projects are [scion ones, in a bucket](./scion.md#storage-in-a-bucket);
2. the uploads, the LFS objects, the artifacts and the logs are in an [object storage](./configuration.md#object-storage);
3. `GITNESS_SSH_HOST_KEY_DIR` gives the same host keys to all of them.

They are then stateless: each one only needs an empty local disk, and you can add or remove some with the load. With version 1.12.5, we tested two instances with a disk each, on one computer, which sent changes to the same branch, and killed one of them meanwhile: both had the same history, and no landed change was lost.

## The directory of the data

With git projects, or scion ones on the disk, all the instances must see the same directory, mounted in read and write. On one machine it's the same volume. On several machines it has to be a network file system such as NFS, and git is slower on it. An object storage takes the other files away from it, but not the repositories of git. Several instances on different machines were not tested yet.

## The SSH host keys

The first instance creates the SSH host keys in the shared directory, and the others read them there. With `GITNESS_SSH_HOST_KEY_DIR`, give the same keys to all of them.

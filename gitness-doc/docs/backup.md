---
title: "Back up and restore a self-hosted instance"
sidebar_label: "Back up and restore"
description: "Back up a whole Gitness instance in one file through the API, database, repositories and uploads included, then restore it on another machine."
tags:
  - gitness
---

# Back up and restore

The API writes the backup of the whole instance in one file. It's for the administrators only.

## Start a backup

Create an access token with the `admin_backup` scope, in *User settings > Access tokens*. This scope is only offered to the administrators, and gives nothing but the backups. A token with the `api` scope works too.

```shell
curl -X POST -H "X-Api-Key: $TOKEN" https://git.example.com/v1/backup
```

Or with the [command line](./cli.md):

```shell
gitness admin backup create
gitness admin backup get 12
gitness admin backup ls
```

Or ask the [assistant, or an MCP client](./ai.md): "back up the instance".

The answer comes at once (`202`), and the backup goes on in the server. Follow it with its `id`:

```shell
curl -H "X-Api-Key: $TOKEN" https://git.example.com/v1/backup/12
```

`status` is `running`, `success` or `failed`. The [chats of the instance](./observability.md#discord-slack-and-other-chats) get a message when a backup starts, and its result when it ends. The cause of a failure is in the logs of the API, in the line `backup failed` which has the `cid` of the error, and in these chats: it tells the step (dump of the database, writing of the archive, sending to the bucket…) and the error. With several instances, look at the logs of all of them: only the one which made the backup has it. A backup whose instance stopped becomes `failed` two minutes later.

Only one backup runs at a time, whatever the number of instances: the others are refused with a `409`.

## Delete the old backups

They stay by default. Ask for their deletion when you start a backup:

```shell
curl -X POST -H "X-Api-Key: $TOKEN" \
  -d '{"purge_old_backups": true}' https://git.example.com/v1/backup
```

Or `gitness admin backup create --purge-old`.

The older ones are deleted **before the new one begins**, so the disk never needs the room of both. If the new one fails, none is left: keep a copy elsewhere. Only the backups which Gitness made are deleted, on the disk or in its bucket: neither the other files of the directory, nor the copies which you made elsewhere. They stay in the list, with the date of the deletion in `deleted_at`.

## The file

It's in `GITNESS_BACKUP_DIR` (`/var/opt/gitlab/backups` by default), and only has its name once it's complete: `gitness-k3v7q2mz-20261224T030000Z.tar.gz`, with the date in UTC. With an [object storage](./configuration.md#object-storage), it goes to the bucket as soon as it's complete, and leaves the disk: `path` is then `s3://bucket/backups/gitness-….tar.gz`.

| In the archive | |
|---|---|
| `git-data/repositories/` | The repositories and the wikis |
| `gitlab-rails/uploads/` | The avatars and the attached files |
| `gitlab-rails/shared/lfs-objects/` | The LFS objects |
| `database.dump` | The database, in the format of `pg_restore` |
| `gitlab-secrets.json` | The keys which Gitness knows: `db_key_base`, and `otp_key_base` when it's set |

- **It holds the secrets of the instance**: keep it in a safe place, and the bucket private. It can't be downloaded through the API.
- **The artifacts and the logs of the jobs aren't in it.** To keep them, copy the directories of [their variables](./configuration.md#files), or their folder of the bucket, too.
- The uploads and the LFS objects which are in a bucket are in the archive too, at the places they have on the disk.
- The scion repositories which are in a [bucket](./scion.md#storage-in-a-bucket) are in the archive too, whole.
- The old backups are only deleted [when you ask for it](#delete-the-old-backups).
- The server needs the room of the dump and of the archive at the same time, on the disk, even when the archive goes to a bucket.
- `pg_dump` 17 is in the image: it reads PostgreSQL 13 to 17.

## Restore

There is no command for it yet. On an empty installation, whose API is stopped:

1. Put the files back in the data directory, with their owner:

   ```shell
   sudo tar -xpzf gitness-k3v7q2mz-20261224T030000Z.tar.gz -C /var/opt/gitlab git-data gitlab-rails
   ```

2. Restore the dump in a new database, before any migration. With a `pg_restore` 17:

   ```shell
   tar -xzf gitness-k3v7q2mz-20261224T030000Z.tar.gz database.dump gitlab-secrets.json
   createdb -h localhost -U gitness gitness
   pg_restore -h localhost -U gitness -d gitness --no-owner database.dump
   ```

   On a PostgreSQL older than 17, it says that `transaction_timeout` isn't known, and ignores this error.

3. Give the keys of `gitlab-secrets.json` to the API: `db_key_base` in `GITNESS_DB_KEY_BASE`, `otp_key_base` in `GITNESS_OTP_KEY_BASE`. Without them, the tokens and the CI variables can't be read anymore.
4. Start Gitness, in the same version or a newer one.

### With an object storage

The archive puts back on the disk what was in the bucket, but the restored database still says that it's there. Start Gitness **without** the variables `GITNESS_S3_*`, then:

```shell
gitness admin storage move
```

It finds the files on the disk and corrects the database. The artifacts and the logs, which aren't in the archive, are counted as `missing`. After that, you can configure a bucket, and move the files to it.

If the bucket of the instance is still there with its files, there is nothing to do: start with the same variables. Never give it to a second instance, for a test for instance: they would delete each other's files.

### With scion repositories in a bucket

If the bucket is still there, there is nothing to do: Gitness also looks in the files of the archive for a pack which left the bucket since. If the bucket is lost, or used by another instance, tell the database to use the archive, before the first start:

```sql
UPDATE gitness_scion_stores SET bucket_id = NULL;
DELETE FROM gitness_scion_storages;
```

All the scion projects are then on the disk. Choose the bucket again in the settings, with another folder.

### The images and the packages

The [registries](./registry.md) are in buckets or at your infrastructure provider: the archive only has their list and their keys, encrypted. Once restored, Gitness finds them again if they are still there. Use the tools of the provider to back up their content. As with the other buckets, never let a second instance work on them: what it deletes is deleted for both.

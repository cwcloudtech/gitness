---
title: "Infrastructure provider: buckets and registries created for you"
sidebar_label: "Infrastructure provider"
description: "Connect Gitness to CWCloud, so that the groups and the projects create or import their buckets and container registries without leaving Gitness."
tags:
  - gitness
  - CWCloud
  - S3
  - container registry
---

# Infrastructure provider

An infrastructure provider creates at your cloud what Gitness needs to keep files elsewhere than on its disk:

- the **bucket** of the [scion repositories](./scion.md#storage-in-a-bucket),
- the **container registry** of the images and of the Helm charts, and the **bucket** of the packages: see [the registries](./registry.md),
- the **bucket** of the [websites of Pages](./pages.md).

It gives Gitness their keys, renews them, and lists what already exists to import it. Nobody has to open the console of the cloud, nor to copy a key.

The only one today is [CWCloud](https://www.cwcloud.tech), which speaks to several clouds.

:::info
It's optional. Without it, the scion repositories go on the disk, or in a bucket whose key you give. The images, the packages and the websites then go in [a bucket which you give](./registry.md#give-a-bucket) too.
:::

## Connect it

An administrator of the instance does it once, in *Admin > Infrastructure*:

| Field | What it is |
|---|---|
| API key | The one of an **administrator** of CWCloud: it's what lets Gitness create buckets and registries |
| Address of the API | Only if it isn't the public one, `https://api.cwcloud.tech` |
| Reuse the CWCloud connection as the infrastructure provider | When CWCloud already sends [the e-mails](./emails.md): its address and its key are used, and nothing else is asked |

Gitness tries the key, then encrypts it. It's never shown again, and only the server talks to CWCloud. What is created belongs to the user who has this key.

## Create a bucket or a registry

An owner chooses the provider, then the region: nothing else is asked.

| For | Where |
|---|---|
| The images, the packages and the websites | *Settings > Packages and registries* of a project or of a group |
| The scion repositories | *Create the bucket*, with *Object storage (S3)*, for a new scion project and in the settings of a project or of a group |

- It's private. It has the name of the project or of the group, and CWCloud adds a few characters which make it unique. Gitness keeps the real name, which the settings show.
- The creation takes from a few seconds to a few minutes: stay on the page. When a bucket for a new scion project can't be created, the project isn't either.
- When a cloud has no container registries, Gitness has a bucket created in its place, and [is the registry itself](./registry.md#in-a-bucket).
- When CWCloud gives no key, the form asks for it in two fields.
- Gitness never deletes a bucket or a registry: neither with the project, nor after a failure. Look for the ones you don't need in the console of CWCloud.

Everyone who can change these settings can create one, on the account of the instance at CWCloud.

## Import an existing one {#import}

An **administrator of the instance** can also use a registry or a bucket which is already on this account: *Import an existing one* in *Packages and registries*, or *Import an existing bucket* for the scion repositories. Nothing is created.

- The others can't: this account may have registries and buckets which have nothing to do with Gitness.
- The list has the private ones which are ready, and which no group and no project uses. What belongs to the other users of CWCloud isn't there.
- Gitness tries the key which CWCloud has. If it doesn't work, nothing is saved. If there's none, the form asks for it.
- What is already inside stays there. Gitness neither shows it nor deletes it.

## Change the key

- **Refresh the credentials** has CWCloud make a new key, which Gitness keeps. The former stops working at once: change it in the other tools which use this bucket or this registry.
- To give one yourself, use *Replace the credentials*, or type it in the settings of the storage for the scion repositories. Gitness tries it first.

## When it's refused

| Answer | Why | What to do |
|---|---|---|
| 403, you don't have the right | The API key isn't, or isn't anymore, the one of an administrator of CWCloud | An administrator of the instance changes it in *Admin > Infrastructure* |
| 405, the provider doesn't implement it | CWCloud can't create it at this cloud. For a container registry, it can't create [a bucket in its place](./registry.md#in-a-bucket) either | Choose another provider |
| 405, when the key is renewed | CWCloud can't renew it at this cloud | Replace it by hand |

## With the API and the command line

```shell
# The choices
gitness store clouds --kind registry
gitness store regions --kind registry --cloud scaleway
gitness store existing --kind registry

# The registry of a group: a new one, or an existing one
gitness store group create -g acme registry --cloud scaleway --region fr-par
gitness store group import -g acme registry --existing 42

# The bucket of its scion repositories: "existing": "42" in place of the three last fields imports one
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "create_bucket": true, "cloud": "scaleway", "region": "fr-par"}'
```

`GET /v1/infrastructure/clouds`, `/v1/infrastructure/regions` and `/v1/infrastructure/existing` give the same choices, for a bucket or with `kind=registry`. `POST /api/v4/groups/:id/scion_storage/key` and `POST /api/v4/projects/:id/scion_storage/key` renew the key of the scion repositories.

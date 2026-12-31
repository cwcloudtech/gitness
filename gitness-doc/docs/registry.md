---
title: "Container registry and package registry"
sidebar_label: "Container and package registries"
description: "Push Docker images, Helm charts and npm, Maven, PyPI, NuGet, Composer or Terraform packages to Gitness, stored in a bucket or at your cloud provider."
tags:
  - gitness
  - Docker
  - Helm
  - packages
---

# Container registry and package registry

Gitness has the two registries of GitLab, at the same addresses and with the same API:

- the **container registry** has the Docker images, the Helm charts and the other OCI artifacts,
- the **package registry** has the npm, Maven, Gradle, PyPI, NuGet and Composer packages, the Terraform modules, and any other file.

Nothing is kept on the disk of Gitness. The packages are in a bucket, and the images in a bucket or in a registry of your cloud. Gitness checks who may read or write, and speaks to them with a key which nobody else needs.

There are two ways to have this place:

- **give a bucket** of yours, whichever its provider is: nothing else is needed,
- have it **created** in two clicks, when an administrator has connected an [infrastructure provider](./infrastructure.md) in *Admin > Infrastructure*. The only one today is CWCloud.

## 1. Choose where they are

An owner does it once, in *Settings > Packages and registries* of a project or of a group. A project without its own follows the ones of its nearest group: setting them in the top group is enough for all its projects.

### Give a bucket {#give-a-bucket}

It's always possible, with or without an infrastructure provider, for the images as for the packages. The fields are the ones of the [scion repositories](./scion.md#storage-in-a-bucket):

| Field | What it is |
|---|---|
| Address of the storage | The one of its S3 API, such as `https://s3.fr-par.scw.cloud`. Empty for AWS |
| Region | The one of the bucket |
| Bucket | Its name. It must exist |
| Folder | Optional, when the bucket has something else |
| Access key, secret key | They must read, write, list and delete there |

Gitness tries them first: nothing is saved when they don't work. The secret key is encrypted, and never shown again. The images and the packages may share a bucket, even with the scion repositories: each has its own folder there. Two instances of Gitness never share one, except with two folders.

### Have it created {#create}

With an infrastructure provider, choose *Create a new one*, then the provider and the region. When there is only one, it's already chosen. Nothing else is asked.

- The name is the one of the project or of the group, and CWCloud adds a few characters which make it unique. Gitness keeps the real name, and the settings show it.
- The creation takes from a few seconds to a few minutes. Stay on the page.
- When the provider gives no key, the form asks for two fields: the user and the password of the registry, or the access key and the secret key of the bucket.
- **Refresh the credentials** has the provider make a new key, which Gitness keeps. The former stops working at once. *Replace the credentials* takes a key which you type, after having tried it.
- An administrator of the instance can also [import an existing one](./infrastructure.md#import).
- A registry or a bucket can only be removed once it's empty. It stays at the provider: Gitness never deletes one.

### The images in a bucket {#in-a-bucket}

Some clouds only have buckets. When you have the registry created, Gitness tries both, in this order:

1. It asks CWCloud for a **container registry**.
2. When CWCloud answers a 405, because this cloud has none, it asks for a **bucket** in the same region.
3. When the bucket gets a 405 too, nothing is created, and the page asks for another provider.

A bucket often costs less than a registry. Switch on *Create the registry in a bucket* to ask for it at once, without the first step. In the command line, it's `gitness store create registry --in-bucket`.

In this bucket, as in one which you give, Gitness is the registry: it keeps the layers and the manifests there. `docker`, `podman`, `helm`, `cosign` and the others see no difference: the address, the rights and the commands are the same. The settings tell that the images are in a bucket, and its key is the one of a bucket.

- The layers go through Gitness, both ways: the clients need no access to the bucket.
- Each image has its own folder, `images/<name>-<id>/`. Two images never share a file there. Don't change anything in it by hand.
- Gitness does the cleaning: once a tag is deleted, its layers which no other tag needs go in the background. A layer which was sent in the last 24 hours stays until the next cleaning, as it may belong to a push which isn't over.

When you create them for a group after a project has pushed something, nothing moves: what is already there stays where it is, and goes on working.

## 2. Sign in

| Who | User | Password |
|---|---|---|
| Someone | their username | an access token: `read_registry` or `write_registry` for the images, `read_api` or `api` for the packages |
| A job | `$CI_REGISTRY_USER` or `gitlab-ci-token` | `$CI_REGISTRY_PASSWORD` or `$CI_JOB_TOKEN` |
| A server | the username of a deploy token | the deploy token: `read_registry`, `write_registry`, `read_package_registry` or `write_package_registry` |

The rights are the ones of the repository: who can read the code can pull, and a developer can push. Anyone can pull from a public project. A job publishes in its own project only. A maintainer deletes the packages, a developer the images.

## 3. The images and the charts {#container-registry}

The address is the one of Gitness, followed by the path of the project, in lower case. A project can have many images: add their name after its path.

```shell
docker login git.example.com
docker build -t git.example.com/acme/shop/api:1.0 .
docker push git.example.com/acme/shop/api:1.0
```

A Helm chart goes in the same registry:

```shell
helm registry login git.example.com
helm push shop-1.0.0.tgz oci://git.example.com/acme/shop/charts
helm install shop oci://git.example.com/acme/shop/charts/shop --version 1.0.0
```

In a job, there's nothing to set:

```yaml
build:
  image: docker:29
  services: [docker:29-dind]
  script:
    - echo "$CI_REGISTRY_PASSWORD" | docker login "$CI_REGISTRY" -u "$CI_REGISTRY_USER" --password-stdin
    - docker build -t "$CI_REGISTRY_IMAGE:$CI_COMMIT_SHORT_SHA" .
    - docker push "$CI_REGISTRY_IMAGE:$CI_COMMIT_SHORT_SHA"
```

A job can also have an image of a private project as its `image:`: the runner gets what it needs to pull it. To let Kubernetes pull, give it a deploy token with `read_registry`.

`GITNESS_REGISTRY` still wins when it's set: the jobs then get the address of this other registry.

:::note
docker only speaks HTTPS, except with `localhost`. If a proxy of yours is in front of Gitness, it must forward `/v2/` and `/jwt/auth`, without any limit on the size of the requests.
:::

## 4. The packages {#packages}

In these examples, `42` is the number of the project, which its page shows, and `$TOKEN` an access token. In a job, use `$CI_JOB_TOKEN`, `$CI_PROJECT_ID` and `$CI_API_V4_URL`.

### Any file

```shell
curl --header "PRIVATE-TOKEN: $TOKEN" --upload-file app.zip \
  "https://git.example.com/api/v4/projects/42/packages/generic/app/1.0.0/app.zip"
curl --header "PRIVATE-TOKEN: $TOKEN" -O \
  "https://git.example.com/api/v4/projects/42/packages/generic/app/1.0.0/app.zip"
```

### npm

```ini title=".npmrc"
@acme:registry=https://git.example.com/api/v4/projects/42/packages/npm/
//git.example.com/api/v4/projects/42/packages/npm/:_authToken=${TOKEN}
```

Then `npm publish` and `npm install @acme/ui`. To install from all the projects of a group, use `/api/v4/groups/<group>/-/packages/npm/`. The tags and `npm deprecate` work.

### Maven and Gradle

```xml title="pom.xml"
<distributionManagement>
  <repository>
    <id>gitness</id>
    <url>https://git.example.com/api/v4/projects/42/packages/maven</url>
  </repository>
</distributionManagement>
```

```xml title="settings.xml"
<server>
  <id>gitness</id>
  <username>ada</username>
  <password>glpat-…</password>
</server>
```

In a job, a header `Job-Token` in the `httpHeaders` of the server works too, as with GitLab. The addresses to install are the one of the project, `/api/v4/groups/<group>/-/packages/maven` and `/api/v4/packages/maven`.

### PyPI

```shell
twine upload --repository-url https://git.example.com/api/v4/projects/42/packages/pypi -u ada -p "$TOKEN" dist/*
pip install shop --index-url "https://ada:$TOKEN@git.example.com/api/v4/projects/42/packages/pypi/simple"
```

A file can't be sent twice: change the version.

### NuGet

```shell
dotnet nuget add source https://git.example.com/api/v4/projects/42/packages/nuget/index.json \
  --name gitness --username ada --password "$TOKEN" --store-password-in-clear-text
dotnet nuget push Acme.Tools.1.0.0.nupkg --source gitness
```

### Composer

The package is a tag or a branch of the project, which has a `composer.json`:

```shell
curl --header "PRIVATE-TOKEN: $TOKEN" --data tag=v1.0.0 \
  "https://git.example.com/api/v4/projects/42/packages/composer"
```

```shell
composer config repositories.gitness composer https://git.example.com/api/v4/group/<group>/-/packages/composer/packages.json
composer config --auth http-basic.git.example.com ada "$TOKEN"
composer require acme/shop
```

### Terraform and OpenTofu

```shell
tar -czf net.tgz -C net .
curl --header "PRIVATE-TOKEN: $TOKEN" --upload-file net.tgz \
  "https://git.example.com/api/v4/projects/42/packages/terraform/modules/net/aws/1.0.0/file"
```

```hcl
module "net" {
  source  = "git.example.com/acme/net/aws"
  version = "1.0.0"
}
```

The first word after the host is the group. The token goes in `~/.terraformrc`, or in the variable `TF_TOKEN_git_example_com`.

## Look at them, and delete them

*Deploy > Container registry* and *Deploy > Package registry* list them, in a project and in a group, with their size, their date and the commands to install them.

The [command line](./cli.md) does it too:

```shell
gitness registry ls
gitness registry tags 12
gitness registry delete-tag 12 1.0
gitness package ls --type npm
gitness store create registry --cloud scaleway --region fr-par   # an owner
gitness store give registry --bucket images --endpoint https://s3.fr-par.scw.cloud --region fr-par \
  --access-key "$ACCESS_KEY" --secret-key "$SECRET_KEY"
gitness store refresh packages
gitness store group get registry --group acme
```

An image which is deleted disappears at once. The registry of the provider deletes it in the background, and may keep its layers until it cleans up: this depends on the provider. In a bucket, [Gitness does it](#in-a-bucket).

Deleting a project deletes its images and its packages.

## What isn't there

- Conan, Debian, RubyGems, Go and the classic Helm index (`index.yaml`): push the charts with `oci://`.
- The cleanup policies, and the protected tags and packages.
- The forwarding to npmjs, PyPI or Maven Central of what isn't found, and the dependency proxy. Set these registries beside the one of Gitness, or give it a scope such as `@acme`.
- The images and the packages which GitLab kept on its own disk or in its object storage: after a [migration](./migrate-from-gitlab.md), the packages are listed but can't be downloaded, and the images aren't listed. Push them again.

A file of a package has 5 GB at most, which [`GITNESS_PACKAGE_MAX_MB`](./configuration.md) changes.

---
title: "Pages: publish a website from a CI/CD job"
sidebar_label: "Pages (websites)"
description: "Publish the website or the documentation of a project from a CI/CD job, as with GitLab Pages: files in an S3 bucket, previews, private sites, domains."
tags:
  - gitness
  - pages
  - static site
  - S3
---

# Pages

A job publishes the website of its project: a documentation, a report, a storefront. The files `.gitlab-ci.yml` of GitLab Pages work as they are.

The websites are in an S3 bucket, and Gitness serves them itself. There is no other server to install, and nothing on the disk.

## 1. Choose the bucket {#bucket}

An owner does it once, in *Settings > Packages and registries* of a project or of a group, card *Pages*. A project without its own follows its nearest group. As for [the registries](./registry.md), there are two ways:

- **give a bucket** of yours, with [the same fields](./registry.md#give-a-bucket),
- have it **created** by the [infrastructure provider](./infrastructure.md), in two clicks.

It may be the bucket of the packages: each has its own folder there.

## 2. Publish

Name the job `pages`, and put the website in the directory `public`:

```yaml
pages:
  script:
    - npm ci
    - npm run build   # writes in public/
  artifacts:
    paths: [public]
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
```

Once the job succeeds, the website is online. *Deploy > Pages* has its address, and tells why when it couldn't be published.

A job with another name needs `pages: true`. The options are the ones of GitLab:

```yaml
docs:
  script: [mkdocs build]
  pages:
    publish: site            # another directory than public
```

The jobs know the address of their website: `$CI_PAGES_URL`, and also `$CI_PAGES_DOMAIN` and `$CI_PAGES_HOSTNAME`. Many generators need it for their links.

### Previews {#previews}

With `path_prefix`, a job publishes beside the website, for instance for a merge request:

```yaml
preview:
  script: [npm ci, npm run build]
  pages:
    path_prefix: "mr-$CI_MERGE_REQUEST_IID"
    expire_in: 1 week        # 24 hours by default, or never
  environment:
    name: preview/$CI_MERGE_REQUEST_IID
    url: $CI_PAGES_URL
  rules:
    - if: $CI_MERGE_REQUEST_IID
```

### Go back

A website which was replaced, or taken offline, can be put back for 3 days, in *Deploy > Pages* or with `gitness pages restore`. Its files then leave the bucket. Running an old job again also publishes its website again.

## 3. The addresses {#addresses}

They depend on [`GITNESS_PAGES_URL`](./configuration.md), which an administrator sets. With `https://pages.example.com`:

| Project | Website |
|---|---|
| `acme/shop` | `https://acme.pages.example.com/shop/` |
| `acme/team/shop` | `https://acme.pages.example.com/team/shop/` |
| `acme/acme.pages.example.com` | `https://acme.pages.example.com/` |

As with GitLab:

- `/about` shows `about.html`, and a directory shows its `index.html`,
- a file `404.html` is the page of the missing addresses,
- a file `_redirects` redirects or rewrites, with `:name`, `*` and `:splat`:

```text
/old          /new                 301
/blog/*       /articles/:splat     302
/app/*        /app/index.html      200
```

## 4. Who can read it {#access}

In *Deploy > Pages*, or in the general settings of the project:

| Choice | Who |
|---|---|
| Everyone, even without an account | Anyone, even when the project is private |
| Everyone with access | Who sees the project: anyone for a public project |
| Only project members | The members |
| Disabled | Nobody |

A new website is for who sees the project when it's public, else for the members.

A private website asks to sign in to Gitness, then comes back. The rights are checked at each page: someone who leaves the project can't read it anymore. An administrator can keep all the websites from the visitors without an account, with the setting `force_pages_access_control` of GitLab.

## 5. Your own domain {#domains}

A maintainer adds it in *Deploy > Pages*:

1. In the DNS, make the domain lead to the same place as `pages.example.com`: a `CNAME`, or an `A` at the root of a domain.
2. Add the `TXT` record which the page shows. It proves that the domain is yours.
3. Click on **Verify**.

Gitness checks the record again every week, and stops serving the domain when it's gone. A domain which isn't proven within 7 days is removed.

The proxy in front of Gitness has the certificate: Gitness doesn't keep any.

## Install it {#install}

For the administrator of the instance.

1. Choose a domain which has nothing else: `pages.example.com`. Not the host of Gitness, and better not one of its subdomains: the scripts of the websites come from your users.
2. In the DNS, make `pages.example.com` and `*.pages.example.com` lead to your proxy.
3. Set `GITNESS_PAGES_URL=https://pages.example.com`, and restart the API.
4. In the proxy, send these hosts to the **API**, port 8080, with their `Host` header. The other ones still go to the interface.

With nginx and a wildcard certificate:

```nginx
server {
  listen 443 ssl;
  server_name pages.example.com *.pages.example.com;
  ssl_certificate     /etc/ssl/pages.example.com.pem;
  ssl_certificate_key /etc/ssl/pages.example.com.key;

  location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-Ip $remote_addr;
  }
}
```

With Caddy, the certificates come by themselves, also for the domains of the users. Gitness tells which ones exist:

```text
{
  on_demand_tls {
    ask http://127.0.0.1:8080/v1/pages/ask
  }
}

https:// {
  tls {
    on_demand
  }
  reverse_proxy 127.0.0.1:8080
}
```

With the Helm chart, set `pages.url`, and `pages.ingress` for the wildcard host.

### Without a wildcard {#one-host}

`GITNESS_PAGES_NAMESPACE_IN_PATH=true` puts all the websites on one host: `https://pages.example.com/acme/shop/`. One DNS record and one certificate are enough.

All the websites then share this host, and the scripts of one could read the others. That's why **only the ones which everyone can read** are served in this way.

### On your machine

With the Docker Compose file, write `GITNESS_PAGES_URL=http://pages.localhost:8080` in `.env`: the browsers resolve `*.localhost` by themselves.

## Limits

- 100 MB for a website, unpacked. `max_pages_size` changes it, as in GitLab: for the instance, a group or a project, in MB, and 0 for no limit.
- 200,000 files.
- A website needs the artifacts of its job: they have to be there when it's published.

## From the command line

```bash
gitness pages get                          # its address, and why the last job failed
gitness pages ls                           # the deployments
gitness pages restore 42                   # go back
gitness pages access --level public
gitness pages domain add --domain www.example.com
gitness pages domain verify www.example.com
gitness store create pages --region fr-par # an owner: the bucket
```

[The API](./rest-api.mdx) has the routes of GitLab, `/projects/:id/pages` and `/projects/:id/pages/domains`.

## What isn't there

- The unique domains: a website always has the address of its project.
- The certificates in Gitness: they are in the proxy.
- The websites which GitLab published before [a migration](./migrate-from-gitlab.md): run their job again.

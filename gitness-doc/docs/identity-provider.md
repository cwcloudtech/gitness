---
title: "Sign in to your applications with Gitness"
sidebar_label: "Identity provider"
description: "Use Gitness as an OAuth2, OpenID Connect or SAML 2.0 server: your wiki, your monitoring and your other tools sign their users in with it."
tags:
  - gitness
  - OIDC
  - SAML
---

# Sign in to your applications with Gitness

Your wiki, your monitoring or any other tool can sign its users in with their Gitness account. Gitness speaks three protocols:

| Protocol | For | In GitLab CE |
|---|---|---|
| **OpenID Connect** | Most of today's tools | Yes, at the same addresses |
| **OAuth2** | A tool which also calls the API or git for the user | Yes, at the same addresses |
| **SAML 2.0** | The tools which only know SAML | No: it's an addition of Gitness |

This page is about signing in **to the other tools**. To sign in **to Gitness** with Google, Keycloak or a SAML provider, read [Sign-in](./sign-in.md).

## OpenID Connect and OAuth2 {#openid-connect}

### Register the application {#register}

| Who | Where |
|---|---|
| Any user | *User settings > Applications* |
| The owner of a group | *Settings > Applications* of the group |
| An administrator | *Admin area > Applications* |

The place only tells who manages the application: every user of Gitness can sign in to it. An administrator sees them all, and can also mark one as **trusted**: its users aren't asked to accept it.

1. Click *Add an application*, and give it a name.
2. Write its **return addresses**, one per line. The documentation of the tool gives them, as *redirect URI* or *callback URL*.
3. Leave **The application can keep a secret** checked for a tool which runs on a server. Uncheck it for one which runs in the browser, on a phone or on a computer.
4. Choose the **scopes**. `openid`, `profile` and `email` are enough to sign in.
5. Copy the secret: it's only shown once. *Renew the secret* gives another one, and stops the old one at once.

With the [command line](./cli.md):

```shell
gitness application create --name Wiki --redirect-uri https://wiki.example.com/oauth/callback --scopes openid,profile,email
gitness application group create -g team --name Wiki --redirect-uri https://wiki.example.com/oauth/callback --scopes openid
gitness admin application update 4 --trusted
```

### Set the tool up {#set-up}

Most tools only need three values: the address of Gitness, the *Application ID* and the secret.

| Setting of the tool | Value |
|---|---|
| Issuer, or provider URL | `<GITNESS_EXTERNAL_URL>` |
| Client ID | The *Application ID* |
| Client secret | The secret |
| Scopes | `openid profile email` |

They read the rest at `<GITNESS_EXTERNAL_URL>/.well-known/openid-configuration`. If the tool asks for each address:

| Setting | Address |
|---|---|
| Authorization | `<GITNESS_EXTERNAL_URL>/oauth/authorize` |
| Token | `<GITNESS_EXTERNAL_URL>/oauth/token` |
| User info | `<GITNESS_EXTERNAL_URL>/oauth/userinfo` |
| Keys (JWKS) | `<GITNESS_EXTERNAL_URL>/oauth/discovery/keys` |
| Revocation, introspection | `<GITNESS_EXTERNAL_URL>/oauth/revoke`, `<GITNESS_EXTERNAL_URL>/oauth/introspect` |

A tool which has a **GitLab** button works too: give it the address of Gitness instead of the one of GitLab.

### What the users see {#consent}

The first time, Gitness asks the user to accept, and shows what the application will be able to do:

![The page which asks to accept an application](/img/screenshots/en/authorize.webp)

It isn't asked again for the same scopes, except by an application without a secret, which another program could imitate. *User settings > Applications* lists the applications you accepted, and *Revoke* takes back what they got.

### What the application gets {#claims}

| Claim | Value |
|---|---|
| `sub` | The number of the account, which never changes |
| `name`, `given_name`, `family_name` | The name |
| `preferred_username`, `nickname` | The username |
| `email`, `email_verified` | With the scope `email`, the address of the account. Without it, the public address, if there's one |
| `picture`, `profile`, `website` | The addresses of the picture, of the page and of the site of the user |
| `groups_direct` | In the `id_token`: the groups the user was added to |
| `groups` | In the user info: these groups, and the ones below them |
| `https://gitlab.org/claims/groups/owner`, `maintainer`, `developer` | In the user info: the groups where the user has this role |

Trust `email` only when `email_verified` is `true`.

The access token lasts two hours, and is renewed with the *refresh token*. With the scopes `api`, `read_api` or `read_user`, it calls the [API](./api.md) for the user. With `read_repository` or `write_repository`, it clones over HTTPS, with the username `oauth2`.

### After a migration from GitLab {#after-a-migration}

The applications are in the database of GitLab: they keep their identifier, their secret and their users. If Gitness has the address which GitLab had, there's nothing to change in your tools.

Two things differ:

- The claim `sub_legacy` isn't sent.
- An application can't register itself, and the *device flow* (a code typed in the browser for a tool without one) and `client_credentials` aren't supported.

To let only the administrators and the owners of groups register applications, GitLab's setting *Allow users to register any application to use GitLab as an OAuth provider* still counts: it's the column `user_oauth_applications` of `application_settings`.

## SAML 2.0 {#saml}

An administrator registers the applications in *Admin area > Applications > SAML*:

![The SAML applications in the admin area](/img/screenshots/en/saml-applications.webp)

1. Give the tool the metadata of Gitness: `<GITNESS_EXTERNAL_URL>/v1/saml/idp/metadata`. If it can't read them, the page shows the sign-in address, the certificate and its fingerprint.
2. Click *Add an application*, and paste the metadata of the tool. If it has none, choose *Its addresses*: the **entity ID** and the **ACS**, the address which gets the answers.
3. Choose what identifies a user, the **NameID**:

| NameID | Value |
|---|---|
| Identifier (default) | The number of the account, which never changes |
| Email | The address of the account |
| Username | The username |

With the command line:

```shell
gitness admin application saml show
gitness admin application saml create --name Wiki --metadata-file wiki.xml
gitness admin application saml create --name Wiki --entity-id https://wiki.example.com/saml --acs-url https://wiki.example.com/saml/acs --name-id email
```

The answers have these attributes:

| Attribute | Value |
|---|---|
| `username`, `email`, `name` | Of the account |
| `first_name`, `last_name` | The first word of the name, and the others |
| `groups` | The paths of the groups of the user, and of the ones below them |

The answers are signed (RSA-SHA256). They're also encrypted if the application has an encryption certificate.

- The users aren't asked to accept a SAML application: only an administrator can add one.
- The answers only go to the registered address, whatever the request says. That's why the signature of the requests isn't checked, and why you don't have to give the certificate which signs them.
- The sign-in begins at the application. Gitness has no page to open one, and signing out of one doesn't sign out of the other.

## Which sign-in the users get {#sign-in}

The user signs in to Gitness as usual: password, second factor, Google, Keycloak, SAML… Someone who is already signed in goes straight back to the application. Blocked users, and those who haven't confirmed their address, can't sign in anywhere.

The [audit trail](./audit.md) has each sign-in to an application.

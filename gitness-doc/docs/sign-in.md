---
title: "Sign-in: 2FA, Google, GitHub, Keycloak and SAML"
sidebar_label: "Sign-in"
description: "Protect the accounts of Gitness with two-factor authentication, let people sign in with Google, GitHub, Keycloak or SAML, and create access tokens."
tags:
  - gitness
  - OIDC
  - SAML
  - MFA
---

# Sign-in

This page is about signing in to Gitness. The opposite, signing in to your other tools with Gitness, is in [Identity provider](./identity-provider.md).

## Who can register {#sign-up}

An administrator chooses it in *Admin area > Sign-up*:

| Mode | What a new account can do |
|---|---|
| **Nobody** (default) | An administrator creates the accounts |
| **External reporter** | Reads the public projects, opens issues and comments on them. Nothing else: no project, no fork, no group, no comment on the merge requests, no label, no [call to an agent](./ai.md#who-calls-an-agent) |
| **External user** | GitLab's external user: doesn't see the internal projects |
| **Regular user** | Creates projects and groups, and sees the internal projects |

GitLab doesn't have the external reporter. It suits an instance which hosts open source projects: anyone can report a bug, and nobody can fill your server with repositories.

- Every external reporter confirms their address by e-mail before the first sign-in. The sign-up stays closed until an [e-mail provider](emails.md) is set. The accounts added by an administrator don't have to confirm anything.
- **Addresses of the regular users** is a regular expression, such as `@example\.com$`: these people register as regular users. In the external reporter mode, they confirm their address too.
- **An administrator approves each new account** adds a second check, in every mode.
- The accounts created by Google, GitHub or Keycloak get the same role.

### Change a role later {#change-a-role}

The page of a user, in *Admin area > Users*, has two parts:

- **Role in the instance**: external reporter, external, regular or administrator.
- **Roles in the groups and the projects**: add the user to a group or a project as a developer, a maintainer or any other role. There, this role wins: an external reporter who is a developer of a project pushes to it.

```shell
gitness admin settings update --signup-enabled --signup-role external_reporter
gitness admin user update 12 --instance-role default
gitness admin user memberships 12
```

The role is in Gitness's own tables, read before GitLab's settings: the schema of GitLab doesn't change. If you go back to GitLab, it finds these accounts as external users who can't create projects or groups.

## Two-factor authentication

Each user turns it on in *User settings > Account and two-factor authentication*, with any application which gives TOTP codes. Recovery codes are shown once: keep them.

An administrator can require it for everyone, and reset the one of a user who lost their phone (*Admin > Users*, or `gitness admin user reset-mfa <id>`).

With two-factor authentication, git over HTTPS and the API need a personal access token instead of the password.

### After a migration from GitLab

The codes which already worked in GitLab keep working if you give Gitness GitLab's key:

```shell
sudo jq -r '.gitlab_rails.otp_key_base' /etc/gitlab/gitlab-secrets.json
```

```shell
GITNESS_OTP_KEY_BASE=<otp_key_base>
```

Without it, the users concerned can't sign in until an administrator resets their second factor. Security keys (WebAuthn) aren't supported: these users need a code or a reset too.

## Google, GitHub and Keycloak

A provider appears on the sign-in page as soon as it has an identifier. The address to give to the provider is `<GITNESS_EXTERNAL_URL>/v1/oidc/<provider>/callback`, where the provider is `google`, `github` or `keycloak`.

| Variable | Default | |
|---|---|---|
| `GITNESS_OIDC_<PROVIDER>_CLIENT_ID` | none | |
| `GITNESS_OIDC_<PROVIDER>_CLIENT_SECRET` | none | |
| `GITNESS_OIDC_<PROVIDER>_NAME` | the name of the provider | Text of the button |
| `GITNESS_OIDC_<PROVIDER>_IDENTITY` | `google_oauth2`, `github`, `openid_connect` | Name of the provider in GitLab's `identities` table |
| `GITNESS_OIDC_GOOGLE_ISSUER` | `https://accounts.google.com` | |
| `GITNESS_OIDC_KEYCLOAK_ISSUER` | none | `https://keycloak.example.com/realms/<realm>`, or any OpenID Connect server |
| `GITNESS_OIDC_GITHUB_URL`, `GITNESS_OIDC_GITHUB_API_URL` | `https://github.com`, `https://api.github.com` | For GitHub Enterprise |
| `GITNESS_OIDC_<PROVIDER>_UID_FIELD` | `sub` | Field which identifies the user (not for GitHub) |
| `GITNESS_OIDC_<PROVIDER>_GROUPS` | none | Only these groups may sign in (not for GitHub) |
| `GITNESS_OIDC_AUTO_CREATE` | `false` | Creates the account of a new user |

An existing account is recognized by the identity which GitLab had saved, or else by its e-mail address, if the provider says that it is verified.

### From gitlab.rb

GitLab keeps its providers in `/etc/gitlab/gitlab.rb`, not in its database: write them again.

| `gitlab.rb` | Gitness |
|---|---|
| `name` | `_IDENTITY` |
| `label` | `_NAME` |
| `app_id`, or `args.client_options.identifier` | `_CLIENT_ID` |
| `app_secret`, or `args.client_options.secret` | `_CLIENT_SECRET` |
| `args.issuer` | `_ISSUER` |
| `args.uid_field` | `_UID_FIELD` |
| `url` (GitHub Enterprise) | `GITNESS_OIDC_GITHUB_URL` and `_API_URL` |
| `omniauth_allow_single_sign_on` | `GITNESS_OIDC_AUTO_CREATE=true` |

Change the redirect address at the provider as well: GitLab's was `/users/auth/<name>/callback`.

:::warning
If password sign-in was off in GitLab and no provider is configured in Gitness, nobody can sign in. Configure the provider before you open the service.
:::

There is one OpenID Connect provider at a time, under the name `keycloak`. LDAP isn't supported.

## SAML

People can also sign in with a SAML 2.0 provider: Keycloak, Entra ID, ADFS… One at a time, beside the others. The button appears once the provider is set.

| Variable | Default | |
|---|---|---|
| `GITNESS_SAML_IDP_METADATA_URL` | none | Address of the metadata of the provider. It gives the next three, and is read again each hour |
| `GITNESS_SAML_IDP_ENTITY_ID` | none | Without the metadata: the entity ID of the provider |
| `GITNESS_SAML_IDP_SSO_URL` | none | Without the metadata: its sign-in address (HTTP-Redirect) |
| `GITNESS_SAML_IDP_CERT` | none | Without the metadata: its certificate, in PEM. `\n` may replace the line breaks |
| `GITNESS_SAML_NAME` | `SAML` | Text of the button |
| `GITNESS_SAML_ISSUER` | `GITNESS_EXTERNAL_URL` | Entity ID of Gitness for the provider |
| `GITNESS_SAML_NAME_ID_FORMAT` | `persistent` | `persistent`, `email` or `unspecified` |
| `GITNESS_SAML_UID_ATTRIBUTE` | the NameID | Attribute which identifies the user, instead of the NameID |
| `GITNESS_SAML_EMAIL_ATTRIBUTE`, `GITNESS_SAML_USERNAME_ATTRIBUTE`, `GITNESS_SAML_NAME_ATTRIBUTE` | the usual names | If the provider has names of its own |
| `GITNESS_SAML_GROUPS_ATTRIBUTE` | `groups` | Attribute with the groups of the user |
| `GITNESS_SAML_GROUPS` | none | Only these groups may sign in |
| `GITNESS_SAML_AUTO_CREATE` | `false` | Creates the account of a new user |
| `GITNESS_SAML_AUTO_LINK` | `false` | Links an existing account which has the same e-mail address |
| `GITNESS_SAML_IDENTITY` | `saml` | Name of the provider in GitLab's `identities` table |

Give the provider the metadata of Gitness, `<GITNESS_EXTERNAL_URL>/users/auth/saml/metadata`, or these two values:

| Setting of the provider | Value |
|---|---|
| Entity ID, or audience | `<GITNESS_EXTERNAL_URL>` |
| ACS, or reply address | `<GITNESS_EXTERNAL_URL>/users/auth/saml/callback` |

They are the ones of GitLab: after a migration to the same address, the provider doesn't have to change, and the accounts are still linked.

- **The first time**, a user whose account already exists signs in with their password, then clicks *Link my account* in *User settings > Account and two-factor authentication*. `GITNESS_SAML_AUTO_LINK=true` does it by the e-mail address, without asking: only use it if nobody can choose their own address at the provider.
- Gitness signs its requests, and reads the encrypted answers: its metadata has the certificate.
- The answer must be signed, and is only accepted in the browser which asked for it. Opened from the portal of the provider, Gitness starts the sign-in again.
- A *transient* NameID changes each time: use another one, or `GITNESS_SAML_UID_ATTRIBUTE`.
- Signing out of Gitness doesn't sign out of the provider.

### SAML in gitlab.rb {#saml-in-gitlab-rb}

| `gitlab.rb` | Gitness |
|---|---|
| `label` | `GITNESS_SAML_NAME` |
| `args.idp_sso_target_url`, `args.idp_sso_service_url` | `GITNESS_SAML_IDP_SSO_URL` |
| `args.idp_cert` | `GITNESS_SAML_IDP_CERT` |
| `args.idp_cert_fingerprint` | Not supported: give the certificate, or the metadata |
| `args.issuer`, `args.sp_entity_id` | `GITNESS_SAML_ISSUER` |
| `args.name_identifier_format` | `GITNESS_SAML_NAME_ID_FORMAT` |
| `args.uid_attribute` | `GITNESS_SAML_UID_ATTRIBUTE` |
| `omniauth_auto_link_saml_user` | `GITNESS_SAML_AUTO_LINK` |
| `omniauth_allow_single_sign_on` | `GITNESS_SAML_AUTO_CREATE=true` |

## Personal access tokens

A token without an expiry date never expires. GitLab stops them after one year: the tokens which it created keep the date they had.

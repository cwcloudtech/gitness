---
title: "E-mail provider and notifications"
sidebar_label: "E-mails"
description: "Choose the e-mail provider of your Gitness instance in the admin area, and see which notifications, confirmations and security notices it sends."
tags:
  - gitness
  - email
---

# E-mails

Gitness sends the notifications, the links which confirm an address or change a forgotten password, and the security notices of the accounts. Nothing is sent until an administrator sets a provider: everything is in the database, there is no environment variable.

## Set a provider

In *Admin > E-mails*, set at least one provider. The first one of this list which is set sends all the e-mails:

| Provider | What it needs |
|---|---|
| CWCloud | An API key of [CWCloud](https://console.cwcloud.tech), and the address of the API if it isn't the public one |
| Brevo | An API key |
| SendGrid | An API key |
| SMTP | A server, with STARTTLS (port 587 by default), TLS (465) or nothing for a local relay, and an account if it asks for one |

The keys and the passwords are encrypted with `GITNESS_DB_KEY_BASE` and never shown again. Leave the field blank to keep the stored one. It has to be typed again when the address of the server changes. The connection to CWCloud can also [create the buckets of the scion projects](./scion.md#have-the-bucket-created).

Then:

1. Set the **sender**: an address which your provider accepts. Without it, the e-mails come from `gitness@<host of GITNESS_EXTERNAL_URL>`, which most providers refuse.
2. Send a **test**: the error of the provider is shown as it is.

The e-mails wait in the database. When the provider doesn't answer, Gitness tries again for more than half an hour. The ones which failed are counted on the same page, with a button to send them again, and the [chats of the instance](./observability.md#discord-slack-and-other-chats) are told.

The same settings are in the [API](./api.md): `/v1/mail`, `/v1/mail/providers/{provider}`, `/v1/mail/test` and `/v1/mail/retry`.

## Notifications

Each user chooses a level in *User settings > Notifications*, and another one for a group or a project with the bell on its page:

| Level | E-mails |
|---|---|
| Everything (`watch`) | Every activity |
| What I take part in (`participating`), the default | What they started, commented on, review, or are assigned to |
| When I'm mentioned (`mention`) | Only when someone writes their `@username` or assigns them |
| Custom (`custom`) | What they take part in, and the events they pick |
| Nothing (`disabled`) | None, except for what they follow |

- The result of a pipeline only goes to the user who started it.
- *Follow* and *Unfollow*, on the side of an issue or a merge request, win over the level. A mention is still sent.
- Nobody gets an e-mail about something they can't see: confidential issues, internal notes, private projects.
- What you do yourself isn't sent to you, unless you ask for it.
- The e-mails are in the language of the reader, and those of one issue or merge request are grouped in one conversation.

After a migration, GitLab's levels, subscriptions and notification addresses are used as they are.

## Accounts

- **Forgotten password**: the link is on the sign-in page. It works once, for six hours, and closes the other sessions. It isn't offered when the sign-in with a password is off.
- **Confirmation of the address** of those who register: none, within three days, or before the first sign-in. It's GitLab's setting `email_confirmation_setting`. The [external reporters](sign-in.md#sign-up) always confirm theirs before the first sign-in.
- **New user**: an administrator can send a link to choose the password, instead of giving one.
- **Change of address**: in *User settings > Profile*. The new address only replaces the old one once the link sent to it is opened, and the old one is told.
- **Notices**: new password, new SSH key, new access token, new member of a project or a group, account to approve.

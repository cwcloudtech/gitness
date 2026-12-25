---
title: "Connexion : 2FA, Google, GitHub et Keycloak"
sidebar_label: "Connexion"
description: "Protégez les comptes de Gitness avec la double authentification, ouvrez la connexion par Google, GitHub ou Keycloak, et créez des jetons d'accès personnels."
tags:
  - gitness
  - OIDC
  - MFA
---

# Connexion

## Qui peut s'inscrire {#sign-up}

Un administrateur le choisit dans *Administration > Inscription* :

| Mode | Ce que peut faire un nouveau compte |
|---|---|
| **Personne** (par défaut) | Un administrateur crée les comptes |
| **Rapporteur externe** | Lit les projets publics, ouvre des tickets et les commente. Rien d'autre : ni projet, ni fork, ni groupe, ni commentaire sur les merge requests |
| **Utilisateur externe** | L'utilisateur externe de GitLab : ne voit pas les projets internes |
| **Utilisateur normal** | Crée des projets et des groupes, et voit les projets internes |

GitLab n'a pas de rapporteur externe. Ce rôle convient à une instance qui héberge des projets open source : tout le monde peut signaler un bug, et personne ne peut remplir votre serveur de dépôts.

- Chaque rapporteur externe confirme son adresse par e-mail avant la première connexion. L'inscription reste fermée tant qu'aucun [fournisseur d'e-mails](emails.md) n'est configuré. Les comptes ajoutés par un administrateur n'ont rien à confirmer.
- **Adresses des utilisateurs normaux** est une expression régulière, comme `@example\.com$` : ces personnes s'inscrivent comme utilisateurs normaux. Dans le mode rapporteur externe, elles confirment aussi leur adresse.
- **Un administrateur approuve chaque nouveau compte** ajoute une deuxième vérification, dans tous les modes.
- Les comptes créés par Google, GitHub ou Keycloak reçoivent le même rôle.

### Changer un rôle ensuite {#change-a-role}

La page d'un utilisateur, dans *Administration > Utilisateurs*, a deux parties :

- **Rôle dans l'instance** : rapporteur externe, externe, normal ou administrateur.
- **Rôles dans les groupes et les projets** : ajoutez l'utilisateur à un groupe ou à un projet comme développeur, mainteneur ou tout autre rôle. Là, ce rôle l'emporte : un rapporteur externe qui est développeur d'un projet peut y pousser.

```shell
gitness admin settings update --signup-enabled --signup-role external_reporter
gitness admin user update 12 --instance-role default
gitness admin user memberships 12
```

Le rôle est dans les tables propres à Gitness, lues avant les réglages de GitLab : le schéma de GitLab ne change pas. Si vous revenez à GitLab, il retrouve ces comptes comme des utilisateurs externes qui ne peuvent créer ni projet ni groupe.

## Double authentification

Chaque utilisateur l'active dans *Paramètres utilisateur > Compte et double authentification*, avec n'importe quelle application qui donne des codes TOTP. Les codes de secours ne sont affichés qu'une fois : gardez-les.

Un administrateur peut l'imposer à tout le monde, et réinitialiser celle de quelqu'un qui a perdu son téléphone (*Administration > Utilisateurs*, ou `gitness admin user reset-mfa <id>`).

Avec la double authentification, git en HTTPS et l'API demandent un jeton d'accès personnel à la place du mot de passe.

### Après une migration depuis GitLab

Les codes qui marchaient déjà dans GitLab continuent de marcher si vous donnez à Gitness la clé de GitLab :

```shell
sudo jq -r '.gitlab_rails.otp_key_base' /etc/gitlab/gitlab-secrets.json
```

```shell
GITNESS_OTP_KEY_BASE=<otp_key_base>
```

Sans elle, les utilisateurs concernés ne peuvent plus se connecter tant qu'un administrateur n'a pas réinitialisé leur second facteur. Les clés de sécurité (WebAuthn) ne sont pas gérées : ces utilisateurs ont besoin d'un code, ou d'une réinitialisation eux aussi.

## Google, GitHub et Keycloak

Un fournisseur apparaît sur la page de connexion dès qu'il a un identifiant. L'adresse à donner au fournisseur est `<GITNESS_EXTERNAL_URL>/v1/oidc/<fournisseur>/callback`, où le fournisseur est `google`, `github` ou `keycloak`.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_OIDC_<FOURNISSEUR>_CLIENT_ID` | aucun | |
| `GITNESS_OIDC_<FOURNISSEUR>_CLIENT_SECRET` | aucun | |
| `GITNESS_OIDC_<FOURNISSEUR>_NAME` | le nom du fournisseur | Texte du bouton |
| `GITNESS_OIDC_<FOURNISSEUR>_IDENTITY` | `google_oauth2`, `github`, `openid_connect` | Nom du fournisseur dans la table `identities` de GitLab |
| `GITNESS_OIDC_GOOGLE_ISSUER` | `https://accounts.google.com` | |
| `GITNESS_OIDC_KEYCLOAK_ISSUER` | aucun | `https://keycloak.example.com/realms/<realm>`, ou n'importe quel serveur OpenID Connect |
| `GITNESS_OIDC_GITHUB_URL`, `GITNESS_OIDC_GITHUB_API_URL` | `https://github.com`, `https://api.github.com` | Pour GitHub Enterprise |
| `GITNESS_OIDC_<FOURNISSEUR>_UID_FIELD` | `sub` | Champ qui identifie l'utilisateur (pas pour GitHub) |
| `GITNESS_OIDC_<FOURNISSEUR>_GROUPS` | aucun | Seuls ces groupes peuvent se connecter (pas pour GitHub) |
| `GITNESS_OIDC_AUTO_CREATE` | `false` | Crée le compte d'un nouvel utilisateur |

Un compte existant est reconnu par l'identité que GitLab avait enregistrée, ou sinon par son adresse e-mail, si le fournisseur dit qu'elle est vérifiée.

### Depuis gitlab.rb

GitLab garde ses fournisseurs dans `/etc/gitlab/gitlab.rb`, pas dans sa base : il faut les réécrire.

| `gitlab.rb` | Gitness |
|---|---|
| `name` | `_IDENTITY` |
| `label` | `_NAME` |
| `app_id`, ou `args.client_options.identifier` | `_CLIENT_ID` |
| `app_secret`, ou `args.client_options.secret` | `_CLIENT_SECRET` |
| `args.issuer` | `_ISSUER` |
| `args.uid_field` | `_UID_FIELD` |
| `url` (GitHub Enterprise) | `GITNESS_OIDC_GITHUB_URL` et `_API_URL` |
| `omniauth_allow_single_sign_on` | `GITNESS_OIDC_AUTO_CREATE=true` |

Changez aussi l'adresse de redirection chez le fournisseur : celle de GitLab était `/users/auth/<nom>/callback`.

:::warning
Si la connexion par mot de passe était désactivée dans GitLab et qu'aucun fournisseur n'est configuré dans Gitness, personne ne peut se connecter. Configurez le fournisseur avant d'ouvrir le service.
:::

Il y a un seul fournisseur OpenID Connect à la fois, sous le nom `keycloak`. SAML et LDAP ne sont pas gérés.

## Jetons d'accès personnels

Un jeton sans date d'expiration n'expire jamais. GitLab les arrête au bout d'un an : les jetons qu'il a créés gardent la date qu'ils avaient.

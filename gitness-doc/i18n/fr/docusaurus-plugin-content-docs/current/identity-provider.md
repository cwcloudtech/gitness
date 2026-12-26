---
title: "Se connecter à vos applications avec Gitness"
sidebar_label: "Fournisseur d'identité"
description: "Utilisez Gitness comme serveur OAuth2, OpenID Connect ou SAML 2.0 : votre wiki, votre supervision et vos autres outils y connectent leurs utilisateurs."
tags:
  - gitness
  - OIDC
  - SAML
---

# Se connecter à vos applications avec Gitness

Votre wiki, votre supervision ou n'importe quel autre outil peut connecter ses utilisateurs avec leur compte Gitness. Gitness parle trois protocoles :

| Protocole | Pour | Dans GitLab CE |
|---|---|---|
| **OpenID Connect** | La plupart des outils d'aujourd'hui | Oui, aux mêmes adresses |
| **OAuth2** | Un outil qui appelle aussi l'API ou git pour l'utilisateur | Oui, aux mêmes adresses |
| **SAML 2.0** | Les outils qui ne connaissent que SAML | Non : c'est un ajout de Gitness |

Cette page parle de la connexion **aux autres outils**. Pour se connecter **à Gitness** avec Google, Keycloak ou un fournisseur SAML, lisez [Connexion](./sign-in.md).

## OpenID Connect et OAuth2 {#openid-connect}

### Enregistrer l'application {#register}

| Qui | Où |
|---|---|
| N'importe quel utilisateur | *Paramètres utilisateur > Applications* |
| Le propriétaire d'un groupe | *Paramètres > Applications* du groupe |
| Un administrateur | *Administration > Applications* |

L'endroit dit seulement qui gère l'application : tous les utilisateurs de Gitness peuvent s'y connecter. Un administrateur les voit toutes, et peut aussi en marquer une comme **de confiance** : ses utilisateurs n'ont pas à l'accepter.

1. Cliquez sur *Ajouter une application*, et donnez-lui un nom.
2. Écrivez ses **adresses de retour**, une par ligne. La documentation de l'outil les donne, sous le nom de *redirect URI* ou *callback URL*.
3. Laissez **L'application peut garder un secret** coché pour un outil qui tourne sur un serveur. Décochez-le pour un outil qui tourne dans le navigateur, sur un téléphone ou sur un ordinateur.
4. Choisissez les **scopes**. `openid`, `profile` et `email` suffisent pour se connecter.
5. Copiez le secret : il n'est affiché qu'une fois. *Renouveler le secret* en donne un autre, et arrête aussitôt l'ancien.

Avec la [ligne de commande](./cli.md) :

```shell
gitness application create --name Wiki --redirect-uri https://wiki.example.com/oauth/callback --scopes openid,profile,email
gitness application group create -g team --name Wiki --redirect-uri https://wiki.example.com/oauth/callback --scopes openid
gitness admin application update 4 --trusted
```

### Configurer l'outil {#set-up}

La plupart des outils n'ont besoin que de trois valeurs : l'adresse de Gitness, l'*ID de l'application* et le secret.

| Réglage de l'outil | Valeur |
|---|---|
| Issuer, ou URL du fournisseur | `<GITNESS_EXTERNAL_URL>` |
| Client ID | L'*ID de l'application* |
| Client secret | Le secret |
| Scopes | `openid profile email` |

Ils lisent le reste à `<GITNESS_EXTERNAL_URL>/.well-known/openid-configuration`. Si l'outil demande chaque adresse :

| Réglage | Adresse |
|---|---|
| Autorisation | `<GITNESS_EXTERNAL_URL>/oauth/authorize` |
| Jeton | `<GITNESS_EXTERNAL_URL>/oauth/token` |
| Informations de l'utilisateur | `<GITNESS_EXTERNAL_URL>/oauth/userinfo` |
| Clés (JWKS) | `<GITNESS_EXTERNAL_URL>/oauth/discovery/keys` |
| Révocation, introspection | `<GITNESS_EXTERNAL_URL>/oauth/revoke`, `<GITNESS_EXTERNAL_URL>/oauth/introspect` |

Un outil qui a un bouton **GitLab** marche aussi : donnez-lui l'adresse de Gitness à la place de celle de GitLab.

### Ce que voient les utilisateurs {#consent}

La première fois, Gitness demande à l'utilisateur d'accepter, et montre ce que l'application pourra faire :

![La page qui demande d'accepter une application](/img/screenshots/fr/authorize.webp)

Ce n'est pas redemandé pour les mêmes scopes, sauf par une application sans secret, qu'un autre programme pourrait imiter. *Paramètres utilisateur > Applications* liste les applications que vous avez acceptées, et *Révoquer* reprend ce qu'elles ont reçu.

### Ce que reçoit l'application {#claims}

| Claim | Valeur |
|---|---|
| `sub` | Le numéro du compte, qui ne change jamais |
| `name`, `given_name`, `family_name` | Le nom |
| `preferred_username`, `nickname` | Le nom d'utilisateur |
| `email`, `email_verified` | Avec le scope `email`, l'adresse du compte. Sans lui, l'adresse publique, s'il y en a une |
| `picture`, `profile`, `website` | Les adresses de la photo, de la page et du site de l'utilisateur |
| `groups_direct` | Dans l'`id_token` : les groupes où l'utilisateur a été ajouté |
| `groups` | Dans les informations de l'utilisateur : ces groupes, et ceux qui sont en dessous |
| `https://gitlab.org/claims/groups/owner`, `maintainer`, `developer` | Dans les informations de l'utilisateur : les groupes où il a ce rôle |

Ne faites confiance à `email` que si `email_verified` vaut `true`.

Le jeton d'accès dure deux heures, et se renouvelle avec le *refresh token*. Avec les scopes `api`, `read_api` ou `read_user`, il appelle l'[API](./api.md) pour l'utilisateur. Avec `read_repository` ou `write_repository`, il clone en HTTPS, avec le nom d'utilisateur `oauth2`.

### Après une migration depuis GitLab {#after-a-migration}

Les applications sont dans la base de GitLab : elles gardent leur identifiant, leur secret et leurs utilisateurs. Si Gitness a l'adresse qu'avait GitLab, il n'y a rien à changer dans vos outils.

Deux choses diffèrent :

- Le claim `sub_legacy` n'est pas envoyé.
- Une application ne peut pas s'enregistrer elle-même, et le *device flow* (un code tapé dans le navigateur pour un outil qui n'en a pas) et `client_credentials` ne sont pas gérés.

Pour que seuls les administrateurs et les propriétaires de groupes enregistrent des applications, le réglage de GitLab *Allow users to register any application to use GitLab as an OAuth provider* compte toujours : c'est la colonne `user_oauth_applications` d'`application_settings`.

## SAML 2.0 {#saml}

Un administrateur enregistre les applications dans *Administration > Applications > SAML* :

![Les applications SAML dans l'administration](/img/screenshots/fr/saml-applications.webp)

1. Donnez à l'outil les métadonnées de Gitness : `<GITNESS_EXTERNAL_URL>/v1/saml/idp/metadata`. S'il ne sait pas les lire, la page montre l'adresse de connexion, le certificat et son empreinte.
2. Cliquez sur *Ajouter une application*, et collez les métadonnées de l'outil. S'il n'en a pas, choisissez *Ses adresses* : l'**entity ID** et l'**ACS**, l'adresse qui reçoit les réponses.
3. Choisissez ce qui identifie un utilisateur, le **NameID** :

| NameID | Valeur |
|---|---|
| Identifiant (par défaut) | Le numéro du compte, qui ne change jamais |
| E-mail | L'adresse du compte |
| Nom d'utilisateur | Le nom d'utilisateur |

Avec la ligne de commande :

```shell
gitness admin application saml show
gitness admin application saml create --name Wiki --metadata-file wiki.xml
gitness admin application saml create --name Wiki --entity-id https://wiki.example.com/saml --acs-url https://wiki.example.com/saml/acs --name-id email
```

Les réponses ont ces attributs :

| Attribut | Valeur |
|---|---|
| `username`, `email`, `name` | Du compte |
| `first_name`, `last_name` | Le premier mot du nom, et les autres |
| `groups` | Les chemins des groupes de l'utilisateur, et de ceux qui sont en dessous |

Les réponses sont signées (RSA-SHA256). Elles sont aussi chiffrées si l'application a un certificat de chiffrement.

- Les utilisateurs n'ont pas à accepter une application SAML : seul un administrateur peut en ajouter une.
- Les réponses ne vont qu'à l'adresse enregistrée, quoi que dise la demande. C'est pour cela que la signature des demandes n'est pas vérifiée, et que vous n'avez pas à donner le certificat qui les signe.
- La connexion commence dans l'application. Gitness n'a pas de page pour en ouvrir une, et se déconnecter de l'une ne déconnecte pas de l'autre.

## Quelle connexion pour les utilisateurs {#sign-in}

L'utilisateur se connecte à Gitness comme d'habitude : mot de passe, second facteur, Google, Keycloak, SAML… S'il est déjà connecté, il revient directement dans l'application. Les utilisateurs bloqués, et ceux qui n'ont pas confirmé leur adresse, ne peuvent se connecter nulle part.

L'[audit trail](./audit.md) garde chaque connexion à une application.

---
description: "Retrouvez qui a modifié quoi, quand et depuis quelle adresse IP sur votre instance Gitness, avec les pages Audit trail et Adresses IP de l'administration."
tags:
  - gitness
  - security
---

# Audit trail et adresses IP

Deux pages de l'administration, *Audit trail* et *Adresses IP*, disent qui a modifié quoi, et d'où. Elles sont réservées aux administrateurs.

## Audit trail

Chaque action qui modifie quelque chose est enregistrée : dans l'interface, avec l'API, la CLI, l'assistant, et chaque `git push`, en HTTP ou en SSH. Les connexions aussi, y compris celles qui sont refusées. Les lectures ne le sont pas.

| Enregistré | |
|---|---|
| Qui | Le compte, et comment il s'est connecté (session, jeton, job, SSH...). Avec `sudo`, l'administrateur et le compte au nom duquel il a agi |
| Quoi | La route, le projet, le groupe ou le compte modifié, la réponse (statut), et les noms des paramètres envoyés |
| D'où | L'adresse IP et sa localisation |
| `cid` | L'identifiant de la requête, pour la retrouver [dans les logs](observability.md#logs) |

Les valeurs des paramètres ne sont jamais conservées : ni les mots de passe, ni le texte d'un ticket. Les requêtes des runners ne sont pas enregistrées, elles cacheraient tout le reste.

Une action reste dans l'audit trail quand son compte est supprimé, avec le nom qu'il avait. Tout est supprimé au bout d'un an, voir `GITNESS_AUDIT_RETENTION_DAYS`.

## Adresses IP

La page liste les adresses qui accèdent à l'instance, avec leur pays, leur ville, leur fournisseur et les comptes vus derrière elles. *Bannir* refuse une adresse partout : interface, API, git en HTTP et en SSH. Une adresse jamais vue peut aussi être bannie.

Une adresse ne peut pas être bannie quand :

* un administrateur l'a utilisée, ou
* c'est la vôtre.

Une adresse bannie est de nouveau autorisée dès qu'un administrateur lève le bannissement depuis une autre adresse, ou dès qu'un compte vu derrière elle devient administrateur. Avec plusieurs instances de l'API, un bannissement s'applique partout en moins de 20 secondes.

Un bannissement est annoncé dans les [messageries de l'instance](./observability.md#discord-slack-and-other-chats), et les tentatives d'une adresse bannie aussi, une fois par heure.

Si vous êtes bloqué dehors, levez tous les bannissements dans la base :

```sql
UPDATE gitness_ips SET data = data - 'ban';
```

### La vraie adresse des visiteurs

Derrière un reverse proxy, gitness lit l'adresse du visiteur dans l'en-tête `X-Real-Ip`. L'API ne le croit que s'il vient de la machine elle-même, d'un réseau privé ou d'une adresse de `GITNESS_TRUSTED_PROXY` : sinon, n'importe qui pourrait l'écrire et échapper à un bannissement. Si tous vos visiteurs ont l'adresse de votre proxy, ajoutez-la à cette variable.

### Localisation

La localisation vient de [ip-api.com](https://ip-api.com), puis d'[ipinfo.io](https://ipinfo.io) quand le premier ne répond pas. **Les adresses publiques de vos visiteurs leur sont envoyées**, une fois par adresse, et en clair pour le premier, dont le service gratuit n'a pas de HTTPS. Les adresses privées ne le sont jamais. `GITNESS_GEO_ENRICH_ENABLED=false` désactive cette recherche.

## Variables

Ce sont celles de l'API.

| Variable | Défaut | |
|---|---|---|
| `GITNESS_AUDIT_ENABLED` | `true` | Enregistre les actions |
| `GITNESS_AUDIT_RETENTION_DAYS` | `365` | Supprime les actions plus anciennes, et les adresses qui ne sont pas revenues depuis, sauf celles qui sont bannies. `0` garde tout |
| `GITNESS_IP_GUARD_ENABLED` | `true` | Enregistre les adresses et refuse celles qui sont bannies |
| `GITNESS_GEO_ENRICH_ENABLED` | `true` | Demande où sont les adresses |
| `GITNESS_IPINFO_TOKEN` | aucun | Jeton d'ipinfo.io, pour plus de requêtes |
| `GITNESS_TRUSTED_PROXY` | aucun | Adresses ou réseaux de vos reverse proxys, séparés par des virgules |

## API et CLI

```shell
gitness admin audit ls --user-id 12 --from 2026-12-01
gitness admin ip ls --search France
gitness admin ip ban 198.51.100.7 --reason "Essais de mots de passe"
gitness admin ip unban 198.51.100.7
```

Les routes sont sous `/v1/admin/audit` et `/v1/admin/ips`, voir [API](api.md).

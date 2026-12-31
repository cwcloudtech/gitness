---
title: "Fournisseur d'infrastructure : buckets et registres créés pour vous"
sidebar_label: "Fournisseur d'infrastructure"
description: "Reliez Gitness à CWCloud, pour que les groupes et les projets créent ou importent leurs buckets et leurs registres de conteneurs sans quitter Gitness."
tags:
  - gitness
  - CWCloud
  - S3
  - registre de conteneurs
---

# Fournisseur d'infrastructure

Un fournisseur d'infrastructure crée dans votre cloud ce qu'il faut à Gitness pour garder des fichiers ailleurs que sur son disque :

- le **bucket** des [dépôts scion](./scion.md#le-stockage-dans-un-bucket),
- le **registre de conteneurs** des images et des charts Helm, et le **bucket** des paquets : voir [les registres](./registry.md),
- le **bucket** des [sites de Pages](./pages.md).

Il donne leurs clés à Gitness, les renouvelle, et liste ce qui existe déjà pour l'importer. Personne n'a à ouvrir la console du cloud ni à copier une clé.

Le seul aujourd'hui est [CWCloud](https://www.cwcloud.tech), qui parle à plusieurs clouds.

:::info
Il est facultatif. Sans lui, les dépôts scion vont sur le disque, ou dans un bucket dont vous donnez la clé. Les images, les paquets et les sites vont alors eux aussi dans [un bucket que vous donnez](./registry.md#give-a-bucket).
:::

## Le connecter

Un administrateur de l'instance le fait une fois, dans *Administration > Infrastructure* :

| Champ | Ce que c'est |
|---|---|
| Clé d'API | Celle d'un **administrateur** de CWCloud : c'est ce qui permet à Gitness de créer des buckets et des registres |
| Adresse de l'API | Seulement si ce n'est pas la publique, `https://api.cwcloud.tech` |
| Réutiliser la connexion CWCloud comme fournisseur d'infrastructure | Quand CWCloud envoie déjà [les e-mails](./emails.md) : son adresse et sa clé servent, et rien d'autre n'est demandé |

Gitness essaie la clé, puis la chiffre. Elle n'est plus jamais montrée, et seul le serveur parle à CWCloud. Ce qui est créé appartient à l'utilisateur qui a cette clé.

## Créer un bucket ou un registre

Un propriétaire choisit le fournisseur, puis la région : rien d'autre n'est demandé.

| Pour | Où |
|---|---|
| Les images, les paquets et les sites | *Paramètres > Paquets et registres* d'un projet ou d'un groupe |
| Les dépôts scion | *Créer le bucket*, avec *Stockage objet (S3)*, pour un nouveau projet scion et dans les paramètres d'un projet ou d'un groupe |

- Il est privé. Il porte le nom du projet ou du groupe, et CWCloud y ajoute quelques caractères qui le rendent unique. Gitness garde le vrai nom, que les paramètres montrent.
- La création prend de quelques secondes à quelques minutes : restez sur la page. Quand le bucket d'un nouveau projet scion ne peut pas être créé, le projet ne l'est pas non plus.
- Quand un cloud n'a pas de registres de conteneurs, Gitness fait créer un bucket à la place, et [c'est lui le registre](./registry.md#in-a-bucket).
- Quand CWCloud ne donne pas de clé, le formulaire la demande dans deux champs.
- Gitness ne supprime jamais un bucket ni un registre : ni avec le projet, ni après un échec. Cherchez ceux dont vous n'avez pas besoin dans la console de CWCloud.

Tous ceux qui peuvent changer ces paramètres peuvent en créer un, sur le compte de l'instance chez CWCloud.

## En importer un existant {#import}

Un **administrateur de l'instance** peut aussi utiliser un registre ou un bucket qui est déjà sur ce compte : *En importer un existant* dans *Paquets et registres*, ou *Importer un bucket existant* pour les dépôts scion. Rien n'est créé.

- Les autres ne le peuvent pas : ce compte peut avoir des registres et des buckets sans rapport avec Gitness.
- La liste a ceux qui sont privés et prêts, et qu'aucun groupe ni projet n'utilise. Ce qui appartient aux autres utilisateurs de CWCloud n'y est pas.
- Gitness essaie la clé que CWCloud a. Si elle ne marche pas, rien n'est enregistré. S'il n'y en a pas, le formulaire la demande.
- Ce qui est déjà dedans y reste. Gitness ne le montre pas et ne le supprime pas.

## Changer la clé

- **Renouveler les clés** fait créer une nouvelle clé par CWCloud, et Gitness la garde. L'ancienne cesse aussitôt de fonctionner : changez-la dans les autres outils qui utilisent ce bucket ou ce registre.
- Pour en donner une vous-même, utilisez *Remplacer les clés*, ou tapez-la dans les paramètres du stockage pour les dépôts scion. Gitness l'essaie d'abord.

## Quand c'est refusé

| Réponse | Pourquoi | Que faire |
|---|---|---|
| 403, vous n'avez pas les droits | La clé d'API n'est pas, ou n'est plus, celle d'un administrateur de CWCloud | Un administrateur de l'instance la change dans *Administration > Infrastructure* |
| 405, le fournisseur ne l'implémente pas | CWCloud ne sait pas le créer dans ce cloud. Pour un registre de conteneurs, il ne sait pas non plus créer [un bucket à la place](./registry.md#in-a-bucket) | Choisir un autre fournisseur |
| 405, au renouvellement de la clé | CWCloud ne sait pas la renouveler dans ce cloud | La remplacer à la main |

## Avec l'API et la ligne de commande

```shell
# Les choix
gitness store clouds --kind registry
gitness store regions --kind registry --cloud scaleway
gitness store existing --kind registry

# Le registre d'un groupe : un nouveau, ou un existant
gitness store group create -g acme registry --cloud scaleway --region fr-par
gitness store group import -g acme registry --existing 42

# Le bucket de ses dépôts scion : "existing": "42" à la place des trois derniers champs en importe un
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "create_bucket": true, "cloud": "scaleway", "region": "fr-par"}'
```

`GET /v1/infrastructure/clouds`, `/v1/infrastructure/regions` et `/v1/infrastructure/existing` donnent les mêmes choix, pour un bucket ou avec `kind=registry`. `POST /api/v4/groups/:id/scion_storage/key` et `POST /api/v4/projects/:id/scion_storage/key` renouvellent la clé des dépôts scion.

---
title: "Tutoriel Scion : gestion de sources pour agents IA"
sidebar_label: "Travailler avec scion"
description: "Travaillez avec Scion sur Gitness, une gestion de sources faite pour les agents IA : changesets, merge requests, CLI, stockage S3 et benchmark face à git."
mdx:
  format: mdx
tags:
  - gitness
  - scion
  - CLI
---

# Travailler avec scion

Un projet de Gitness est de type **git** ou **scion**. Vous choisissez à la création, et git est la valeur par défaut. Les deux ont les mêmes fichiers, merge requests, commentaires et pipelines : ce qui change, c'est la façon d'y envoyer le code.

## Ce qu'est scion

Anthropic a décrit dans [Redesigning source control](https://www.anthropic.com/research/redesigning-source-control) un gestionnaire de sources où l'historique reste sur le serveur et où les clients, humains ou agents, sont toujours en ligne. L'article donne l'architecture, mais ni le code ni le format des messages.

[CarterT27/scion](https://github.com/CarterT27/scion) en est une implémentation indépendante en Rust, sous licence Apache 2.0, avec une spécification écrite. **Gitness parle son protocole, `scion.v1`**, et son client fonctionne avec Gitness. Merci à son auteur : le protocole, ses règles et les vecteurs de référence de nos tests viennent de là. Aucun des deux projets n'est affilié à Anthropic.

Ce protocole n'est donc pas celui d'Anthropic, qui n'a pas publié le sien. Nous aimerions que les forges s'accordent sur un protocole commun, et nous les invitons à un groupe de discussion pour figer sa spécification dans notre [lettre ouverte aux forges open source](/open-letter).

## Les mots

| | |
|---|---|
| **Changeset** | Un état de tous les fichiers, avec son parent, son auteur et son message. Son id vient de son contenu : `c1ee58…`. C'est le commit de git |
| **Changement** (*change*) | Ce sur quoi vous travaillez. Il garde le même id quand vous le corrigez ou le déplacez : `822ae3a2dbb8…` |
| **Révision** | Un des changesets successifs d'un changement |
| **Land** | Mettre des changements sur une branche. Le serveur fait lui-même le rebase |

Il n'y a ni commit local, ni index, ni `push` : `commit` envoie tout de suite le changement, qui attend là, sur aucune branche, jusqu'à son arrivée sur l'une d'elles ou sa merge request.

```mermaid
flowchart BT
  subgraph main["main"]
    m1["Add the prices"]
    m2["Set two prices"]
  end
  subgraph change["changement 822ae3a2dbb8"]
    r1["c1ee58…<br/>révision 1"]
    r2["c1fe9c…<br/>révision 2"]
    r3["c1ca00…<br/>révision 3"]
  end
  m2 --> m1
  r1 --> m1
  r2 --> m1
  r3 --> m2
  r1 -. amend .-> r2
  r2 -. rebase .-> r3
```

Trois révisions, un seul changement : les commentaires de la merge request restent sur le même objet.

## L'architecture du protocole

```mermaid
flowchart TB
  subgraph clients["Clients"]
    cli["gitness scion"]
    rust["scion (Rust)"]
    git["git"]
    web["Navigateur"]
  end
  proxy["Reverse proxy"]
  subgraph api["gitness-api"]
    rpc["scion.v1 (gRPC)"]
    rest["API REST"]
    http["git HTTP / SSH"]
    store["Changesets, changements, merges"]
  end
  db[("PostgreSQL<br/>gitness_scion_*")]
  repo[("Packs<br/>disque ou bucket S3")]
  cli -- "gRPC, HTTP/2, TLS" --> proxy
  rust -- "gRPC, HTTP/2, TLS" --> proxy
  cli -- "REST : merge requests" --> proxy
  web --> proxy
  git -- "clone, fetch, push" --> proxy
  proxy -- "/scion.v1.*" --> rpc
  proxy -- "/api/v4" --> rest
  proxy --> http
  rpc --> store
  rest --> store
  http --> store
  store -- "ids, changesets, branches, commits" --> db
  store -- "fichiers" --> repo
```

* Les ids sont des empreintes BLAKE3 du contenu. Le même contenu a le même id partout : un client vérifie ce qu'il reçoit et n'envoie que ce qui manque.
* Chaque changeset est aussi un commit de git, avec son sha. C'est ainsi que les merge requests, la recherche et les pipelines fonctionnent comme d'habitude, et que git marche toujours, alors qu'[il n'y a pas de dépôt git](#git-sans-git).
* Les tables de scion sont à côté de celles de GitLab, qui ne changent pas.

D'une modification jusqu'à `main` :

```mermaid
sequenceDiagram
  autonumber
  participant W as Copie de travail
  participant S as gitness (scion.v1)
  participant D as PostgreSQL + packs
  W->>S: clone: Resolve main, GetObjects
  S-->>W: arbres et fichiers
  Note over W: Vous modifiez des fichiers
  W->>S: commit: HasObjects, UploadObjects
  Note right of S: Seulement ce que le serveur n'a pas
  W->>S: CreateChangeset (parent, delta, message, changement)
  S->>D: le changeset + son commit git
  S-->>W: l'id du changeset
  W->>S: land main
  S->>D: rebase sur la tête, nouvelle version de main
  alt Les mêmes lignes ont changé sur main
    S-->>W: MERGE_CONFLICT
    Note over W: rebase, resolve, commit, land
  else
    S-->>W: nouvelle tête, version 3
  end
```

### Où est gardé un dépôt

```mermaid
flowchart LR
  subgraph disk["Par défaut : le disque"]
    direction TB
    a1["gitness-api"] & a2["gitness-api"] --> d1[("PostgreSQL<br/>branches, commits, petits fichiers")]
    a1 & a2 --> v[("Dossier des données<br/>packs, partagé par toutes")]
  end
  subgraph s3["En option : un stockage objet"]
    direction TB
    b1["gitness-api"] & b2["gitness-api"] --> d2[("PostgreSQL<br/>branches, commits, petits fichiers")]
    b1 & b2 --> o[("Bucket S3<br/>packs")]
  end
```

Un projet git est un dépôt git sur le disque. Un projet scion, non : ce sont des lignes dans PostgreSQL, et des packs, des fichiers qui ne changent jamais. Les packs sont sur le disque par défaut, ou bien dans un **stockage objet** que vous choisissez [pour un groupe ou pour un projet](#le-stockage-dans-un-bucket).

* Un changement écrit son commit, ses fichiers et la branche qui bouge dans une seule transaction. Il n'écrit ni sur le disque, ni dans le bucket.
* Ce qui est gros va directement dans un pack : un fichier de plus de 1 Mo, ou un push de plus de 4 Mo, une fois compressé.
* Toutes les dix minutes, quand les fichiers de la base prennent plus de 8 Mo, ils la quittent pour un pack, avec seulement les différences entre leurs versions.

Aucune instance n'a de copie à elle, et aucun verrou ne couvre tout un projet : deux branches bougent en même temps, et envoyer un changement n'attend personne. Les land sur une même branche passent l'un après l'autre, puisque chacun commence là où le précédent s'est arrêté.

### Git, sans git

Le serveur ne lance pas `git` pour un projet scion, et n'a pas de dépôt git pour lui. Pourtant, `git clone` marche. Comment ?

**Un dépôt git n'est qu'un ensemble d'objets, et git ne regarde jamais comment le serveur les garde.** Il les demande avec un protocole, et vérifie la réponse avec leur sha. Il suffit donc de donner les bons octets :

1. **Les objets.** Un commit, un dossier et un fichier ont un format exact, et leur sha en est le SHA-1. Quand un changeset arrive, Gitness écrit le commit que git aurait écrit, à l'octet près, et garde son sha à côté de l'id de scion. Un projet a deux noms pour le même contenu : BLAKE3 pour scion, SHA-1 pour git.
2. **Les branches et les tags** sont des lignes dans PostgreSQL. Les lister, c'est une requête.
3. **Le protocole.** Gitness répond lui-même à `git-upload-pack` (clone, fetch) et à `git-receive-pack` (push), en HTTP et en SSH. Pour cloner, git dit ce qu'il veut et ce qu'il a. Gitness parcourt les commits, trouve ce qui manque et l'envoie dans un pack.
4. **Les packs** sont au format de git. Ce qui a été compressé une fois est envoyé tel quel, sans l'ouvrir.
5. **Un push** fait le chemin inverse : Gitness lit le pack, vérifie chaque objet, et fait des changesets avec les commits. Puis la branche bouge dans une transaction, avec les mêmes règles qu'un land : les droits, les branches protégées, les merge requests et les pipelines.

```mermaid
sequenceDiagram
  autonumber
  participant G as git
  participant A as gitness-api
  participant P as PostgreSQL
  participant S as Packs
  G->>A: quelles branches ?
  A->>P: les noms du projet
  A-->>G: main = 4f2a…
  G->>A: je veux 4f2a…, j'ai 91c0…
  A->>P: les commits entre les deux, et ce qu'ils apportent
  A->>S: ces morceaux des packs
  A-->>G: un pack
  Note over G: git vérifie chaque sha
```

Les merges, les diffs, le blame et les archives sont calculés de la même façon, en Go. Nous les avons comparés avec git 2.56 sur des milliers de commits. Deux choses ne sont pas toujours pareilles : un diff peut être découpé à d'autres endroits, et s'applique quand même, et un fichier ajouté dans un dossier que l'autre côté a renommé reste là où il a été ajouté.

Le programme `git` reste dans l'image pour ce qui est vraiment git : les projets git, les conversions, et les échanges avec les autres serveurs, comme un import par URL.

## Créer le projet

Dans l'interface : *Nouveau projet*, puis *Type de dépôt : Scion*. Ou avec la [ligne de commande](./cli.md) :

```shell
gitness configure      # une fois : l'adresse du serveur et un token d'accès
gitness project create shop --repository-type scion
```

Avec l'API, c'est le `repository_type` optionnel de `POST /api/v4/projects` : `git` (par défaut) ou `scion`. Un projet importé par URL peut être de type scion : il garde ses commits.

Avec *Scion*, un propriétaire du groupe choisit aussi le *Stockage* du nouveau projet : *Hériter du groupe parent* (le plus proche qui a choisi), le disque, ou [un bucket](#le-stockage-dans-un-bucket) à lui. Avec l'API, c'est `scion_storage`, avec les mêmes champs que plus bas.

### Convertir un projet existant

Un propriétaire du projet change son type, de git à scion ou l'inverse, dans *Paramètres > Général*, sous la visibilité. Les commits gardent leur sha, et les tickets, les merge requests, les commentaires et les pipelines restent. C'est quand même risqué pour les contributeurs : prévenez-les d'abord.

* **De git à scion** : les clones de git continuent de marcher, avec les mêmes sha. Une branche dont scion n'accepte pas le nom, `Feature/A` par exemple, ne peut plus qu'être lue : renommez-la avant. La branche par défaut doit avoir un nom valide.
* **De scion à git** : les clients scion ne marchent plus sur le projet, et leurs copies de travail ne servent plus : les contributeurs envoient avant ce qu'ils ont, puis clonent à nouveau avec git. Un changement qui n'est sur aucune branche reçoit la sienne, `changes/<id>`. L'identité des changements, leurs révisions et l'historique des branches dans scion sont perdus : reconvertir le projet ne les ramène pas.

Si le projet redevient de type scion, `gitness scion` se reconnecte tout seul, mais les changesets ont de nouveaux identifiants. Dans une copie de travail sans modification, repartez de la version actuelle de la branche :

```shell
gitness scion goto main
```

Si elle a des modifications, clonez à nouveau le projet dans un autre dossier, et copiez-y vos fichiers. Un autre client scion a besoin d'un nouveau jeton, avec `gitness scion token`.

Le serveur convertit le dépôt en arrière-plan, ce qui peut prendre plusieurs minutes pour un long historique. Jusqu'à la fin, le dépôt est verrouillé : tout le monde peut le lire, et personne ne peut modifier ses branches ni ses tags. Si la conversion échoue, les paramètres disent pourquoi, et le projet reste comme il était.

L'ancien dépôt git reste sept jours sur le disque du serveur, puis il est supprimé.

Avec l'API : `POST /api/v4/projects/:id/conversion` avec le `repository_type`, puis `GET` sur la même adresse pour la suivre.

### Mettre à jour depuis une version d'avant la 1.12.0

Jusqu'à la 1.11, un projet scion avait un dépôt git sur le serveur. La mise à jour les convertit toute seule :

1. La migration de la base la programme, et elle commence cinq minutes plus tard. Arrêtez les instances de l'ancienne version.
2. Jusqu'à la fin de sa conversion, un projet est en lecture seule. Les branches, les tags, les merge requests, les commentaires et les changements en attente restent.
3. Les copies de travail de scion doivent être clonées à nouveau : les changesets ont de nouveaux ids. Celles de git ne changent pas.

:::warning
Les projets qui sont **dans un bucket** avec une version d'avant doivent être convertis en git avant la mise à jour, puis à nouveau en scion après. Sinon, la migration s'arrête, donne leurs noms et ne change rien.
:::

[Faites une sauvegarde](./backup.md) avant, comme pour toute mise à jour.

### Le stockage dans un bucket

Un propriétaire choisit où sont gardés les dépôts scion, dans *Paramètres > Général > Stockage des dépôts scion*, d'un groupe ou d'un projet. Le choix le plus proche l'emporte : celui du projet, puis de son groupe, puis des groupes au-dessus. Sans aucun, c'est le disque. *Disque de l'instance* sur un projet l'y laisse même si son groupe a un bucket.

Tout stockage qui a une API S3 convient : donnez son adresse, la région, le bucket (qui doit exister, sauf si [CWCloud le crée](#faire-créer-le-bucket)), un dossier si vous voulez, et une clé qui peut y lire, écrire et supprimer. Gitness les essaie avant de les enregistrer. La clé secrète est chiffrée, et n'est plus jamais montrée.

Les dépôts existants du groupe se déplacent alors en arrière-plan, avec leurs wikis. Chacun est en lecture seule pendant son propre déplacement. Cela marche dans tous les sens : du disque vers un bucket, d'un bucket vers un autre, et de retour sur le disque. L'ancien emplacement est vidé une heure après le déplacement. Les nouveaux projets vont directement dans le bucket. Après un transfert vers un autre groupe, les paramètres du projet proposent de le déplacer.

Avec l'API, `GET`, `PUT` et `DELETE` (pour hériter à nouveau) sur `/api/v4/groups/:id/scion_storage` ou `/api/v4/projects/:id/scion_storage` :

```shell
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "endpoint": "https://s3.fr-par.scw.cloud", "region": "fr-par", "bucket": "acme-scion", "access_key": "…", "secret_key": "…"}'
```

:::warning
Avec plusieurs instances qui ne partagent pas de disque, déplacez les dépôts qui sont encore sur un disque **avant** de démarrer la deuxième instance : seule celle qui a le disque peut les déplacer.
:::

#### Faire créer le bucket

Un administrateur peut relier l'instance à [CWCloud](https://console.cwcloud.tech), dans *Admin > Infrastructure*, avec la clé d'API d'un **administrateur** de CWCloud, et l'adresse de son API si ce n'est pas la publique. Quand CWCloud envoie déjà [les e-mails](./emails.md), *Réutiliser la connexion CWCloud comme fournisseur d'infrastructure* prend plutôt son adresse et sa clé. La clé est chiffrée et n'est plus jamais montrée, et seul le serveur parle à CWCloud.

*Créer le bucket* apparaît alors avec *Stockage objet (S3)*, pour un nouveau projet scion et dans les paramètres d'un projet ou d'un groupe. Choisissez le fournisseur et la région : rien d'autre n'est demandé.

* Le bucket est privé. Il porte le nom du projet, ou celui du groupe dans ses paramètres, et CWCloud y ajoute quelques caractères qui le rendent unique. Gitness garde le vrai nom, que les paramètres montrent.
* La création prend de quelques secondes à quelques minutes. Gitness attend le bucket et sa clé, les essaie, puis les enregistre. Si quelque chose échoue, rien n'est enregistré, et le projet n'est pas créé.
* Si la clé d'API n'est pas, ou n'est plus, celle d'un administrateur de CWCloud, Gitness répond que vous n'avez pas les droits de créer un bucket sur l'infrastructure (403).
* Si le fournisseur ne sait pas le faire, la réponse est une 405, tout de suite et sans rien créer : choisissez-en un autre. De même pour une clé qu'il ne sait pas renouveler : remplacez-la à la main.
* Quand CWCloud crée le bucket sans clé, le formulaire demande sa clé d'accès et sa clé secrète.
* Tous ceux qui peuvent choisir le stockage d'un projet ou d'un groupe peuvent créer un bucket, sur le compte de l'instance chez CWCloud.
* Gitness ne supprime jamais un bucket : ni avec le projet, ni après un échec. Cherchez ceux dont vous n'avez pas besoin dans la console de CWCloud.

Avec l'API, `GET /v1/infrastructure/clouds` et `GET /v1/infrastructure/regions?cloud={cloud}` donnent les choix :

```shell
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "create_bucket": true, "cloud": "scaleway", "region": "fr-par"}'
```

#### Remplacer la clé

Saisissez une autre clé d'accès et sa clé secrète dans les mêmes paramètres, à tout moment : Gitness les essaie, puis les utilise aussitôt. Rien ne se déplace, et cela marche même quand le projet est archivé ou pendant un déplacement, dont la clé a pu expirer.

Quand l'instance est reliée à [CWCloud](#faire-créer-le-bucket), *Renouveler les clés* le fait pour vous : CWCloud crée une nouvelle clé, et Gitness l'écrit partout où il utilisait l'ancienne, dans les autres groupes et projets aussi. L'ancienne cesse aussitôt de fonctionner : changez-la dans vos autres outils. Le bucket ne vient pas forcément de Gitness, mais ce doit être un bucket de CWCloud.

Avec l'API, c'est `PUT` avec la nouvelle clé, ou `POST /api/v4/groups/:id/scion_storage/key` et `POST /api/v4/projects/:id/scion_storage/key` pour CWCloud.

#### La copie sur le disque

Une instance garde sur son propre disque ce qu'elle a lu dans un bucket, pour ne pas le redemander : jusqu'à 2 Go, puis ce qui a servi il y a le plus longtemps s'en va. Ce n'est qu'une copie. Elle peut être perdue ou supprimée à tout moment, une partie abîmée est relue dans le bucket, et les droits sont toujours vérifiés dans la base de données.

[Sa place et sa taille](./configuration.md#scion) se changent. Donnez-lui autant que les packs des projets souvent lus, et vérifiez que le disque a la place : dans Kubernetes, elle compte dans le stockage éphémère du pod. Ce qu'un projet supprimé y avait s'en va avec le temps, comme le reste.

À côté, depuis la version 1.12.6 et pour tous les projets scion, une instance garde **les fichiers qu'elle a envoyés, compressés en zstd**, jusqu'à 1 Go de plus. Les packs sont ceux de git, que les clients de scion ne lisent pas : sans cette copie, le serveur les rouvre à chaque lecture. La première lecture part comme avant, et les fichiers sont compressés après elle, en arrière-plan. Les suivantes sont envoyées telles qu'elles sont gardées. Cette copie est vidée au démarrage de l'instance, rien ne change dans les dépôts, et les clients n'ont rien à mettre à jour.

En tout, prévoyez [3 Go de disque par instance](./installation.md#la-place-sur-le-disque) avec un bucket, 1 Go sans.

### Passer à l'échelle, sans aucun état

La vitesse des agents n'est pas le seul gain. Avec ses projets scion dans un bucket, `gitness-api` est **pour de vrai stateless**, et se multiplie horizontalement comme n'importe quel autre service web :

* démarrez autant d'instances que vous voulez, sur n'importe quelle machine, sans NFS ni autre disque partagé ;
* chacune lit et écrit tous les projets scion. Il n'y a pas d'instance principale, ni de serveur qui possède un dépôt ;
* une instance peut être arrêtée, remplacée ou perdre son disque à tout moment : PostgreSQL et le bucket ont tout, et elle n'a pas de copie à refaire.

Pour que toute l'instance soit stateless, il faut trois choses de plus : les autres fichiers vont aussi dans un [stockage objet](./configuration.md#stockage-objet), les [clés d'hôte SSH](./scaling.md#les-clés-dhôte-ssh) sont données à toutes les instances, et aucun projet n'utilise git. **Les projets git ont toujours besoin d'un dossier que toutes les instances partagent.**

## Travailler avec la CLI

### Récupérer les fichiers

```shell
gitness scion clone team/shop
cd shop
```

```
shop: c12597b62a1634 of main, 0 files
```

La copie de travail suit `main`, ou la branche donnée avec `--ref`. Elle n'a pas d'historique : c'est le serveur qui l'a. Les fichiers `.gitignore` comptent, comme avec git.

### Ne récupérer que certains dossiers

Quand le projet est gros et que vous travaillez sur une partie :

```shell
gitness scion clone team/shop --sparse web/app --sparse docs
```

Vous obtenez ces dossiers, et les fichiers placés directement dans les dossiers au-dessus (`README.md`, `web/package.json`), comme avec `git sparse-checkout`. Le reste demeure sur le serveur : il n'est pas téléchargé, et vos changesets n'y touchent pas. Avec les sources de Linux, sur un seul ordinateur :

| | Fichiers | Taille | Temps |
|---|---|---|---|
| Tout le projet | 97 314 | 1,7 Go | 32 à 34 s |
| `--sparse net/ipv4` | 161 | 4,7 Mo | 0,35 s |

Vous pouvez changer d'avis à tout moment :

```shell
gitness scion sparse               # ce que vous avez
gitness scion sparse add api       # un dossier de plus
gitness scion sparse remove docs   # un de moins
gitness scion sparse set web       # seulement celui-ci
gitness scion sparse off           # tout le projet
```

* Un dossier avec des modifications qui ne sont pas dans un changeset ne peut pas être fermé : faites d'abord un `commit`.
* Un nouveau fichier en dehors de vos dossiers est refusé par `commit`, car le projet en a peut-être déjà un à cet endroit : ouvrez son dossier avec `sparse add`.
* Si un rebase a un conflit dans un fichier que vous n'avez pas, le fichier arrive pour que vous le régliez, puis repart avec le `commit` qui termine le rebase.

Le client Rust a la même chose : `scion checkout main shop --sparse web/app`, puis `scion sparse add` et `scion sparse remove`. Il ne prend pas les fichiers des dossiers au-dessus.

### Ne télécharger les fichiers qu'une fois

Depuis la version 1.12.9, `gitness scion` garde sur votre machine les fichiers qu'il a reçus, pour toutes vos copies de travail. Le clone suivant, celui d'un agent ou d'un job par exemple, ne demande au serveur que la branche et les fichiers qui ont changé. Si plusieurs clones commencent ensemble, un seul télécharge et les autres l'attendent.

Le serveur n'envoie alors presque plus rien : voir [nos mesures](#avec-le-cache-de-la-cli).

Il n'y a rien à lancer ni à configurer. Deux [réglages](./cli.md#les-réglages-du-cache) changent sa place et sa taille, 2 Go par défaut : au-delà, ce qui a servi il y a le plus longtemps s'en va.

* Les branches ne sont jamais gardées : vous avez toujours la dernière version, et le serveur vérifie vos droits à chaque fois.
* Chaque fichier est vérifié avec son identifiant quand il sort du cache. Un cache perdu ou abîmé est simplement retéléchargé : vous pouvez le supprimer à tout moment.
* Seul votre utilisateur peut le lire. Il garde les fichiers même si vous perdez l'accès au projet, comme une copie de travail.
* Dans un job de CI qui tourne dans un conteneur, le cache est perdu avec lui : mettez-le dans un volume, avec `GITNESS_SCION_LOCAL_CACHE_PATH`. Tous les jobs qui ont ce volume peuvent alors lire ce qu'il contient : ne le partagez pas entre des projets qui n'ont pas les mêmes membres.

### Envoyer un changement

```shell
gitness scion status
gitness scion diff
gitness scion commit -m "Set the price of the apple"
```

```
Committed c166ca72155715: 1 file
```

Il n'y a rien à ajouter avant : tous les fichiers comptent, ou seulement ceux que vous nommez (`gitness scion commit -m "…" prices.txt`). `gitness scion restore prices.txt` abandonne une modification.

Un deuxième `commit` fait un deuxième changement par-dessus le premier : une pile.

Si une commande ne peut pas joindre le serveur à travers un proxy, elle le dit au bout de 15 secondes au plus. La CLI utilise celui de `HTTPS_PROXY` : supprimez cette variable si le proxy n'est pas nécessaire, ou ajoutez votre serveur à `NO_PROXY`.

### Le corriger

```shell
gitness scion amend                      # avec les modifications des fichiers
gitness scion amend -m "Un meilleur titre"  # avec un autre message
```

```
Amended as c1fe9c74d0714c: 1 file. The change is still 822ae3a2dbb837d21e3c94675604827f
```

### Le faire relire

```shell
gitness scion mr
```

La commande ouvre la merge request de votre pile, dont le titre est celui de votre dernier changement. Vous discutez, commentez des lignes, approuvez et mergez ensuite comme avec git. Chaque `amend` la met à jour, et l'onglet des changements compare les versions.

Ce qui a été envoyé sans merge request est dans *Merge requests > Changements à relire*, où un bouton en ouvre une, et ici :

```shell
gitness scion changes
gitness scion branch 822ae3a2dbb8   # sa branche, changes/822ae3a2dbb8, pour une merge request
```

Pour essayer la merge request de quelqu'un d'autre : `gitness scion goto changes/822ae3a2dbb8`.

### Le mettre sur la branche sans relecture

```shell
gitness scion land
```

```
c11d96e3c9a5fd is on main (version 2): 1 changeset landed
```

C'est le `git push` de quelqu'un qui a le droit de pousser sur la branche : une branche protégée refuse les autres. Vous n'avez pas besoin d'être à jour, puisque le serveur fait le rebase de vos changements. `--ref` vise une autre branche, et la crée au besoin.

### Suivre la branche, résoudre un conflit

```shell
gitness scion rebase
```

```
Conflict: prices.txt
Error: the rebase waits: solve the conflicts, run gitness scion resolve <path> for each file, then gitness scion commit (or gitness scion rebase --abort)
```

Le fichier contient les deux côtés. `ours` est la branche, `theirs` est votre changement :

```
<<<<<<< ours
apple 2
||||||| base
apple
=======
apple 1
>>>>>>> theirs
```

Gardez ce qui est juste, retirez les marqueurs, puis :

```shell
gitness scion resolve prices.txt
gitness scion commit
```

Les autres changements de la pile suivent. `gitness scion rebase --abort` revient au point de départ.

### Lire l'historique

```shell
gitness scion log -n 5
gitness scion log --path prices.txt
gitness scion show c166ca72
gitness scion blame prices.txt
gitness scion cat prices.txt main
gitness scion goto c166ca72       # puis « goto main » pour revenir
```

Une révision est le nom d'une branche, le début d'un id, `main~1` pour celle d'avant, `main@2` pour la version 2 de la branche, ou `git:<sha>` pour un commit.

### De git à scion

| git | scion |
|---|---|
| `git clone` | `gitness scion clone` |
| `git add` + `git commit` + `git push` sur une branche | `gitness scion commit` |
| `git commit --amend` + `git push --force` | `gitness scion amend` |
| `git pull --rebase` | `gitness scion rebase` |
| `git add` + `git rebase --continue` | `gitness scion resolve` + `gitness scion commit` |
| `git push origin HEAD:main` | `gitness scion land` |
| `git switch`, `git checkout <sha>` | `gitness scion goto` |
| `git restore` | `gitness scion restore` |
| `git clone --sparse` + `git sparse-checkout set` | `gitness scion clone --sparse`, `gitness scion sparse` |

Vous débutez aussi avec git ? Il y a [un tutoriel](./git.md).

## Avec le client Rust

### L'installer

[CarterT27/scion](https://github.com/CarterT27/scion) ne publie pas de binaire : vous compilez son client, `scion`, sur votre ordinateur. Il faut Rust et le compilateur de Protocol Buffers, `protoc` :

```shell
# macOS
brew install rustup protobuf
export PATH="$(brew --prefix rustup)/bin:$PATH"   # à garder dans votre ~/.zshrc

# Debian, Ubuntu
sudo apt install build-essential curl git protobuf-compiler
curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh
. "$HOME/.cargo/env"
```

Puis le client lui-même. La compilation prend quelques minutes, et met `scion` dans `~/.cargo/bin` :

```shell
rustup toolchain install 1.98.0 --profile minimal
cargo +1.98.0 install --locked --git https://github.com/CarterT27/scion scion-cli
export PATH="$HOME/.cargo/bin:$PATH"   # à garder dans votre ~/.zshrc ou ~/.bashrc
scion --help
```

La même commande `cargo` avec `--force` le met à jour, et `cargo uninstall scion-cli` l'enlève. Vous n'avez besoin que du client : le serveur, c'est Gitness.

### L'utiliser

Donnez-lui l'adresse du serveur et une session de 12 heures :

```shell
eval "$(gitness scion token -p team/shop)"
scion checkout main shop
cd shop && scion status
```

Sans la CLI de Gitness, `scion login` affiche un code à saisir dans l'interface, où vous choisissez le projet. Pour un script, un token d'accès avec la portée `api` ou `write_repository` sert de secret, et le projet est le nom du service :

```shell
export SCION_ENDPOINT=https://gitness.example.com
SCION_SERVICE_SECRET=glpat-... scion login --service team/shop
```

Une session vaut pour un projet, avec vos droits dessus. Les copies de travail des deux clients ne sont pas interchangeables, mais elles peuvent suivre le même projet.

### Son cache sur une machine

Ce client n'a pas le cache de `gitness scion`, mais le même projet fournit `scion-daemon` : un programme qui tourne sur une machine, et répond à la place du serveur ce qu'il a déjà. Il fonctionne avec Gitness. Après un premier checkout, les suivants n'ont reçu aucun fichier du serveur.

```toml
# scion-daemon.toml
socket = "/run/scion/shop.sock"
upstream = "https://gitness.example.com"
cache_dir = "/var/cache/scion/shop"
```

```shell
scion-daemon --config scion-daemon.toml
SCION_ENDPOINT=unix:///run/scion/shop.sock scion checkout main shop
```

:::warning
* **Lancez-en un par projet**, avec sa propre socket et son propre dossier. Il a été fait pour des serveurs qui n'ont qu'un dépôt : avec deux projets, il prend le `main` de l'un pour le `main` de l'autre.
* **Mettez d'abord Gitness à jour en 1.12.8.** Avec une version plus ancienne, le daemon peut donner un fichier à un utilisateur qui n'a pas accès à son projet, s'il en connaît l'identifiant.
:::

## Avec git

Un projet scion est aussi un projet git pour ceux qui préfèrent : `git clone`, `git fetch` et `git push` marchent, en HTTP et en SSH, avec les tags, les clones partiels et ceux sans tout l'historique. Un push suit les règles de git : quand `main` a bougé, il est refusé, et c'est à vous de faire le rebase. Seul un client scion laisse le serveur le faire.

* Chaque commit que vous poussez devient un changeset, avec le même sha.
* Un commit corrigé avec `--amend` est un autre changement. Avec `gitness scion amend`, c'est une nouvelle révision du même.
* Le nom d'une branche doit être un de ceux que [scion accepte](#limites), sinon le push est refusé.

[Comment ça marche sans aucun dépôt git](#git-sans-git).

### Les tags, les releases et les pipelines

Ils sont les mêmes que dans un projet git. Les runners clonent avec git, les jobs envoient leurs artefacts, et un job peut créer une release avec son token, avec les artefacts comme fichiers.

* Un tag se crée avec git, l'API ou l'interface. Les clients scion le lisent par son nom : `gitness scion clone team/shop --ref v1.0`, `gitness scion goto v1.0`. Ils ne font pas de land dessus, puisqu'un tag ne bouge pas.
* Les tags, les releases et les artefacts restent quand un projet change de type.
* Les archives des sources ont les mêmes fichiers, mais pas toujours les mêmes octets que celles d'un projet git. Ne comparez pas leurs sommes de contrôle après une conversion.

## Benchmark

import ScionBench from '@site/src/components/ScionBench';
import ScionScale from '@site/src/components/ScionScale';
import ScionNeeds from '@site/src/components/ScionNeeds';

Est-ce que ça tient avec un gros projet, et quand beaucoup d'agents envoient sur la même branche ? Nous l'avons mesuré avec **les sources de Linux 7.4** : 97 000 fichiers et 1,7 Go, en un seul commit sans l'historique d'avant. Tout tourne sur un seul ordinateur : Apple M1, avec le serveur et PostgreSQL 13 dans des conteneurs avec 8 CPU et 8 Go. Les pipelines sont désactivés.

### Face à git

Le même serveur en version 1.12.1, un projet git et un projet scion, et les vrais clients : `git` et `gitness scion`. Chaque agent a sa copie, avec seulement le dossier `net/ipv4` car vingt copies entières ne tiennent pas sur cet ordinateur. Il modifie ses propres fichiers, donc sans jamais de conflit, et les envoie sur `main` en même temps que les autres. Quand git refuse un push, l'agent fait `git pull --rebase` et pousse à nouveau.

<ScionBench of="git" />

<details>
<summary>Tous les chiffres</summary>

| Agents × changements | | Jusqu'à ce que tout soit sur `main` | Médiane pour un changement | 95 % des changements sous | Push refusés |
|---|---|---|---|---|---|
| 1 × 10 | git | 2,9 à 3,9 s | 0,29 à 0,34 s | 0,3 à 0,4 s | 0 |
| | scion | 4,3 à 4,9 s | 0,43 à 0,46 s | 0,5 à 0,6 s | 0 |
| 10 × 3 | git | 22,9 à 25,4 s | 0,79 à 0,84 s | 19,7 à 22,1 s | 91 à 95 |
| | **scion** | **1,7 à 1,9 s** | **0,53 à 0,58 s** | **0,6 à 0,8 s** | **0** |
| 20 × 3 | git | 76,8 à 83,3 s | 1,51 à 1,86 s | 70,6 à 74,9 s | 357 à 406 |
| | **scion** | **3 à 3,4 s** | **0,95 à 1,02 s** | **1,1 à 1,3 s** | **0** |

Trois mesures de chaque.

</details>

**Seul, git est un peu plus rapide.** Ensemble, les agents avec git passent leur temps à recommencer, car un seul push gagne à chaque fois. Avec scion, c'est le serveur qui rebase : chaque changement est envoyé une seule fois, et 20 agents ont fini environ 25 fois plus tôt.

#### Avec plus d'agents

Le gain n'est pas exponentiel, il grandit à peu près comme le nombre d'agents : 13 fois à 10 agents, 25 fois à 20. Avec deux fois plus d'agents, git refuse quatre fois plus de push, car chaque push qui gagne fait recommencer tous les autres. Scion a seulement plus de changements à envoyer.

<ScionScale />

Après 20 agents, rien n'a été mesuré. La projection prolonge la pente de git entre 10 et 20 agents, et compte scion en proportion des changements. Elle dit comment ça grandit, pas ce que vous obtiendrez : avec des milliers d'agents, le serveur, le réseau et la file de `main` ont des limites qu'elle ne connaît pas, et une équipe avec git utiliserait une file de merge bien avant.

#### Seul

Pour obtenir une copie, et y travailler seul :

| | git | scion |
|---|---|---|
| Tout le projet, 97 000 fichiers | 27 à 28 s | 32 à 34 s |
| Seulement `net/ipv4` | 0,65 s | 0,35 s |
| Un changement dans une copie entière, médiane | 0,40 à 0,42 s | 1,6 à 1,7 s |

Dans une copie entière, `gitness scion` est quatre fois plus lent que git pour un changement : chaque commande regarde à nouveau les 97 000 fichiers. Avec un projet de cette taille, [ne prenez donc que les dossiers utiles](#ne-récupérer-que-certains-dossiers).

### Face à Sapling

[Sapling](https://sapling-scm.com) est la gestion de sources de Meta, et Anthropic le cite parmi ce qui a précédé Scion. Nous avons comparé ce que tout le monde peut installer : son client, `sl` 0.2, **avec un serveur git**. Ici avec les sources de Go (15 573 fichiers, un seul commit), des copies entières sans aucun cache, et Gitness 1.12.9 comme serveur pour les trois. Quand un push est refusé, l'agent récupère `main`, rebase et repousse aussitôt.

<ScionBench of="sapling" />

<details>
<summary>Tous les chiffres</summary>

| | git 2.47 | Sapling et un serveur git | scion |
|---|---|---|---|
| Obtenir tout le projet | 2 à 2,2 s | 2,4 à 2,7 s | 1 à 1,3 s |
| Un agent, 5 changements : médiane pour un changement | 0,15 à 0,18 s | 0,65 à 0,78 s | 0,22 à 0,24 s |
| 8 agents, 24 changements : jusqu'à ce que tout soit sur `main` | 7,9 à 9,8 s | 39,5 à 47,9 s | 3 à 5,2 s |
| 8 agents : push refusés | 86 à 104 | 73 à 78 | 0 |

Quatre mesures pour les copies, trois pour le reste. Rien n'a été perdu.

</details>

:::warning Ces chiffres ne disent pas que scion est plus rapide que ce qu'a Meta
* **Avec 8 agents, la limite vient de git, pas de Sapling.** Un serveur git refuse un push dès que `main` a bougé. Sapling doit recommencer, comme git, et comme chacune de ses commandes prend plus de temps que celles de git, chaque nouvel essai coûte plus cher. Ce dernier point lui est propre : c'est aussi pour ça qu'il est plus lent quand un agent est seul.
* **Chez Meta, Sapling ne travaille pas avec un serveur git.** Il a le sien, Mononoke, et un système de fichiers virtuel, EdenFS, qui ne télécharge un fichier que quand on l'ouvre. C'est ce qui lui permet de tenir avec des dizaines de millions de fichiers et de commits.
* **Nous ne pouvions pas nous comparer à eux.** Leur code est [public](https://github.com/facebook/sapling), mais Meta ne supporte pas leur usage à l'extérieur : on peut seulement les compiler pour expérimenter. Et l'infrastructure qui les fait tourner chez Meta est privée. Nous aurions mesuré notre installation, pas la leur.
* Le projet est petit et sans historique, sur un seul ordinateur. Sapling a été fait pour des projets bien plus gros.
:::

### Le serveur seul

Un petit programme envoie les messages du protocole sans copie de travail, pour charger davantage le serveur. Depuis la version 1.12.0, un projet scion n'a plus de dépôt git sur le serveur. Est-ce que ça coûte quelque chose ?

<ScionBench of="server" />

<details>
<summary>Tous les chiffres</summary>

| | 1.11.4 | 1.12.1 |
|---|---|---|
| Lire tous les fichiers, un client | 8,2 à 9,3 s | 6,6 à 6,8 s |
| Lire tous les fichiers, 8 clients à la fois, médiane pour chacun | 28 à 35 s | 29 à 32 s |
| 50 agents, 400 changements sur `main` | 3,2 à 4,2 s | 2,7 à 3 s |
| 50 agents, chacun sur sa branche, 400 changements | 1,6 à 1,8 s | 1,4 à 1,7 s |
| 50 agents sur `main`, médiane d'un commit | 14 à 18 ms | 14 à 15 ms |
| 50 agents sur `main`, médiane d'un land | 352 à 405 ms | 281 à 307 ms |

</details>

Non : un client seul lit plus vite, et les agents sur `main` envoient un peu plus vite. Avec 8 clients qui lisent tout le projet à la fois, ou une branche par agent, la différence reste dans ce qui varie d'une mesure à l'autre : là, c'est le processeur de cet ordinateur qui limite.

Chaque chiffre est l'intervalle de trois mesures, en alternant les versions, et chaque barre en est le milieu. Après chacune, tous les changements étaient sur `main`, aucun perdu.

### Disque ou stockage objet

Est-ce qu'un stockage objet accélère Gitness ? **Non : il sert à se multiplier horizontalement et à réduire le coût, pas à aller plus vite.** Le même serveur, en version 1.12.1, une fois sur son disque local et une fois avec un bucket de SeaweedFS sur le même ordinateur :

<ScionBench of="storage" />

<details>
<summary>Tous les chiffres</summary>

| | Disque | S3 (SeaweedFS) |
|---|---|---|
| Lire tous les fichiers, un client | 6,6 à 6,8 s | 7,9 à 8,6 s |
| Lire tous les fichiers, 8 clients à la fois, médiane pour chacun | 29 à 32 s | 38 à 52 s |
| 50 agents, 400 changements sur `main` | 2,7 à 3 s | 3,4 à 6,1 s |
| 50 agents, chacun sur sa branche, 400 changements | 1,4 à 1,7 s | 1,6 s |
| Un agent sur `main`, médiane d'un commit | 8,5 à 9 ms | 8,7 à 9,9 ms |
| Un agent sur `main`, médiane d'un land | 6,6 à 7,4 ms | 7,1 à 7,9 ms |
| Un agent, un commit avec un fichier de 1 Mo | 26 à 29 ms | 26 ms |

Trois mesures, deux pour le fichier de 1 Mo.

</details>

* **Lire** tout le projet prend plus de temps depuis le bucket, surtout avec plusieurs clients à la fois.
* **Un agent seul** ne voit presque pas de différence, car ses changements vont dans PostgreSQL et n'attendent pas le bucket.
* **Beaucoup d'agents sur un projet** non plus, quand chacun a sa branche. Sur `main`, deux des trois mesures étaient un peu plus lentes que le disque, et la première deux fois plus lente.
* **Une instance au disque vide** n'a rien à reconstruire : sa première lecture de Linux a pris 10 à 13 s, et la suivante 9 à 10 s.

Un SeaweedFS ou un MinIO **sur la même machine que Gitness n'apporte donc rien** : c'est un programme de plus, qui écrit sur le même disque. Il est utile quand il y a plusieurs machines, et il doit alors être sur les siennes.

#### Avec un bucket plus loin

Un vrai bucket est rarement sur le même ordinateur. Ici, un petit programme retient tout ce qui passe entre Gitness et SeaweedFS, comme le ferait un réseau avec un aller-retour de 10 ms et 1 Gbit/s par connexion. Depuis la version 1.12.5, une instance garde [une copie de ce qu'elle lit](#la-copie-sur-le-disque), et ouvre les fichiers compressés avec moins de travail :

<ScionBench of="far" />

<details>
<summary>Tous les chiffres</summary>

| Lire tous les fichiers, bucket à 10 ms | 1.12.4 | 1.12.5 |
|---|---|---|
| Un client, avec une copie vide | 13,4 à 16 s | 8,6 à 13,1 s |
| Un client, les fois suivantes | 12,8 à 13,9 s | 6,8 à 8,4 s |
| 8 clients à la fois, médiane pour chacun | 42 à 51 s | 30 à 39 s |

| Lire tous les fichiers, packs sur le disque | 1.12.4 | 1.12.5 |
|---|---|---|
| Un client | 6,7 à 7,3 s | 6 à 8,4 s |
| Un client, temps des processeurs | 18,1 à 20 s | 13,3 à 17,7 s |
| 8 clients à la fois, médiane pour chacun | 28 à 43 s | 25 à 30 s |

Deux à cinq mesures, en alternant les versions.

</details>

Une fois la copie faite, un bucket lointain se lit à peu près aussi vite que le disque. C'est alors le processeur qui limite, car il ouvre et vérifie 97 314 fichiers : depuis le disque, un client seul ne voit presque pas de différence avec la 1.12.4.

Tout ceci vient d'un seul ordinateur, et la distance est simulée. Les changements qui vont directement dans un pack attendent toujours le bucket. Le gain de plusieurs machines n'a pas été mesuré.

#### Envoyer les fichiers compressés

Depuis la version 1.12.6, une instance [garde les fichiers compressés comme les clients les prennent](#la-copie-sur-le-disque), et n'ouvre plus les packs à chaque lecture :

<ScionBench of="zstd" />

<details>
<summary>Tous les chiffres</summary>

| Lire tous les fichiers | 1.12.5 | 1.12.6 |
|---|---|---|
| Packs sur le disque, 8 clients à la fois, médiane pour chacun | 20,9 à 23 s | 15,4 à 17,5 s |
| Bucket à 10 ms, 8 clients à la fois, médiane pour chacun | 23,7 à 29,2 s | 15,2 à 15,4 s |
| Packs sur le disque, processeurs du serveur pour une lecture | 11,7 à 12,5 s | 5 à 5,7 s |
| Bucket à 10 ms, processeurs du serveur pour une lecture | 13,2 à 15,5 s | 4,7 à 4,9 s |
| Packs sur le disque, un client, première lecture | 5,6 à 6,3 s | 6,3 à 7,7 s |
| Packs sur le disque, un client, deuxième lecture | 5,6 à 6,1 s | 5,1 à 5,4 s |
| Envoyé à un client | 1 680 Mo | 442 Mo |

Deux à quatre mesures, en alternant les versions. Le projet a été créé avec la version 1.12.1.

</details>

La première lecture coûte un peu plus, car les fichiers sont compressés après elle. Il faut deux ou trois lectures pour que tout y soit. Ensuite, le serveur travaille deux à trois fois moins, et envoie quatre fois moins. Les clients sont sur le même ordinateur et ouvrent eux-mêmes les fichiers : avec leurs propres machines, 8 clients en laisseraient davantage au serveur.

#### Avec le cache de la CLI

Depuis la version 1.12.9, `gitness scion` [ne télécharge les fichiers qu'une fois par machine](#ne-télécharger-les-fichiers-quune-fois). Ici avec les sources de Go (15 575 fichiers), un serveur à 10 ms (simulé), et tout sur le même ordinateur :

<ScionBench of="node" />

<details>
<summary>Tous les chiffres</summary>

| | Envoyé par le serveur | Processeur du serveur | Temps |
|---|---|---|---|
| 1 clone, sans le cache | 45,9 Mo | 0,34 s | 1,1 s |
| 1 clone, le premier avec le cache | 45,9 Mo | 0,34 s | 1,1 s |
| 1 clone, les suivants | moins de 0,1 Mo | 0,01 s au plus | 0,8 s |
| 8 clones à la fois, sans le cache | 366,8 Mo | 3,7 s | 6,2 s |
| 8 clones à la fois, cache vide | 46,2 Mo | 0,55 s | 7,1 s |
| 8 clones à la fois, cache rempli | moins de 0,1 Mo | 0,03 s | 5,6 s |

Deux mesures pour un clone, une seule pour 8 clones.

</details>

Ce sont surtout le serveur et le réseau qui y gagnent : ici, l'essentiel du temps passe à écrire les copies de travail. Quand le cache est vide, 8 clones à la fois sont un peu plus lents, car sept attendent le premier.

### Ce que coûte le stockage

Les prix publics d'AWS à Paris, en décembre 2026 et hors taxes, pour 100 Go de dépôts pendant un mois :

<ScionBench of="cost" />

| | Prix | 100 Go pendant un mois |
|---|---|---|
| Disque d'une seule machine (EBS gp3) | 0,0928 $ par Go | 9,28 $ |
| Disque partagé, pour plusieurs machines (EFS Standard) | 0,33 $ par Go, plus 0,03 $ par Go lu et 0,07 $ par Go écrit | 33 $, plus le trafic |
| Bucket (S3 Standard) | 0,024 $ par Go, 0,0053 $ les 1 000 écritures, 0,42 $ le million de lectures | 2,40 $, plus les requêtes |

Les requêtes pèsent peu : les petits changements attendent dans PostgreSQL et partent ensemble dans un pack, au plus toutes les dix minutes. Même 10 000 écritures par mois font 5 centimes. Seules les lectures de ce qu'une instance n'a ni en mémoire ni [sur son disque](#la-copie-sur-le-disque) vont au bucket.

Les packs sont compressés : les 1,7 Go de Linux prennent 288 Mo.

Ce qui ne change pas : PostgreSQL a les changements dans les deux cas, jusqu'à leur mise en pack. Les autres fournisseurs ont d'autres prix : regardez celui du Go, mais aussi ceux des requêtes et du trafic sortant.

### Et à la taille d'Anthropic ?

[Son article](https://www.anthropic.com/research/redesigning-source-control) donne deux chiffres, pour septembre 2026 : plus de 30 000 changements fusionnés par jour, et environ 25 millions de checkouts, rien que pour sa CI. Voici ce qu'un seul ordinateur, un Apple M1 à 8 cœurs, ferait en une journée :

<ScionNeeds />

* **Les changements** passeraient. 20 agents en ont envoyé 60 en 3 à 3,4 s, soit environ 1,6 million par jour, sur une seule branche. C'est une moyenne : quand tout le monde envoie en même temps, les derniers attendent.
* **Les lectures** non, pas avec un seul ordinateur : 8 clients à la fois ont obtenu 8 copies en 15,4 à 17,5 s, soit environ 42 000 par jour. Il faudrait à peu près 600 ordinateurs comme celui-ci, si PostgreSQL suit, et nous n'avons pas essayé plus de deux instances.
* **Les projets ne sont pas comparables.** Compressé, Linux fait moins de 0,5 Go. La copie de travail d'Anthropic fait plus de 25 Go, et son historique presque 100 Go. Des copies de cette taille demanderaient environ 60 fois plus.

Anthropic n'envoie pas non plus des copies complètes à tout le monde : ses jobs ne prennent que les dossiers utiles, et un cache sur chaque machine et dans chaque région répond à plus de 99 % des demandes. Gitness sait [n'envoyer que certains dossiers](#ne-récupérer-que-certains-dossiers), et a [un cache sur chaque machine](#ne-télécharger-les-fichiers-quune-fois) depuis la version 1.12.9. Les chiffres ci-dessus sont sans lui. S'il répondait à 99 % des lectures, le serveur aurait cent fois moins à envoyer, mais c'est un calcul : cela dépend de la durée de vie des machines, et nous ne l'avons pas mesuré avec beaucoup d'entre elles. Gitness n'a pas de cache pour une région, et rien ici n'a été mesuré avec un historique.

### Ce que ça ne dit pas

* C'est un seul ordinateur, et Linux sans son historique. Anthropic parle d'un historique de 100 Go et de millions de checkouts par jour, sur une base de données distribuée : Gitness n'a pas été mesuré à cette échelle, et ne le prétend pas.
* Les envois sur une même branche passent l'un après l'autre. Plus de serveurs ne rendent pas une seule branche plus rapide.
* Les changements des mêmes lignes restent en conflit, et quelqu'un doit choisir.

## Limites

* La compatibilité est celle avec [CarterT27/scion](https://github.com/CarterT27/scion). Comme Anthropic n'a pas publié son protocole, personne ne peut promettre plus.
* Les noms des branches n'ont que des minuscules, des chiffres, `.`, `_`, `-` et `/`.
* Un changeset ne porte pas la signature d'un commit git. Un projet importé par Gitness garde ses commits signés. Avec `scion-import`, ils ont un autre sha.
* Un fichier ajouté dans un dossier renommé entre-temps reste sous l'ancien nom après le land.
* L'administration du protocole (`scion redact`) n'est pas disponible.

Le serveur a besoin de HTTP/2 jusqu'à l'API : voir [la configuration](./configuration.md#scion).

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

Ce protocole n'est donc pas celui d'Anthropic, qui n'a pas publié le sien. Nous aimerions que les forges s'accordent sur un protocole commun : nous le proposons dans notre [lettre ouverte aux forges open source](/open-letter).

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
  repo[("Dépôt git<br/>disque, ou copie d'un bucket")]
  cli -- "gRPC, HTTP/2, TLS" --> proxy
  rust -- "gRPC, HTTP/2, TLS" --> proxy
  cli -- "REST : merge requests" --> proxy
  web --> proxy
  git -- "clone, fetch" --> proxy
  proxy -- "/scion.v1.*" --> rpc
  proxy -- "/api/v4" --> rest
  proxy --> http
  rpc --> store
  rest --> store
  store -- "ids, changesets, branches" --> db
  store -- "fichiers, commits" --> repo
  http --> repo
```

* Les ids sont des empreintes BLAKE3 du contenu. Le même contenu a le même id partout : un client vérifie ce qu'il reçoit et n'envoie que ce qui manque.
* Chaque changeset est aussi un commit dans le dépôt git du projet. C'est ainsi que les merge requests, la recherche et les pipelines fonctionnent comme d'habitude, et que `git clone` marche toujours.
* Les tables de scion sont à côté de celles de GitLab, qui ne changent pas.

D'une modification jusqu'à `main` :

```mermaid
sequenceDiagram
  autonumber
  participant W as Copie de travail
  participant S as gitness (scion.v1)
  participant D as PostgreSQL + git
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
    a1["gitness-api"] & a2["gitness-api"] --> d1[("PostgreSQL")]
    a1 & a2 --> v[("Dossier des données<br/>partagé par toutes")]
  end
  subgraph s3["En option : un stockage objet"]
    direction TB
    b1["gitness-api<br/>copie, peut être perdue"] & b2["gitness-api<br/>copie, peut être perdue"] --> d2[("PostgreSQL<br/>objets, branches, journal")]
    b1 & b2 --> o[("Bucket S3<br/>packs de git")]
  end
```

Un projet git est toujours sur le disque. Un projet scion y est aussi par défaut, ou bien dans un **stockage objet** que vous choisissez [pour un groupe ou pour un projet](#le-stockage-dans-un-bucket).

Dans un bucket, un dépôt est un journal. Chaque changement y ajoute ses objets et les références qui bougent, dans la même transaction que les tables de scion :

* un petit changement (128 Ko au plus, compressé) n'est écrit que dans PostgreSQL. Il n'attend pas le bucket ;
* un plus gros est d'abord envoyé dans le bucket, sous la forme d'un pack de git ;
* toutes les dix minutes, les longs journaux deviennent un seul pack dans le bucket, et quittent la base.

Chaque instance a un dépôt git sur son propre disque, qui n'est qu'une copie. Avant de lire ou d'écrire, elle prend dans le journal ce qui lui manque. Si la copie est perdue, la requête suivante la reconstruit.

```mermaid
sequenceDiagram
  autonumber
  participant W as Agent
  participant A as Instance A
  participant P as PostgreSQL
  participant S as Bucket S3
  participant B as Instance B
  W->>A: land main
  opt Plus de 128 Ko
    A->>S: pack
  end
  A->>P: version 42 : objets + main, une transaction
  A-->>W: nouveau sommet
  W->>B: lire main
  B->>P: quelque chose après la version 41 ?
  P-->>B: version 42
  B->>S: son pack, s'il en a un
  B-->>W: les fichiers
```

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

* **De git à scion** : `git push` est ensuite refusé, donc les contributeurs poussent avant ce qu'ils ont, puis travaillent avec un client scion. Les scripts et les jobs qui poussent ne marchent plus. Une branche dont scion n'accepte pas le nom, `Feature/A` par exemple, ne peut plus qu'être lue : renommez-la avant. La branche par défaut doit avoir un nom valide.
* **De scion à git** : les clients scion ne marchent plus sur le projet, et leurs copies de travail ne servent plus : les contributeurs envoient avant ce qu'ils ont, puis clonent à nouveau avec git. Un changement qui n'est sur aucune branche reçoit la sienne, `changes/<id>`. L'identité des changements, leurs révisions et l'historique des branches dans scion sont perdus : reconvertir le projet ne les ramène pas.

Si le projet redevient de type scion, `gitness scion` se reconnecte tout seul, mais les changesets ont de nouveaux identifiants. Dans une copie de travail sans modification, repartez de la version actuelle de la branche :

```shell
gitness scion goto main
```

Si elle a des modifications, clonez à nouveau le projet dans un autre dossier, et copiez-y vos fichiers. Un autre client scion a besoin d'un nouveau jeton, avec `gitness scion token`.

Le serveur convertit le dépôt en arrière-plan, ce qui peut prendre plusieurs minutes pour un long historique. Jusqu'à la fin, le dépôt est verrouillé : tout le monde peut le lire, et personne ne peut modifier ses branches ni ses tags. Si la conversion échoue, les paramètres disent pourquoi, et le projet reste comme il était.

Avec l'API : `POST /api/v4/projects/:id/conversion` avec le `repository_type`, puis `GET` sur la même adresse pour la suivre.

### Le stockage dans un bucket

Un propriétaire choisit où sont gardés les dépôts scion, dans *Paramètres > Général > Stockage des dépôts scion*, d'un groupe ou d'un projet. Le choix le plus proche l'emporte : celui du projet, puis de son groupe, puis des groupes au-dessus. Sans aucun, c'est le disque. *Disque de l'instance* sur un projet l'y laisse même si son groupe a un bucket.

Tout stockage qui a une API S3 convient : donnez son adresse, la région, le bucket (qui doit exister), un dossier si vous voulez, et une clé qui peut y lire, écrire et supprimer. Gitness les essaie avant de les enregistrer. La clé secrète est chiffrée, et n'est plus jamais montrée.

Les dépôts existants du groupe se déplacent alors en arrière-plan, avec leurs wikis. Chacun est en lecture seule pendant son propre déplacement. Les nouveaux projets vont directement dans le bucket. Après un transfert vers un autre groupe, les paramètres du projet proposent de le déplacer.

Avec l'API, `GET`, `PUT` et `DELETE` (pour hériter à nouveau) sur `/api/v4/groups/:id/scion_storage` ou `/api/v4/projects/:id/scion_storage` :

```shell
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "endpoint": "https://s3.fr-par.scw.cloud", "region": "fr-par", "bucket": "acme-scion", "access_key": "…", "secret_key": "…"}'
```

:::warning
Avec plusieurs instances qui ne partagent pas de disque, déplacez les dépôts qui sont encore sur un disque **avant** de démarrer la deuxième instance : seule celle qui a le disque peut les déplacer.
:::

### Passer à l'échelle, sans aucun état

La vitesse des agents n'est pas le seul gain. Avec ses projets scion dans un bucket, `gitness-api` est **pour de vrai stateless**, et se multiplie horizontalement comme n'importe quel autre service web :

* démarrez autant d'instances que vous voulez, sur n'importe quelle machine, sans NFS ni autre disque partagé ;
* chacune lit et écrit tous les projets scion. Il n'y a pas d'instance principale, ni de serveur qui possède un dépôt ;
* une instance peut être arrêtée, remplacée ou perdre son disque à tout moment : PostgreSQL et le bucket ont tout.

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

Vous obtenez ces dossiers, et les fichiers placés directement dans les dossiers au-dessus (`README.md`, `web/package.json`), comme avec `git sparse-checkout`. Le reste demeure sur le serveur : il n'est pas téléchargé, et vos changesets n'y touchent pas. Avec les 11 964 fichiers des sources de Go, sur un seul ordinateur :

| | Fichiers | Taille | Temps |
|---|---|---|---|
| Tout le projet | 11 964 | 158 Mo | 3,8 s |
| `--sparse net/http` | 411 | 4,8 Mo | 0,3 s |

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

## Avec git

`git clone` et `git fetch` fonctionnent, donc les pipelines aussi. `git push` est refusé, car git ne connaît pas les changements : son message le dit.

## Benchmark

import ScionBench from '@site/src/components/ScionBench';

Est-ce que ça tient quand beaucoup d'agents envoient sur la même branche ? Nous l'avons mesuré sur un seul ordinateur : Apple M1, des conteneurs avec 8 CPU et 8 Go pour les clients, le serveur et PostgreSQL 13 ensemble. Le projet est le code source de Gitness, 768 fichiers et 11,5 Mo. Ses pipelines sont désactivés.

### Face à git

Le même serveur, un projet git et un projet scion, et les vrais clients : `git` et `gitness scion`. Chaque agent a sa copie, modifie ses propres fichiers, donc sans jamais de conflit, et les envoie sur `main` en même temps que les autres. Quand git refuse un push, l'agent fait `git pull --rebase` et pousse à nouveau.

<ScionBench of="git" />

<details>
<summary>Tous les chiffres</summary>

| Agents × changements | | Jusqu'à ce que tout soit sur `main` | Médiane pour un changement | 95 % des changements sous | Push refusés |
|---|---|---|---|---|---|
| 1 × 10 | git | 1,5 s | 0,13 s | 0,22 s | 0 |
| | scion | 1,2 à 1,3 s | 0,13 à 0,14 s | 0,16 s | 0 |
| 10 × 3 | git | 7,5 à 8,5 s | 1,4 à 1,8 s | 5,2 à 6,4 s | 172 à 201 |
| | **scion** | **1,2 à 1,3 s** | **0,4 s** | **0,6 s** | **0** |
| 20 × 3 | git | 23 à 29 s | 3,7 à 4,4 s | 19 à 22 s | 777 à 790 |
| | **scion** | **2,4 à 2,6 s** | **0,7 à 0,8 s** | **1,2 s** | **0** |

</details>

Un agent seul va aussi vite avec les deux. Ensemble, les agents avec git passent leur temps à recommencer, car un seul push gagne à chaque fois. Avec scion, c'est le serveur qui rebase : chaque changement est envoyé une seule fois.

### Le serveur seul

Un petit programme envoie les messages du protocole sans copie de travail, pour charger davantage le serveur. La version 1.9.5 garde en mémoire les objets qui ne changent pas, lance moins de processus git et ne verrouille que la branche qui bouge, au lieu de tout le projet :

<ScionBench of="server" />

<details>
<summary>Tous les chiffres</summary>

| | 1.9.4 | 1.9.5 |
|---|---|---|
| Lire tous les fichiers, un client | 223 à 231 ms | 54 à 67 ms |
| Lire tous les fichiers, 8 clients à la fois, médiane pour chacun | 512 à 571 ms | 146 à 235 ms |
| 50 agents, 400 changements sur `main` | 6,2 à 6,4 s | 2,8 à 3,8 s |
| 50 agents, chacun sur sa branche, 400 changements | 3,9 à 4,1 s | 1,5 à 1,7 s |
| 50 agents sur `main`, médiane d'un commit | 451 à 452 ms | 14 à 15 ms |
| 50 agents sur `main`, médiane d'un land | 281 à 299 ms | 335 à 362 ms |

</details>

Avec 50 agents sur `main`, un land seul prend un peu plus longtemps : les commits n'attendent presque plus, donc plus de changements sont en même temps dans la file de la branche. Un changement, commit et land ensemble, arrive quand même environ deux fois plus vite.

Chaque chiffre est l'intervalle de deux à quatre mesures, et chaque barre en est le milieu. Après chacune, tous les changements étaient sur `main`, aucun perdu.

### Disque ou stockage objet

Est-ce qu'un stockage objet accélère Gitness ? **Non : il sert à se multiplier horizontalement et à réduire le coût, pas à aller plus vite.** Le même serveur, en version 1.10.0, une fois sur son disque local et une fois avec un bucket de SeaweedFS sur le même ordinateur :

<ScionBench of="storage" />

<details>
<summary>Tous les chiffres</summary>

| | Disque | S3 (SeaweedFS) |
|---|---|---|
| Lire tous les fichiers, un client | 58 à 71 ms | 53 à 81 ms |
| Lire tous les fichiers, 8 clients à la fois, médiane pour chacun | 160 à 216 ms | 152 à 189 ms |
| 50 agents, 400 changements sur `main` | 2,9 à 3,4 s | 4,3 à 4,8 s |
| 50 agents, chacun sur sa branche, 400 changements | 1,5 à 1,8 s | 3,3 à 3,6 s |
| Un agent sur `main`, médiane d'un commit | 7,1 à 7,7 ms | 8,6 à 9,1 ms |
| Un agent sur `main`, médiane d'un land | 6,0 à 6,4 ms | 6,5 à 7,0 ms |
| Un agent, un commit avec un fichier de 1 Mo | 12 à 14 ms | 25 à 26 ms |

Trois mesures, deux pour le fichier de 1 Mo.

</details>

* **Lire** coûte pareil : les fichiers viennent de la copie ou de la mémoire.
* **Un agent seul** ne voit presque pas de différence, car les petits changements n'attendent pas le bucket.
* **Beaucoup d'agents sur un projet** attendent plus, car tous ses changements passent par un seul journal, même sur des branches différentes. Deux projets ne s'attendent pas.
* **Une instance au disque vide** a mis 1,4 s pour sa première lecture d'un dépôt de 15 Mo en un seul pack, et 4,7 s pour un autre avec presque 8 000 changements pas encore regroupés. La lecture suivante a pris 20 à 40 ms.

Un SeaweedFS ou un MinIO **sur la même machine que Gitness n'apporte donc rien** : c'est un programme de plus, qui écrit sur le même disque. Il est utile quand il y a plusieurs machines, et il doit alors être sur les siennes. Nous avons aussi tué une instance au milieu des envois : rien n'a été perdu, et les deux instances avaient les mêmes branches.

Ces chiffres viennent d'un seul ordinateur. Avec un bucket plus loin, les changements de plus de 128 Ko et la première lecture prennent plus de temps. Les deux instances partageaient son processeur : le gain de plusieurs machines n'a donc pas été mesuré.

### Ce que coûte le stockage

Les prix publics d'AWS à Paris, en décembre 2026 et hors taxes, pour 100 Go de dépôts pendant un mois :

<ScionBench of="cost" />

| | Prix | 100 Go pendant un mois |
|---|---|---|
| Disque d'une seule machine (EBS gp3) | 0,0928 $ par Go | 9,28 $ |
| Disque partagé, pour plusieurs machines (EFS Standard) | 0,33 $ par Go, plus 0,03 $ par Go lu et 0,07 $ par Go écrit | 33 $, plus le trafic |
| Bucket (S3 Standard) | 0,024 $ par Go, 0,0053 $ les 1 000 écritures, 0,42 $ le million de lectures | 2,40 $, plus les requêtes |

Les requêtes pèsent peu : un projet qui ne s'arrête jamais envoie environ un pack toutes les dix minutes, donc 4 300 par mois, pour 2 centimes. Les changements de plus de 128 Ko ajoutent une écriture chacun, et chaque nouvelle instance lit une fois chaque dépôt.

Les packs sont aussi plus petits que les fichiers que git écrit un par un : après 26 900 entrées dans son journal, notre dépôt de test prenait 15,8 Mo dans le bucket, et 418 Mo dans le dossier d'une instance, avant tout `git gc`.

Ce qui ne change pas : PostgreSQL a les objets de scion dans les deux cas, et aussi le journal tant qu'il n'est pas regroupé. Chaque instance a besoin d'un petit disque local pour ses copies. Les autres fournisseurs ont d'autres prix : regardez celui du Go, mais aussi ceux des requêtes et du trafic sortant.

### Ce que ça ne dit pas

* C'est un seul ordinateur et un petit dépôt. Anthropic parle d'un historique de 100 Go et de millions de checkouts par jour, sur une base de données distribuée : Gitness n'a pas été mesuré à cette échelle, et ne le prétend pas.
* Les envois sur une même branche passent l'un après l'autre. Plus de serveurs ne rendent pas une seule branche plus rapide. Dans un bucket, c'est le cas de toutes les branches d'un projet.
* Les changements des mêmes lignes restent en conflit, et quelqu'un doit choisir.

## Limites

* La compatibilité est celle avec CarterT27/scion. Comme Anthropic n'a pas publié son protocole, personne ne peut promettre plus.
* Les noms des branches n'ont que des minuscules, des chiffres, `.`, `_`, `-` et `/`.
* Un changeset ne porte pas la signature d'un commit git. Un projet importé par Gitness garde ses commits signés. Avec `scion-import`, ils ont un autre sha.
* Un projet scion ne peut pas être [synchronisé](./synchronize.md) depuis une autre instance.
* L'administration du protocole (`scion redact`) n'est pas disponible.

Le serveur a besoin de HTTP/2 jusqu'à l'API : voir [la configuration](./configuration.md#scion).

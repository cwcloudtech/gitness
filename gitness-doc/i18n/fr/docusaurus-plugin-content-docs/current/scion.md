---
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
  repo[("Dépôt git<br/>du projet")]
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

## Créer le projet

Dans l'interface : *Nouveau projet*, puis *Type de dépôt : Scion*. Ou avec la [ligne de commande](./cli.md) :

```shell
gitness configure      # une fois : l'adresse du serveur et un token d'accès
gitness project create shop --repository-type scion
```

Avec l'API, c'est le `repository_type` optionnel de `POST /api/v4/projects` : `git` (par défaut) ou `scion`. Un projet importé par URL peut être de type scion : il garde ses commits.

### Convertir un projet existant

Un propriétaire du projet change son type, de git à scion ou l'inverse, dans *Paramètres > Général*, sous la visibilité. Les commits gardent leur sha, et les tickets, les merge requests, les commentaires et les pipelines restent. C'est quand même risqué pour les contributeurs : prévenez-les d'abord.

* **De git à scion** : `git push` est ensuite refusé, donc les contributeurs poussent avant ce qu'ils ont, puis travaillent avec un client scion. Les scripts et les jobs qui poussent ne marchent plus. Une branche dont scion n'accepte pas le nom, `Feature/A` par exemple, ne peut plus qu'être lue : renommez-la avant. La branche par défaut doit avoir un nom valide.
* **De scion à git** : les clients scion ne marchent plus sur le projet, et leurs copies de travail ne servent plus : les contributeurs envoient avant ce qu'ils ont, puis clonent à nouveau avec git. Un changement qui n'est sur aucune branche reçoit la sienne, `changes/<id>`. L'identité des changements, leurs révisions et l'historique des branches dans scion sont perdus : reconvertir le projet ne les ramène pas.

Le serveur convertit le dépôt en arrière-plan, ce qui peut prendre plusieurs minutes pour un long historique. Jusqu'à la fin, le dépôt est verrouillé : tout le monde peut le lire, et personne ne peut modifier ses branches ni ses tags. Si la conversion échoue, les paramètres disent pourquoi, et le projet reste comme il était.

Avec l'API : `POST /api/v4/projects/:id/conversion` avec le `repository_type`, puis `GET` sur la même adresse pour la suivre.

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

### Ce que ça ne dit pas

* C'est un seul ordinateur et un petit dépôt. Anthropic parle d'un historique de 100 Go et de millions de checkouts par jour, sur une base de données distribuée : Gitness n'a pas été mesuré à cette échelle, et ne le prétend pas.
* Les envois sur une même branche passent l'un après l'autre. Plus de serveurs ne rendent pas une seule branche plus rapide.
* Un clone prend tous les fichiers de la branche : `gitness scion` n'a pas de checkout partiel.
* Les changements des mêmes lignes restent en conflit, et quelqu'un doit choisir.

## Limites

* La compatibilité est celle avec CarterT27/scion. Comme Anthropic n'a pas publié son protocole, personne ne peut promettre plus.
* Les noms des branches n'ont que des minuscules, des chiffres, `.`, `_`, `-` et `/`.
* Un changeset ne porte pas la signature d'un commit git. Un projet importé par Gitness garde ses commits signés. Avec `scion-import`, ils ont un autre sha.
* Un projet scion ne peut pas être [synchronisé](./synchronize.md) depuis une autre instance.
* L'administration du protocole (`scion redact`) n'est pas disponible.

Le serveur a besoin de HTTP/2 jusqu'à l'API : voir [la configuration](./configuration.md#scion).

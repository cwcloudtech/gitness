---
title: "Tutoriel git : les commandes de tous les jours"
sidebar_label: "Travailler avec git"
description: "Les commandes git de tous les jours, du premier clone à un historique propre : branches, commits, stash, rebase, conflits, merge et retour en arrière."
tags:
  - gitness
  - git
---

# Travailler avec git

Les commandes de tous les jours, du premier clone à un historique propre. Pour les projets de type scion, voir [Travailler avec scion](./scion.md).

Dans cette page, la branche de référence est `main` et `<branche>` est celle de votre travail : le numéro du ticket est un bon nom, par exemple `42-prices`.

## Cloner un dépôt

```shell
git clone https://gitness.example.com/team/shop.git
```

L'adresse est sous le bouton *Code* du projet. En HTTPS, le mot de passe est un [token d'accès](./api.md) avec la portée `write_repository`. En SSH, ajoutez votre clé publique dans *Paramètres utilisateur > Clés SSH*.

## Importer un dépôt

Pour amener un dépôt d'un autre serveur, choisissez *Nouveau projet*, puis *Importer un dépôt par URL*. Ses branches, ses tags et ses commits sont copiés. S'il est privé, mettez les identifiants dans l'adresse : `https://user:token@example.com/group/project.git`.

Le projet est là tout de suite, et la copie continue en arrière-plan : vous pouvez quitter la page. Jusqu'à la fin, le dépôt est verrouillé : personne ne peut pousser, ni modifier un fichier, une branche ou un tag. La page du projet dit quand il est prêt, ou pourquoi l'import a échoué. Le dépôt est alors vide : poussez-y quelque chose, ou supprimez le projet pour réessayer.

```shell
gitness project create mon-projet --group mon-groupe --import-url https://example.com/group/project.git
gitness project import mon-groupe/mon-projet
```

Avec l'API : `import_url` dans `POST /api/v4/projects`, puis `GET /api/v4/projects/:id/import`. Son `import_status` passe de `started` à `finished` ou `failed`. Un script qui pousse après la création doit attendre la fin.

## Forker un projet

Pour modifier un projet où vous ne pouvez pas pousser, choisissez *Forker* sur sa page, ou `gitness project fork groupe/projet`. Vous obtenez une copie complète, du même type (git ou [scion](./scion.md)), avec ses branches et ses tags. Poussez-y vos changements, puis ouvrez une merge request vers l'original.

Comme pour un import, la copie continue en arrière-plan : le fork est là tout de suite, et il est verrouillé jusqu'à la fin. `gitness project import moi/projet` dit où elle en est.

Le fork d'un projet privé reste privé. Son stockage est celui du groupe ou de l'utilisateur qui le reçoit, pas celui de l'original. Les tickets, les merge requests et le wiki ne sont pas copiés.

Pour récupérer dans votre fork les nouveaux commits de l'original :

```shell
git remote add upstream https://gitness.example.com/groupe/projet.git
git fetch upstream
git switch main
git merge upstream/main
git push
```

## Conserver les identifiants

```shell
git config --global credential.helper osxkeychain   # macOS
git config --global credential.helper manager       # Windows
git config --global credential.helper cache         # Linux : en mémoire, pendant 15 minutes
```

`store` existe aussi, mais il écrit le token en clair dans `~/.git-credentials`.

## Créer une branche

Toutes les branches partent d'un `main` à jour :

```shell
git switch main
git pull --rebase origin main
git switch -c <branche>
git push -u origin <branche>
```

La pousser tout de suite permet de la voir dans l'interface. `git switch -c` est le `git checkout -b` des anciennes versions de git.

## Commit et push

Faites-le souvent, sans attendre d'avoir trop de modifications. Un commit reste sur votre ordinateur : c'est le `push` qui l'envoie.

```shell
git status
git add .                              # à la racine du dépôt
git commit -m "#42 Set the price of the apple"
git push origin <branche>
```

`#42` dans le message relie le commit au ticket. La réponse du premier push contient l'adresse qui ouvre la merge request. Avec la [ligne de commande](./cli.md) : `gitness mr create`.

## Mettre sa branche à jour

Quand quelqu'un d'autre y pousse aussi :

```shell
git pull --rebase origin <branche>
```

## Mettre des changements de côté

`stash` garde vos modifications à part sans faire de commit :

```shell
git stash          # les mettre de côté
git stash list
git stash pop      # reprendre les dernières, ou « git stash pop stash@{1} »
git stash clear    # tout oublier
```

## Intégrer main dans sa branche

Faites-le régulièrement, pour que les deux ne s'éloignent pas trop. Mettez d'abord votre branche à jour : sinon les modifications de `main` se retrouvent dans la merge request comme si c'étaient les vôtres.

```shell
git switch main
git pull --rebase origin main
git switch <branche>
git pull --rebase origin <branche>
git merge main
git push origin <branche>
```

En script, `./update-branch.sh <branche> [main]` :

```bash
#!/usr/bin/env bash
set -euo pipefail

branch="${1:?Quelle branche ?}"
reference="${2:-main}"

git switch "$reference"
git pull --rebase origin "$reference"
git switch "$branch"
git pull --rebase origin "$branch"
git merge "$reference"
git push origin "$branch"
```

## Résoudre un conflit

`git pull --rebase` et `git merge` s'arrêtent quand les deux côtés ont modifié les mêmes lignes :

```
CONFLICT (content): Merge conflict in prices.txt
```

Le fichier contient les deux versions :

```
<<<<<<< HEAD
apple 2
=======
apple 1
>>>>>>> 42-prices
```

Gardez la bonne, ou écrivez ce qui réunit les deux, et retirez les trois marqueurs. Un éditeur comme VS Code le fait avec des boutons :

* *Accept Current Change* garde la première version ;
* *Accept Incoming Change* garde la deuxième ;
* *Accept Both Changes* garde les deux, à corriger à la main.

:::warning
Pendant un `merge`, la première version (*current*) est celle de votre branche. Pendant un `rebase`, c'est l'inverse : la première est la branche sur laquelle vous vous déplacez, et la deuxième est votre commit.
:::

Relancez les tests, puis :

```shell
git add prices.txt
git rebase --continue      # ou : git merge --continue
```

Pour abandonner et revenir au point de départ :

```shell
git rebase --abort         # ou : git merge --abort
```

La merge request peut aussi vous éviter ces commandes quand il n'y a pas de conflit : son bouton *Rebase* fait le `git rebase` sur le serveur.

## Merger dans main

La merge request est la voie normale : elle lance le pipeline et garde la relecture. À la main, pour ceux qui ont le droit de pousser sur `main` :

```shell
git switch <branche>
git pull --rebase origin <branche>
git switch main
git pull --rebase origin main
git merge <branche>
git push origin main
git push -d origin <branche>
```

## Renommer une branche

Vous vous êtes trompé de nom ? Pas de panique.

```shell
git branch -m <branche> <nouveau-nom>
git push -u origin <nouveau-nom>
git push -d origin <branche>
```

Une merge request ouverte sur l'ancien nom ne suit pas : ouvrez-en une autre.

## Supprimer une branche

```shell
git branch -d <branche>            # ici
git push -d origin <branche>       # sur le serveur
```

## Revenir à la version du serveur

:::danger
Ce que vous n'avez pas poussé est perdu.
:::

```shell
git fetch origin
git reset --hard origin/<branche>
```

## Nettoyer l'historique

Quelques raisons de réécrire des commits :

* il manque le numéro du ticket dans un message ;
* la relecture a amené beaucoup de petits commits, et l'historique devient difficile à lire ;
* vous voulez un seul commit, facile à reporter sur une autre branche (`git cherry-pick`) ou à annuler (`git revert`).

Le *rebase interactif* sert à ça. Ne l'utilisez que sur des commits qui se suivent, sans merge entre eux, et sur une branche qui n'est pas encore dans `main`. Pour les 4 derniers commits :

```shell
git rebase -i HEAD~4
```

Un éditeur s'ouvre, le plus ancien en premier :

```
pick 1fcb6fb Add the prices
pick 08e84e1 Fix a typo
pick c150dcc Answer the review
pick c1efe02 Answer the review again
```

Remplacez le `pick` du premier par `reword` (`r`), pour réécrire son message, et les autres par `fixup` (`f`), pour les fondre dedans. `squash` (`s`) fait pareil mais garde tous les messages.

```
reword 1fcb6fb Add the prices
fixup 08e84e1 Fix a typo
fixup c150dcc Answer the review
fixup c1efe02 Answer the review again
```

Enregistrez. Un deuxième éditeur s'ouvre pour le message : résumez l'ensemble du travail, avec le numéro du ticket. Puis vérifiez et envoyez :

```shell
git log
git push --force-with-lease origin <branche>
```

`--force-with-lease` refuse d'effacer les commits que quelqu'un d'autre a poussés entre-temps, contrairement à `--force`. La case *Squash commits* de la merge request donne un seul commit sans tout cela.

## S'entraîner

Trois personnes, dans trois terminaux, sur un projet vide `team/training` :

```shell
# Ann : le premier commit
mkdir ann && cd ann && git init -b main
echo "Prices" > README && echo "apple" > prices && git add . && git commit -m "First commit"
git remote add origin https://gitness.example.com/team/training.git
git push -u origin main

# Bob : une branche
git clone https://gitness.example.com/team/training.git bob && cd bob
git switch -c 42-prices
echo "bread" >> prices && git commit -am "#42 Add the bread"
git push -u origin 42-prices

# Carol : la même branche
git clone https://gitness.example.com/team/training.git carol && cd carol
git switch 42-prices
echo "Open every day" >> README && git commit -am "#42 Say when it is open"

# Ann : main avance, sur la ligne après « apple »
echo "cheese" >> prices && git commit -am "Add the cheese" && git push origin main

# Bob : intègre main dans la branche
git switch main && git pull --rebase origin main
git switch 42-prices && git merge main
# CONFLICT (content): Merge conflict in prices
# ... garder « bread » et « cheese » ...
git add prices && git merge --continue && git push origin 42-prices

# Carol : son commit passe au-dessus du travail de Bob, puis part
git pull --rebase origin 42-prices && git push origin 42-prices
```

Ouvrez la merge request de `42-prices` : elle ne montre que « bread » et les jours d'ouverture, pas « cheese ».

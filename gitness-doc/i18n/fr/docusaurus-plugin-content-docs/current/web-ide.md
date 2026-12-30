---
title: Web IDE avec un terminal, dans votre navigateur
sidebar_label: Web IDE
description: "Le Web IDE de Gitness : ouvrez, modifiez et commitez les fichiers d'un projet git ou scion depuis le navigateur, avec une interface proche de VS Code."
tags:
  - gitness
---

# Web IDE

Depuis la version 1.15.0, le Web IDE ouvre tout un projet dans le navigateur, avec une interface proche de VS Code : vous modifiez plusieurs fichiers, puis vous les commitez ensemble. Il marche de la même façon sur un projet git et sur un projet [scion](./scion.md).

C'est une page de Gitness, faite avec Monaco, l'éditeur de VS Code. Il n'y a pas de serveur à installer, ni de code de VS Code lui-même.

![Les changements de deux fichiers dans le Web IDE, avec leur différence](/img/screenshots/fr/web-ide.webp)

## L'ouvrir {#open-it}

- **Web IDE**, sur la page d'un projet, d'un dossier ou d'un fichier.
- **Code > Ouvrir dans le Web IDE**, sur une merge request ouverte : sa branche s'ouvre.
- La touche `.` dans un projet.

Les adresses sont celles de GitLab : `/-/ide/project/<groupe>/<projet>/edit/<branche>/-/<fichier>`.

Il faut le rôle Developer pour modifier les fichiers. Les autres, et tout le monde sur un projet archivé, ne peuvent que les lire.

## Les fichiers {#the-files}

Un clic montre un fichier, un double clic garde son onglet ouvert. L'icône et la coloration viennent du nom du fichier, ou de sa première ligne pour un script sans extension. La barre d'état change le langage quand ce n'est pas le bon.

- **Un clic droit** dans l'explorateur crée, envoie, renomme ou supprime des fichiers et des dossiers.
- **`Ctrl`/`⌘` + `p`** ouvre un fichier par son nom, **`F1`** liste les commandes.
- **La recherche** couvre les fichiers de la branche et ce que vous n'avez pas encore commité.
- **Markdown et SVG** ont un aperçu.
- Un fichier qui n'est pas un texte en UTF-8 peut être renommé, remplacé ou supprimé, mais pas édité.

Ce que vous modifiez est gardé dans votre navigateur, par projet et par branche, jusqu'au commit. Rien n'est envoyé à Gitness avant, donc un autre navigateur ne l'a pas.

## Commiter {#commit}

La troisième vue, ou `Ctrl`/`⌘` + `s`, liste les changements. Un clic sur l'un d'eux montre la différence avec la branche.

1. Indexez des fichiers avec `+` pour ne commiter que ceux-là. Sans fichier indexé, tout est commité.
2. Écrivez le message.
3. Choisissez la branche actuelle ou une nouvelle, qui peut ouvrir sa merge request.

Une branche protégée où vous ne pouvez pas pousser, un tag ou un commit vont toujours sur une nouvelle branche.

Si la branche a avancé depuis que vous l'avez ouverte, sa nouvelle version est d'abord chargée. Quand un fichier que vous avez modifié y a aussi changé, le commit s'arrête et la différence s'ouvre : commitez à nouveau une fois la comparaison faite.

## Terminal {#terminal}

Depuis la version 1.15.1, `Ctrl` + `` ` `` ouvre un terminal sous l'éditeur, tout comme **Vue > Terminal** et son bouton dans la barre d'état.

![Le terminal du Web IDE, avec git et gitness](/img/screenshots/fr/web-ide-terminal.webp)

`+` ouvre d'autres terminaux, chacun dans son onglet avec son dossier, son historique et sa commande. `Ctrl` + `Maj` + `` ` `` le fait au clavier.

Il tourne entièrement dans votre navigateur : il n'y a pas de machine derrière, ni [de compute à payer](#no-cloud-machine). Il travaille sur les fichiers du Web IDE, avec ce que vous n'avez pas encore commité. Le `*` après la branche signale des changements à commiter.

| | |
|---|---|
| Fichiers | `ls`, `cd`, `pwd`, `cat`, `head`, `tail`, `wc`, `find`, `grep` |
| Texte | `sed`, `awk`, `sort`, `uniq`, `xargs`, `echo` |
| Modifications | `touch`, `mkdir`, `cp`, `mv`, `rm`, `sed -i` |
| Git | `git status`, `diff`, `add`, `restore`, `reset`, `rm`, `mv`, `commit`, `log`, `show`, `branch`, `switch`, `checkout`, `pull`, `push`, `tag`, `remote`, `grep` |
| Python | `python`, [avec sa bibliothèque standard](#python) |
| Gitness | `gitness`, la [ligne de commande](./cli.md), sur le projet et la branche ouverts |

`|`, `>`, `>>`, `<`, `&&`, `||`, `;` et les noms avec `*` marchent. `Tab` complète les commandes, les fichiers, les branches et les sous-commandes de `gitness`. Les flèches parcourent l'historique, et `Ctrl` + `c` arrête une commande.

```shell
grep -rl ancienNom src | xargs sed -i 's/ancienNom/nouveauNom/g'
git diff
git switch -c renommage
git commit -am "Renomme ancienNom"
gitness mr create --title "Renomme ancienNom"
```

`git` marche pareil sur un projet scion. Deux choses changent par rapport à celui de votre machine :

- `git commit` envoie tout de suite le commit sur la branche, donc `git push` n'a plus rien à envoyer. Sans fichier indexé, il ne commite rien, sauf avec `-a`.
- `merge`, `rebase`, `stash` et `clone` n'y sont pas. Une merge request fait le merge, et chaque branche garde ses propres changements.

[`gitness tui`](./cli.md#tui) y marche. `gitness configure`, `gitness scion` et `gitness ai` ont besoin d'une machine : ils n'y sont pas non plus.

### Python

Depuis la version 1.15.3, Python 3.14 est dans le terminal, sans rien à installer. C'est le vrai CPython, compilé en WebAssembly par [Pyodide](https://pyodide.org), avec sa bibliothèque standard : `json`, `csv`, `re`, `sqlite3`, `unittest`, `asyncio`…

```shell
python tools/report.py --year 2026
cat data.csv | python -c 'import csv, sys; print(len(list(csv.reader(sys.stdin))))'
python -m unittest
```

`python` seul est interactif : `Ctrl` + `d` ou `exit()` en sort.

Les scripts voient les fichiers du projet, avec ce que vous n'avez pas encore commité. Ce qu'ils écrivent, renomment ou suppriment devient un changement du Web IDE à la fin du script, ou après chaque ligne en mode interactif. Un script arrêté par `Ctrl` + `c` ne change rien.

Il tourne dans votre navigateur, ce qui a ses limites :

- `pip` et les paquets de PyPI n'y sont pas.
- Les scripts n'ont pas de réseau : un script du dépôt ne peut donc pas appeler Gitness avec votre session. Ils n'ont pas non plus votre jeton.
- Il n'y a ni threads ni autres programmes : `subprocess` échoue.
- `input()` ne lit que ce qui vient d'un tube : `echo "texte" | python script.py`.

Pour lancer une application ou tous ses tests, utilisez une [pipeline](./ci-cd.md).

### Son jeton {#its-token}

À chaque ouverture d'un terminal, Gitness crée un jeton d'accès pour `git` et `gitness`, avec vos droits. Il s'appelle `web-ide-` suivi de 6 caractères et il est valable 2 heures. Il est révoqué quand vous fermez l'onglet, le terminal ou la page. Si le terminal reste ouvert plus longtemps, un nouveau le remplace. Le jeton ne va jamais dans les fichiers ni dans l'historique du terminal.

### Pas de machine dans le cloud {#no-cloud-machine}

Avec ses fichiers, ses commandes shell, git, Python et `gitness`, ce terminal est comme un système d'exploitation complet que votre navigateur charge en WebAssembly. Il n'y a pas de machine virtuelle : chaque outil est fait pour le navigateur, et `git` passe par l'API de Gitness.

Avec la plupart des forges, taper une commande `git` dans le navigateur demande une machine dans le cloud. Le Web IDE de GitLab n'a un terminal qu'avec un [workspace](https://docs.gitlab.com/user/workspace/), dans un cluster Kubernetes que vous fournissez. L'éditeur web de GitHub [n'a pas de terminal](https://docs.github.com/en/codespaces/the-githubdev-web-based-editor), et Codespaces loue une machine virtuelle.

Pour nous, un web IDE n'a pas à devenir un environnement cloud. Il doit tourner sur votre ordinateur, juste dans un navigateur, avec le moins possible à installer. Pour ce qui demande une vraie machine, comme une compilation ou toute une suite de tests, il y a les [pipelines](./ci-cd.md).

### Ce qu'il télécharge {#what-it-downloads}

`python` (6,3 Mo), `gitness` (5 Mo) et `awk` (1,4 Mo) sont compilés en WebAssembly. Le navigateur ne télécharge chacun qu'à sa première utilisation, jamais à l'ouverture d'une page de Gitness.

Si vous servez l'interface avec votre propre proxy et une `Content-Security-Policy`, autorisez `'wasm-unsafe-eval'` dans `script-src` pour `/assets/cli.worker-*.js` et `/assets/python.worker-*.js`. L'image de Gitness le fait déjà, pour ces seuls fichiers.

## Raccourcis clavier {#keyboard-shortcuts}

| | |
|---|---|
| `Ctrl`/`⌘` + `p` | Aller à un fichier |
| `F1` ou `Ctrl`/`⌘` + `Maj` + `p` | Les commandes |
| `Ctrl`/`⌘` + `s` | Commiter |
| `Ctrl`/`⌘` + `Maj` + `e`, `f`, `g` | Fichiers, recherche, changements |
| `Ctrl`/`⌘` + `b` | Barre latérale |
| `Ctrl` + `` ` `` ou `Ctrl`/`⌘` + `j` | Terminal |
| `Ctrl` + `Maj` + `` ` `` ou `Alt` + `t` | Nouveau terminal |
| `Ctrl`/`⌘` + `Maj` + `v` | Aperçu |
| `Alt` + `n`, `w`, `z` | Nouveau fichier, fermer l'onglet, retour à la ligne |
| `Alt` + `PageUp`, `PageDown` | Onglet précédent, onglet suivant |

Les autres sont dans les menus. Les touches que le navigateur garde pour lui, comme `Ctrl` + `n` et `Ctrl` + `w`, passent par `Alt`.

## Pas disponible {#not-available}

Il n'y a ni extension, ni débogueur, ni complétion qui connaît tout le projet. Le terminal n'a pas d'autres programmes que ceux ci-dessus : rien ne compile ni ne lance votre projet. Pour cela, [clonez le projet](./git.md).

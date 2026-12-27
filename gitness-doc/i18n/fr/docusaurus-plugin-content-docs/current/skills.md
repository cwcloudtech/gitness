---
title: "Skills pour les agents de code IA"
sidebar_label: "Skills des agents IA"
description: "Écrivez une fois comment votre équipe travaille dans un fichier SKILL.md, et partagez-le avec les projets d'un groupe : les agents de code IA le trouvent."
tags:
  - gitness
  - AI
  - skills
---

# Skills des agents IA

Un skill est un fichier Markdown qui apprend une tâche aux agents IA : relire le code à votre façon, préparer une release, écrire une migration. L'agent voit son nom et sa description, et lit le reste quand la tâche se présente. Le format est celui d'[Agent Skills](https://agentskills.io).

Dans Gitness, les skills d'un projet sont des **fichiers de son dépôt**. Ils se relisent dans une merge request, suivent les branches, et sont là pour n'importe quel agent qui ouvre un clone, avec ou sans Gitness.

## Dans un projet

*Code > Skills IA* les liste. Un développeur en écrit un avec un éditeur de texte enrichi, ou en Markdown, et l'enregistre sur la branche de son choix.

Chaque modification est un commit, qui tient aussi les liens à jour :

| Fichier | Contenu |
|---|---|
| `.agents/skills/<nom>/SKILL.md` | Le skill, une seule fois |
| `.claude/skills/<nom>/SKILL.md` | Un lien vers lui |
| `AGENTS.md` | La liste des skills |
| `AGENT.md`, `CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md` | Un lien vers `AGENTS.md` |

Les fichiers manquants sont créés. Dans un fichier que vous avez déjà, Gitness n'écrit qu'entre ses deux commentaires `gitness:skills`. Il ne touche pas à un fichier qui mentionne déjà `AGENTS.md`.

## Dans un groupe

*Code > Skills IA* d'un groupe est pour ses mainteneurs. Ces skills sont dans la base de données, et Gitness les écrit dans le dépôt de **chaque nouveau projet** du groupe et de ses sous-groupes, avec tous les fichiers ci-dessus. Quand deux groupes ont un skill du même nom, le plus proche du projet l'emporte.

- Un projet vide, sans README, ne reçoit rien : vous allez peut-être y pousser un dépôt existant. Commencez-le avec un README, ou utilisez *Mettre à jour les skills* ensuite.
- Les projets déjà là reçoivent une modification avec *Mettre à jour les skills*, ou avec `gitness skill sync`. Rien ne change dans votre dos.

## Depuis d'autres dépôts

Les skills peuvent aussi venir d'autres dépôts, ou d'un site qui en publie. Ils sont listés dans `pollen.yaml`, à la racine du dépôt, au format (version 2) de [pollen](https://github.com/groupbees/pollen), un outil open source qui installe des skills en ligne de commande. Un `pollen.yml` marche aussi.

```yaml
version: 2
repos:
  - repo: https://git.example.com/platform/skills.git
    revision: v1.2.0
    skills:
      - path: skills        # chaque répertoire qui a un SKILL.md
        exclude: ^draft-
  - repo: local             # les skills de ce dépôt, ailleurs que dans .agents/skills
    skills:
      - path: tools/skills
discovery:
  - url: https://skills.example.com
    skills:
      - name: incident-report
```

- `repos` prend une branche, un tag ou un commit dans `revision`. Un dépôt du même Gitness est lu avec vos droits, même s'il est privé. Un autre doit être public.
- `discovery` lit `/.well-known/agent-skills/index.json` ([la proposition](https://github.com/cloudflare/agent-skills-discovery-rfc)), et refuse un fichier dont l'empreinte n'est pas celle annoncée.
- `clients` choisit entre `claude-code`, `opencode` et `all`.

Donnez aussi un `pollen.yaml` à un groupe : ses nouveaux projets démarrent avec lui, et avec ses skills déjà installés.

*Mettre à jour les skills* prend la dernière version de chaque source. Un skill que vous avez écrit ou modifié dans le projet est conservé, et un skill qui a quitté sa source est retiré. `.gitness/skills.lock` dit d'où vient chacun.

Deux choses diffèrent de pollen : les entrées `agents` sont lues mais pas installées, et chaque outil a son propre registre de ce qu'il a installé. Pour lancer pollen dans un dépôt où Gitness a déjà installé les skills, utilisez son option `--force`.

Une mise à jour installe au plus 100 skills, depuis 20 sources, de 10 Mo et 200 fichiers chacun. Un skill dit à un agent quoi faire : lisez ceux des autres avant de les installer, comme pour une dépendance.

## Avec l'assistant

L'[assistant](./ai.md) voit les skills du projet dont vous parlez et les suit. Avec un [code harness](./ai.md#lassistant-de-code), un agent de code les suit sur le dépôt, avec ceux des autres sources. Il peut aussi en écrire un pour vous : « fais un skill de la façon dont on a fait les trois dernières releases ». Le serveur MCP les donne à votre propre client, avec l'outil `gitness_skill`.

## En ligne de commande et par l'API

```shell
gitness skill ls
gitness skill create --name release --description "Prepare a release" --content "$(cat release.md)"
gitness skill sync --branch skills/update          # puis ouvrez une merge request
gitness skill group create -g platform --content "$(cat SKILL.md)"
gitness skill group configure -g platform --content "$(cat pollen.yaml)"
```

Les routes sont dans la [documentation de l'API](./api.md) : `/v1/projects/:id/skills`, `/v1/projects/:id/skills-sync`, `/v1/groups/:id/skills` et `/v1/groups/:id/skills-config`. `POST /api/v4/projects` prend `skills` pour les demander, ou s'en passer.

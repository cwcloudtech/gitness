---
title: "Pipelines CI/CD avec votre .gitlab-ci.yml"
sidebar_label: "CI/CD"
description: "Votre .gitlab-ci.yml existant marche tel quel sur Gitness : mêmes mots-clés, mêmes variables dans les jobs, mêmes runners que GitLab CI. Ce qui est géré, et comment."
tags:
  - gitness
  - CI/CD
---

# CI/CD

Les pipelines s'écrivent comme ceux de GitLab CI : mêmes mots-clés, mêmes variables dans les jobs, mêmes runners. Un `.gitlab-ci.yml` existant marche tel quel.

## Le fichier de configuration

Gitness prend le premier qui existe :

1. le fichier choisi dans *Paramètres > CI/CD > Pipelines généraux* : un chemin du projet (`ci/main.yml`), d'un autre projet (`ci.yml@groupe/projet`, ou `ci.yml@groupe/projet:branche`), ou une adresse ;
2. `.gitness-ci.yml` ;
3. `.gitlab-ci.yml` ;
4. Auto DevOps, quand il est activé.

Un `.gitness-ci.yml` à côté du `.gitlab-ci.yml` permet d'essayer Gitness sans toucher aux pipelines de GitLab.

```yaml
stages: [build, test, deploy]

build:
  stage: build
  image: golang:1.26
  script: go build -o app .
  artifacts:
    paths: [app]
    expire_in: 1 week

test:
  stage: test
  image: golang:1.26
  script: go test ./...

deploy:
  stage: deploy
  script: ./deploy.sh
  environment:
    name: production
    url: https://app.example.com
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
```

L'*Éditeur de pipeline* vérifie un fichier avant de le commiter. `POST /projects/:id/ci/lint` le fait par l'API.

## Ce qui marche

- `rules`, `only`/`except`, `workflow`, `needs`, `parallel` et `matrix`, `extends`, `!reference`, `default`, `retry`, `when`, `allow_failure`, `timeout`, `interruptible`, `resource_group`, `coverage`, `release`
- `include` de fichiers, d'autres projets, d'adresses et des modèles de GitLab, avec `inputs`
- `trigger` : pipelines enfants et pipelines d'autres projets, avec `strategy: depend`
- artefacts, rapports `dotenv` et JUnit, caches
- environnements, `on_stop`, `auto_stop_in`, déploiements
- `id_tokens`, pour se connecter à un cloud sans secret
- planifications, jetons de déclenchement, variables protégées, masquées et de type fichier, par environnement ; une variable cachée se renomme sans ressaisir sa valeur
- pipelines de merge requests, et fusion quand le pipeline réussit
- un nouveau commit annule les pipelines plus anciens de la branche, sauf si le projet le désactive : `interruptible` et `workflow:auto_cancel` décident pour les jobs déjà commencés
- les jobs de `parallel` et `matrix` forment une seule ligne du graphe, qui se déplie au clic

## Déployer en GitOps {#deploy-with-gitops}

Quand une pipeline est toute verte, une [bump rule](./bump-rules.md) écrit la version dans le dépôt du déploiement, sans aucun job.

## Copier le dépôt ailleurs {#mirror-the-repository}

Quand une pipeline d'une branche protégée est toute verte, une [mirror rule](./mirror-rules.md) pousse son commit vers un autre serveur, comme GitHub, sans job non plus. Un projet sans CI/CD est copié à chaque push.

## Les secrets dans Vault ou OpenBao {#secrets-in-vault-or-openbao}

Une variable CI/CD peut être [un chemin dans HashiCorp Vault ou OpenBao](./vault.md) : les jobs des branches et des tags protégés reçoivent le secret.

## Laisser une IA corriger les échecs {#ai-pipeline-fix}

Quand un pipeline échoue, [AI pipeline fix](./ai.md#ai-pipeline-fix) confie ses logs à un agent de code, qui ouvre une merge request ou répare la machine.

## Publier un site {#pages}

Un job nommé `pages` publie le dossier `public` de ses artefacts : voir [Pages](./pages.md).

## Auto DevOps

Un projet sans fichier de configuration utilise le modèle Auto DevOps de GitLab, si Auto DevOps est activé dans le projet, son groupe ou l'instance. Ses jobs poussent des images : il leur faut un registre de conteneurs. Avec [celui de Gitness](./registry.md), il n'y a rien à configurer. Pour un autre, donnez son adresse dans `GITNESS_REGISTRY`, et les variables `CI_REGISTRY_USER` et `CI_REGISTRY_PASSWORD`.

## Faire confiance aux id_tokens

Le cloud qui reçoit un `id_token` le vérifie avec les clés publiques de Gitness :

| | |
|---|---|
| Émetteur | `GITNESS_EXTERNAL_URL` |
| Configuration | `<GITNESS_EXTERNAL_URL>/.well-known/openid-configuration` |
| Clés | `<GITNESS_EXTERNAL_URL>/oauth/discovery/keys` |

Après une migration, la clé de signature est celle de GitLab : les liens de confiance existants continuent de marcher.

## Ce qui ne marche pas

Voir [les différences avec GitLab](./differences-with-gitlab.md#cicd).

---
tags:
  - gitness
---

# Gitness

Gitness est une réécriture open source et plus légère de GitLab Community Edition, en Go et React. Il fonctionne sur la base PostgreSQL et les fichiers de GitLab, avec la même API, la même CI/CD et les mêmes runners : il peut prendre la place d'un GitLab existant, à la même adresse.

L'API, git en HTTP et SSH et les tâches de fond sont un seul programme Go, sans Redis et sans autre service que PostgreSQL.

## Instance de CWCloud

[gitness.cwcloud.tech](https://gitness.cwcloud.tech/explore) est l'instance de CWCloud. Ses projets publics se consultent sans compte, à commencer par [celui de Gitness](https://gitness.cwcloud.tech/oss/gitness) : son code, ses tickets et ses pipelines.

## Installer et exploiter

* [Installation](./installation.md) : Docker Compose ou Kubernetes
* [Migrer un GitLab Omnibus vers Gitness](./migrate-from-gitlab.md)
* [Configuration](./configuration.md) : toutes les variables d'environnement
* [Connexion : MFA, Google, GitHub, Keycloak](./sign-in.md)
* [E-mails : CWCloud, Brevo, SendGrid, SMTP](./emails.md)
* [Lancer plusieurs instances de l'API](./scaling.md)
* [Métriques, logs, traces et Discord](./observability.md)
* [Audit trail et adresses IP](./audit.md)

## Utiliser

* [CI/CD](./ci-cd.md) : `.gitness-ci.yml` ou `.gitlab-ci.yml`, Auto DevOps
* [Runners](./runners.md) : docker, shell, Kubernetes et les autres
* [Ligne de commande](./cli.md)
* [API et webhooks](./api.md)
* [Assistant IA et serveur MCP](./ai.md)
* [Recherche et raccourcis clavier](./shortcuts.md)

## Connaître ses limites

* [Différences avec GitLab](./differences-with-gitlab.md)

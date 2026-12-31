---
title: "Documentation de Gitness, le GitLab plus léger"
sidebar_label: "Gitness"
description: "Installer, configurer et utiliser Gitness, une version open source et plus légère de GitLab CE en Go et React : même base, même API, même CI/CD, mêmes runners."
tags:
  - gitness
---

# Gitness

Gitness est une réécriture open source et plus légère de GitLab Community Edition, en Go et React. Il fonctionne sur la base PostgreSQL et les fichiers de GitLab, avec la même API, la même CI/CD et les mêmes runners : il peut prendre la place d'un GitLab existant, à la même adresse.

L'API, git en HTTP et SSH et les tâches de fond sont un seul programme Go, sans Redis et sans autre service que PostgreSQL.

## Dépôt de Gitness

[gitness.cwcloud.tech/oss/gitness](https://gitness.cwcloud.tech/oss/gitness) : le code, les tickets et les pipelines de Gitness, hébergés sur Gitness. Ils se consultent sans compte.

## Installer et exploiter

* [Installation](./installation.md) : Docker Compose, Kubernetes, ou [une instance sur CWCloud](./installation.md#sur-cwcloud)
* [Migrer un GitLab Omnibus vers Gitness](./migrate-from-gitlab.md)
* [Configuration](./configuration.md) : toutes les variables d'environnement
* [Connexion : MFA, Google, GitHub, Keycloak, SAML](./sign-in.md)
* [Fournisseur d'identité](./identity-provider.md) : se connecter à vos autres outils avec Gitness, en OpenID Connect, OAuth2 ou SAML
* [E-mails : CWCloud, Brevo, SendGrid, SMTP](./emails.md)
* [Apparence : thème par défaut, logos et CSS](./appearance.md)
* [Lancer plusieurs instances de l'API](./scaling.md)
* [Métriques, logs, traces et messageries](./observability.md)
* [Audit trail et adresses IP](./audit.md)
* [Sauvegarder et restaurer](./backup.md)

## Utiliser

* [Epics et feuille de route](./epics.md) : les tickets de plusieurs projets dans un même objectif, dans le temps
* [CI/CD](./ci-cd.md) : `.gitness-ci.yml` ou `.gitlab-ci.yml`, Auto DevOps
* [Pages](./pages.md) : les sites que les jobs publient, dans un bucket
* [Runners](./runners.md) : docker, shell, Kubernetes et les autres
* [Ligne de commande](./cli.md)
* [API et webhooks](./api.md)
* [RESTful API](./rest-api.mdx)
* [Assistant IA et serveur MCP](./ai.md)
* [Skills des agents IA](./skills.md)
* [Recherche et raccourcis clavier](./shortcuts.md)
* [Web IDE](./web-ide.md)

## Tutoriels

* [Passer de gitlab.com à Gitness](./move-from-gitlab-com.md) : vos groupes, vos variables CI/CD et vos propres runners, sur votre serveur
* [Travailler avec git](./git.md)
* [Travailler avec scion](./scion.md) : l'autre type de dépôt, et son protocole
* [GitOps bump rules](./bump-rules.md) : la version d'un projet, écrite dans le dépôt de son déploiement
* [Mirror rules](./mirror-rules.md) : les branches protégées d'un projet, poussées vers GitHub ou ailleurs
* [Secrets dans Vault](./vault.md) : les secrets CI/CD, lus dans HashiCorp Vault ou OpenBao

## Connaître ses limites

* [Différences avec GitLab](./differences-with-gitlab.md)
* [Benchmark](./benchmark.mdx)

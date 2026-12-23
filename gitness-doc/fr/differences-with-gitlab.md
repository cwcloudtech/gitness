---
tags:
  - gitness
  - GitLab
---

# Différences avec GitLab

Gitness connaît la base de données de GitLab Community Edition **19.8**. Ce qu'il ne fait pas encore reste dans la base et sur le disque : rien n'est supprimé.

## Pas disponible

| | |
|---|---|
| Registre de conteneurs | Utilisez-en un autre, et donnez son adresse dans `GITNESS_REGISTRY` |
| Registre de paquets (npm, Maven, Docker…) | |
| GitLab Pages | |
| Stockage objet | Les fichiers sont sur le disque. Le cache du runner aussi |
| SAML, LDAP, clés WebAuthn | [Google, GitHub, Keycloak ou n'importe quel serveur OpenID Connect](./sign-in.md) |
| « Se connecter avec GitLab » pour d'autres applications (fournisseur OAuth) | Les `id_tokens` des jobs marchent |
| API GraphQL | |
| États Terraform, agents Kubernetes, feature flags, suivi d'erreurs | |
| Service desk, e-mails entrants | |
| Import de projets depuis d'autres forges | |
| Verrous de fichiers de Git LFS | LFS lui-même marche |
| Fonctions des éditions payantes (epics, règles d'approbation, tableaux de bord de sécurité…) | |
| Duo et les autres fonctions d'IA | Gitness a [son propre assistant](./ai.md) |

## Différent

- **E-mails** : Gitness n'en envoie aucun, pas même pour réinitialiser un mot de passe : un administrateur s'en charge. Les utilisateurs trouvent ce qui les concerne dans leur liste de tâches, et les webhooks et Discord disent le reste.
- **Langues** : l'interface est en anglais, français, espagnol, italien, allemand, arabe, mandarin et russe. Elle suit le navigateur tant que l'utilisateur n'en choisit pas une.
- **Thèmes** : les modes, les six thèmes et les sept colorations du code sont ceux de GitLab, et les utilisateurs gardent ceux qu'ils avaient. Le thème donne aussi sa couleur aux boutons, orange par défaut. Les couleurs des diffs et la largeur des pages ne se règlent pas.
- **Les jetons d'accès** peuvent vivre sans date d'expiration.
- **Les tâches de fond** sont dans PostgreSQL. Il n'y a ni Redis, ni Sidekiq, ni Gitaly.
- **La configuration** est dans des variables d'environnement. Les réglages de `/etc/gitlab/gitlab.rb` ne sont pas lus, ceux de l'administration le sont.

## CI/CD

- `run` (steps) et `secrets` (coffres-forts) rendent la configuration invalide, comme un mot-clé inconnu.
- Un job `pages` s'exécute, mais rien ne publie son site.
- `include: component` trouve les composants de la même instance. Il n'y a pas de catalogue.
- Il n'y a ni terminal web dans les jobs, ni merge trains.

## PostgreSQL

| Version | |
|---|---|
| 17 | Celle du fichier Compose |
| 13 à 16 | Marche |
| 12 et avant | Ne peut pas marcher : le schéma de GitLab demande la version 13 |

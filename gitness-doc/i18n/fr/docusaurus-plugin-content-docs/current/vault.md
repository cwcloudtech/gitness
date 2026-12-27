---
title: "Tutoriel : les secrets CI/CD dans Vault ou OpenBao"
sidebar_label: "Secrets dans Vault"
description: "Connecter Gitness à HashiCorp Vault ou OpenBao : les variables CI/CD contiennent un chemin, et les jobs des branches protégées reçoivent le secret."
tags:
  - gitness
  - CI/CD
  - Vault
  - OpenBao
---

# Les secrets dans Vault ou OpenBao

Vos secrets sont déjà dans [HashiCorp Vault](https://www.vaultproject.io) ou dans [OpenBao](https://openbao.org). Plutôt que de les copier dans les variables CI/CD, écrivez où ils sont : Gitness les lit au démarrage d'un job. Un secret qui change dans Vault est à jour dès le job suivant.

C'est l'équivalent de ce lookup d'Ansible, sans jeton dans les jobs :

```yaml
"{{ lookup('hashi_vault', 'secret=/secrets/team/shop:access_key token=... url=...') }}"
```

## 1. Connecter Vault {#1-connect-vault}

Un administrateur le fait une seule fois pour toute l'instance : *Administration > Vault > Configurer*.

| Champ | Exemple | |
|---|---|---|
| Adresse | `https://vault.example.com` | C'est l'API de Gitness qui doit la joindre, pas les runners |
| Root token | | Il est chiffré dans la base, et n'est plus jamais affiché |
| Accepter un certificat qui ne peut pas être vérifié | | Pour un certificat que vous avez signé vous-même |
| Laisser les mainteneurs l'utiliser dans leurs variables | | Voir ci-dessous |

L'adresse et le jeton sont essayés avant d'être enregistrés. *Tester* les essaie à nouveau.

:::warning
Un root token lit **tout** dans Vault, pour tous les projets. Seuls les administrateurs choisissent donc les variables qui lisent Vault. Les mainteneurs du projet ou du groupe peuvent ensuite changer le chemin d'une telle variable : n'en ajoutez que là où vous leur confiez tous les secrets. Avec *Laisser les mainteneurs l'utiliser dans leurs variables*, tout mainteneur peut en ajouter, même dans un projet à lui. Tout autre jeton marche aussi, par exemple un jeton dont la policy ne lit que `secrets/*` : c'est plus sûr.
:::

Gitness ne renouvelle pas le jeton : choisissez-en un qui n'expire pas, ou changez-le à temps.

## 2. Écrire un chemin dans une variable {#2-write-a-path-in-a-variable}

Créez une variable CI/CD dans un projet, dans un groupe ou dans l'instance, et choisissez la source **Chemin dans Vault** :

```text
/secrets/team/shop:access_key
```

C'est le chemin du secret depuis la racine, avec un `/` au début, puis deux-points et le nom de l'entrée. Ici, l'entrée `access_key` du secret `secrets/team/shop`.

- **Elle est toujours protégée** : seuls les jobs des branches protégées et des tags protégés la reçoivent. Dans les autres, elle n'existe pas.
- **Elle est toujours masquée et cachée** : le secret est masqué dans les logs, et jamais affiché dans Gitness. Le chemin, lui, n'est pas un secret : les paramètres du projet ou du groupe l'affichent toujours, et ceux qui gèrent les variables peuvent le changer.
- Les `$` d'un secret ne sont pas remplacés.
- Le type *Fichier* et les environnements marchent comme pour les autres variables.
- Une entrée qui n'est pas un texte, comme une liste, est donnée en JSON.

Les deux versions du moteur KV marchent. Avec la version 2, écrivez le chemin avec ou sans `data/` : `/secrets/team/shop:access_key` ou `/secrets/data/team/shop:access_key`. Le job reçoit la dernière version du secret.

## 3. L'utiliser {#3-use-it}

```yaml
deploy:
  script:
    - ./deploy.sh "$ACCESS_KEY"
  rules:
    - if: $CI_COMMIT_REF_PROTECTED == "true"
```

Gitness lit le secret quand un runner prend le job, une fois par chemin, et ne le donne qu'à ce runner. Il n'est jamais écrit dans la base.

La pipeline est créée avant : dans `rules`, dans le nom d'un environnement ou d'un resource group, la variable vaut le **chemin**, pas le secret.

Les [bump rules](./bump-rules.md) et les [mirror rules](./mirror-rules.md) peuvent aussi utiliser une telle variable pour leurs identifiants. Le secret doit être de la forme `USERNAME:PASSWORD`.

## Parcourir et modifier les secrets {#browse-and-change-the-secrets}

*Administration > Vault* montre aussi les secrets des moteurs KV, **uniquement aux administrateurs**. Les mainteneurs n'y ont jamais accès, même quand ils peuvent utiliser Vault dans leurs variables.

![Les dossiers et les secrets de Vault, dans l'administration](/img/screenshots/fr/vault-folder.webp)

- Ouvrez les dossiers jusqu'à un secret. Ses valeurs sont masquées jusqu'à ce que vous choisissiez *Afficher les valeurs*.
- Ajoutez, modifiez ou supprimez une entrée : les autres restent telles quelles. Avec la version 2 du moteur KV, chaque changement crée une nouvelle version, et Gitness refuse d'écraser un changement fait entre-temps par quelqu'un d'autre.
- *Nouveau secret* crée aussi les dossiers de son chemin.
- *Supprimer le secret* le supprime avec **toutes ses versions**. C'est irréversible.
- Le bouton à côté d'une clé, et *Copier le chemin* après *Supprimer*, copient le chemin complet de l'entrée, comme `/secrets/team/shop:access_key`, prêt pour une variable CI/CD.

![Les entrées d'un secret, avec leurs valeurs](/img/screenshots/fr/vault-secret.webp)

Ce que vous pouvez faire dépend du jeton : avec un jeton qui ne fait que lire, les changements sont refusés. Le [journal d'audit](./audit.md) garde qui a ouvert, modifié ou supprimé quel secret, et jamais ses valeurs.

## Partager un secret à usage unique {#share-a-one-time-secret}

Pour donner un mot de passe à quelqu'un, ne l'envoyez pas dans une messagerie : envoyez un jeton qui le lit **une seule fois**, pendant une durée limitée. C'est le [response wrapping](https://developer.hashicorp.com/vault/docs/concepts/response-wrapping) de Vault.

1. Dans un secret, *Wrap* partage les entrées que vous choisissez. *Secret à usage unique*, en haut, partage n'importe quel texte sans le stocker dans les moteurs KV.
2. Choisissez quand il expire, de 15 minutes à 30 jours.

   ![Wrap : les entrées à partager, et leur expiration](/img/screenshots/fr/vault-wrap.webp)

3. Envoyez le jeton. Il n'est affiché qu'une fois.

   ![Le jeton du secret à usage unique, et la commande qui le lit](/img/screenshots/fr/vault-token.webp)

Le destinataire le lit avec *Unwrap*, s'il est administrateur de Gitness, ou avec la ligne de commande de Vault, sans aucun compte :

```shell
VAULT_ADDR=https://vault.example.com vault unwrap hvs.CAES...
```

Avec OpenBao, c'est `bao unwrap` et `BAO_ADDR`. Il doit pouvoir joindre l'adresse de Vault.

Dans Gitness, *Unwrap* demande le jeton, puis affiche le secret :

![Unwrap : le jeton à donner](/img/screenshots/fr/vault-unwrap.webp)

![Le secret, une fois ouvert](/img/screenshots/fr/vault-unwrapped.webp)

Ensuite, le jeton ne sert plus à rien. S'il est refusé dès la première fois, quelqu'un d'autre a déjà lu le secret : changez-le.

C'est une copie : modifier ou supprimer le secret ensuite ne change pas ce qui a été partagé.

## Déconnecter Vault {#disconnect-vault}

*Administration > Vault > Retirer* oublie l'adresse et le jeton, et **supprime toutes les variables qui lisent Vault**, dans tous les projets, les groupes et l'instance. La fenêtre dit combien. C'est irréversible, et les jobs qui en ont besoin échoueront.

Pour passer à un autre serveur, changez plutôt l'adresse : les variables restent.

## Avec l'API ou en ligne de commande {#with-the-api-or-on-the-command-line}

```shell
gitness admin vault set --url https://vault.example.com --token ...
gitness admin vault test
gitness variable create --key ACCESS_KEY --value /secrets/team/shop:access_key --vault
```

Les administrateurs peuvent aussi parcourir les secrets et les partager :

```shell
gitness admin vault secret list /secrets/team/
gitness admin vault secret get /secrets/team/shop
gitness admin vault secret set /secrets/team/shop access_key=... certificate=@cert.pem
gitness admin vault secret wrap /secrets/team/shop --keys access_key --ttl 1h
gitness admin vault secret unwrap hvs.CAES...
```

Les commandes qui affichent ou envoient une valeur ne sont pas données aux agents IA par le serveur MCP de la ligne de commande.

Dans l'[API](./api.md), c'est le paramètre `vault=true` des variables CI/CD, et les routes sous `/v1/admin/vault`. L'assistant IA n'y a pas accès.

## En cas d'échec {#when-it-fails}

Le job échoue tout de suite, et son log dit pourquoi.

| Message | Que faire |
|---|---|
| Vault can't be reached | Vérifier que l'API de Gitness peut ouvrir cette adresse |
| Vault refuses the token (403) | Il a expiré, ou sa policy ne lit pas ce chemin |
| Vault has no such secret (404) | Vérifier le chemin, avec le nom du moteur en premier |
| The secret has no entry | Vérifier ce qui suit les deux-points |
| Vault is sealed or in maintenance (503) | Le desceller, puis relancer le job |

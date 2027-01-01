---
title: "Sauvegarder et restaurer une instance"
sidebar_label: "Sauvegarder et restaurer"
description: "Sauvegardez toute une instance Gitness dans un seul fichier par l'API, avec la base, les dépôts et les fichiers envoyés, puis restaurez-la ailleurs."
tags:
  - gitness
---

# Sauvegarder et restaurer

L'API écrit la sauvegarde de toute l'instance dans un seul fichier. C'est réservé aux administrateurs.

## Lancer une sauvegarde

Créez un jeton d'accès avec le scope `admin_backup`, dans *Paramètres utilisateur > Jetons d'accès*. Ce scope n'est proposé qu'aux administrateurs, et ne donne rien d'autre que les sauvegardes. Un jeton avec le scope `api` marche aussi.

```shell
curl -X POST -H "X-Api-Key: $TOKEN" https://git.example.com/v1/backup
```

Ou avec la [ligne de commande](./cli.md) :

```shell
gitness admin backup create
gitness admin backup get 12
gitness admin backup ls
```

Ou demandez à l'[assistant, ou à un client MCP](./ai.md) : « sauvegarde l'instance ».

La réponse arrive tout de suite (`202`), et la sauvegarde continue sur le serveur. Suivez-la avec son `id` :

```shell
curl -H "X-Api-Key: $TOKEN" https://git.example.com/v1/backup/12
```

`status` vaut `running`, `success` ou `failed`. Les [messageries de l'instance](./observability.md#discord-slack-and-other-chats) reçoivent un message quand une sauvegarde commence, et son résultat quand elle finit. La cause d'un échec est dans les logs de l'API, dans la ligne `backup failed` qui a le `cid` de l'erreur, et dans ces messageries : elle dit l'étape (dump de la base, écriture de l'archive, envoi vers le bucket…) et l'erreur. Avec plusieurs instances, regardez les logs de toutes : seule celle qui a fait la sauvegarde l'a. Une sauvegarde dont l'instance s'est arrêtée passe à `failed` deux minutes plus tard.

Une seule sauvegarde tourne à la fois, quel que soit le nombre d'instances : les autres sont refusées avec un `409`.

## Supprimer les anciennes sauvegardes

Elles restent par défaut. Demandez leur suppression en lançant une sauvegarde :

```shell
curl -X POST -H "X-Api-Key: $TOKEN" \
  -d '{"purge_old_backups": true}' https://git.example.com/v1/backup
```

Ou `gitness admin backup create --purge-old`.

Les anciennes sont supprimées **avant que la nouvelle commence** : le disque n'a jamais besoin de la place des deux. Si la nouvelle échoue, il n'en reste aucune : gardez une copie ailleurs. Seules les sauvegardes faites par Gitness sont supprimées, sur le disque ou dans son bucket : ni les autres fichiers du dossier, ni les copies que vous avez faites ailleurs. Elles restent dans la liste, avec la date de la suppression dans `deleted_at`.

## Le fichier

Il est dans `GITNESS_BACKUP_DIR` (`/var/opt/gitlab/backups` par défaut), et n'a son nom qu'une fois complet : `gitness-k3v7q2mz-20261224T030000Z.tar.gz`, avec la date en UTC. Avec un [stockage objet](./configuration.md#stockage-objet), il va dans le bucket dès qu'il est complet, et quitte le disque : `path` est alors `s3://bucket/backups/gitness-….tar.gz`.

| Dans l'archive | |
|---|---|
| `git-data/repositories/` | Les dépôts et les wikis |
| `gitlab-rails/uploads/` | Les avatars et les fichiers joints |
| `gitlab-rails/shared/lfs-objects/` | Les objets LFS |
| `database.dump` | La base de données, au format de `pg_restore` |
| `gitlab-secrets.json` | Les clés que Gitness connaît : `db_key_base`, et `otp_key_base` quand elle est définie |

- **Il contient les secrets de l'instance** : gardez-le en lieu sûr, et le bucket privé. L'API ne permet pas de le télécharger.
- **Les artefacts et les journaux des jobs n'y sont pas.** Pour les garder, copiez aussi les dossiers de [leurs variables](./configuration.md#fichiers), ou leur dossier du bucket.
- Les fichiers envoyés et les objets LFS qui sont dans un bucket sont aussi dans l'archive, à la place qu'ils ont sur le disque.
- Les dépôts scion qui sont dans un [bucket](./scion.md#le-stockage-dans-un-bucket) sont aussi dans l'archive, en entier.
- Les anciennes sauvegardes ne sont supprimées que [si vous le demandez](#supprimer-les-anciennes-sauvegardes).
- Le serveur a besoin de la place du dump et de l'archive en même temps, sur le disque, même quand l'archive va dans un bucket.
- `pg_dump` 17 est dans l'image : il lit PostgreSQL 13 à 17.

## Restaurer

Il n'y a pas encore de commande pour cela. Sur une installation vide, dont l'API est arrêtée :

1. Remettez les fichiers dans le dossier des données, avec leur propriétaire :

   ```shell
   sudo tar -xpzf gitness-k3v7q2mz-20261224T030000Z.tar.gz -C /var/opt/gitlab git-data gitlab-rails
   ```

2. Restaurez le dump dans une nouvelle base, avant toute migration. Avec un `pg_restore` 17 :

   ```shell
   tar -xzf gitness-k3v7q2mz-20261224T030000Z.tar.gz database.dump gitlab-secrets.json
   createdb -h localhost -U gitness gitness
   pg_restore -h localhost -U gitness -d gitness --no-owner database.dump
   ```

   Sur un PostgreSQL plus ancien que le 17, il dit que `transaction_timeout` n'est pas connu, et ignore cette erreur.

3. Donnez les clés de `gitlab-secrets.json` à l'API : `db_key_base` dans `GITNESS_DB_KEY_BASE`, `otp_key_base` dans `GITNESS_OTP_KEY_BASE`. Sans elles, les jetons et les variables de CI ne sont plus lisibles.
4. Démarrez Gitness, dans la même version ou une plus récente.

### Avec un stockage objet

L'archive remet sur le disque ce qui était dans le bucket, mais la base restaurée dit toujours que c'est là-bas. Démarrez Gitness **sans** les variables `GITNESS_S3_*`, puis :

```shell
gitness admin storage move
```

Il trouve les fichiers sur le disque et corrige la base. Les artefacts et les journaux, qui ne sont pas dans l'archive, sont comptés dans `missing`. Après cela, vous pouvez configurer un bucket, et y déplacer les fichiers.

Si le bucket de l'instance est toujours là avec ses fichiers, il n'y a rien à faire : démarrez avec les mêmes variables. Ne le donnez jamais à une deuxième instance, pour un essai par exemple : chacune supprimerait les fichiers de l'autre.

### Avec des dépôts scion dans un bucket

Si le bucket est toujours là, il n'y a rien à faire : Gitness cherche aussi dans les fichiers de l'archive un pack qui a quitté le bucket depuis. Si le bucket est perdu, ou utilisé par une autre instance, dites à la base de prendre l'archive, avant le premier démarrage :

```sql
UPDATE gitness_scion_stores SET bucket_id = NULL;
DELETE FROM gitness_scion_storages;
```

Tous les projets scion sont alors sur le disque. Choisissez à nouveau le bucket dans les paramètres, avec un autre dossier.

### Les images et les paquets

Les [registres](./registry.md) sont dans des buckets ou chez votre fournisseur d'infrastructure : l'archive n'a que leur liste et leurs clés, chiffrées. Une fois restauré, Gitness les retrouve s'ils sont toujours là. Pour sauvegarder leur contenu, utilisez les outils du fournisseur. Comme pour les autres buckets, ne laissez jamais une deuxième instance travailler dessus : ce qu'elle supprime l'est pour les deux.

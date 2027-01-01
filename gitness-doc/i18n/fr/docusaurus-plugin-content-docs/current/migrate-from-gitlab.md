---
description: "Remplacez un GitLab Omnibus par Gitness sans export ni import : restaurez un dump de sa base PostgreSQL, montez son dossier dans le conteneur et démarrez."
tags:
  - gitness
  - GitLab
---

# Migrer un GitLab Omnibus vers Gitness

Gitness utilise le schéma de base de données et les dossiers de GitLab lui-même. Il n'y a ni export ni import : vous lui donnez la base de GitLab ou un dump de celle-ci, vous montez le dossier de la machine dans le conteneur, et vous démarrez.

Sans accès à sa machine, ou pour une partie de ses groupes seulement, [copiez-le avec son API](./synchronize.md). Si vos projets sont sur gitlab.com, suivez [ce tutoriel](./move-from-gitlab-com.md).

À la fin, les utilisateurs, mots de passe, jetons d'accès personnels, clés SSH, projets, tickets, merge requests, variables de CI et pipelines sont les mêmes, aux mêmes adresses.

## À vérifier d'abord

| Vérification | Pourquoi |
|---|---|
| GitLab Community Edition **19.x** | N'importe quelle version 19, à partir de la 19.0. Mettez d'abord à jour un GitLab plus ancien, et dans tous les cas attendez la fin de ses migrations de fond (*Admin > Monitoring > Background migrations*). |
| Les fichiers sur le disque, pas dans un stockage objet | C'est le chemin qui a été essayé. Voir [stockage objet](#stockage-objet). |
| PostgreSQL **13 ou plus récent** | Le PostgreSQL de GitLab Omnibus 19 est un 17, donc votre dump vient d'une 17. Gitness n'en a pas besoin. Le fichier Compose démarre une 17. Voir [un PostgreSQL plus ancien](#un-postgresql-externe-ou-plus-ancien) pour utiliser le vôtre. |
| Docker avec le plugin Compose | Sur la machine de GitLab, ou sur une autre qui monte le même dossier. |
| Un instantané de la machine | Gitness écrit dans les mêmes dépôts. Avec une copie de la base, l'instantané est le seul moyen de retrouver l'état exact d'avant. |

Certaines parties de GitLab ne sont pas encore dans Gitness. Leurs données restent en place, intactes, mais personne ne les sert : agents Kubernetes, connexion LDAP. Les images et les paquets sont à pousser à nouveau, vers [les registres de Gitness](./registry.md), et les jobs de [Pages](./pages.md) à relancer. Lisez [les différences avec GitLab](./differences-with-gitlab.md), et ne migrez pas encore si vous avez besoin de l'une d'elles.

:::tip
Faites-le une fois sur une copie de la machine, avec une autre adresse. Vous saurez combien de temps cela prend, et ce que vos utilisateurs verront. N'y configurez pas de [fournisseur d'e-mails](./emails.md) : vos utilisateurs recevraient ses notifications.
:::

## Conseillé : passer d'abord GitLab sur un PostgreSQL externe

Faites-le si votre GitLab utilise encore le PostgreSQL du paquet Omnibus. C'est un changement de GitLab seul, que vous pouvez faire des jours avant la migration. GitLab et Gitness utilisent ensuite **la même base**, pas une copie :

- vous pouvez [faire tourner les deux un moment](#faire-tourner-les-deux-un-moment), et les comparer ;
- vous pouvez revenir à GitLab à tout moment, avec tout ce qui a été fait dans Gitness.

Si GitLab a déjà un PostgreSQL externe, passez à [l'étape 1](#1-récupérer-les-clés-de-chiffrement). Pour migrer d'un seul coup, avec une copie de la base, vous pouvez aussi sauter cette partie.

1. Préparez un serveur avec le PostgreSQL que demande votre GitLab : [17 ou 18 pour GitLab 19](https://docs.gitlab.com/install/requirements/). Gitness est moins strict, mais GitLab doit marcher avec lui aussi. Avec son super-utilisateur, dans `psql` :

```sql
CREATE USER gitlab WITH PASSWORD '<mot de passe>';
CREATE DATABASE gitlabhq_production OWNER gitlab;
\c gitlabhq_production
CREATE EXTENSION btree_gist;
CREATE EXTENSION pg_trgm;
CREATE EXTENSION amcheck;
```

2. Prenez un instantané de la machine, puis arrêtez GitLab et copiez sa base :

```shell
sudo gitlab-ctl stop
sudo gitlab-ctl start postgresql
sudo -u gitlab-psql /opt/gitlab/embedded/bin/pg_dump -h /var/opt/gitlab/postgresql -Fc gitlabhq_production > gitlab.dump
/opt/gitlab/embedded/bin/pg_restore -h db.example.com -U gitlab -d gitlabhq_production --no-owner --no-acl --no-comments --exit-on-error gitlab.dump
/opt/gitlab/embedded/bin/psql -h db.example.com -U gitlab -d gitlabhq_production -c ANALYZE
```

3. Dites à GitLab de l'utiliser, dans `/etc/gitlab/gitlab.rb` :

```ruby
postgresql['enable'] = false
gitlab_rails['db_adapter'] = 'postgresql'
gitlab_rails['db_encoding'] = 'unicode'
gitlab_rails['db_host'] = 'db.example.com'
gitlab_rails['db_port'] = 5432
gitlab_rails['db_username'] = 'gitlab'
gitlab_rails['db_password'] = '<mot de passe>'
gitlab_rails['db_database'] = 'gitlabhq_production'
```

```shell
sudo gitlab-ctl reconfigure
sudo gitlab-ctl restart
```

4. Connectez-vous à GitLab, ouvrez un projet et poussez un commit. L'ancienne base reste dans `/var/opt/gitlab/postgresql`, mais plus personne n'y écrit : ce n'est qu'une sauvegarde de cet instant.

Voir aussi [la documentation de GitLab](https://docs.gitlab.com/administration/postgresql/external/).

## 1. Récupérer les clés de chiffrement

Les jetons et les variables de CI sont chiffrés dans la base. Gitness a besoin de la clé de GitLab pour les lire :

```shell
sudo jq -r '.gitlab_rails.db_key_base | if type == "array" then last else . end' /etc/gitlab/gitlab-secrets.json
```

La double authentification a sa propre clé :

```shell
sudo jq -r '.gitlab_rails.otp_key_base' /etc/gitlab/gitlab-secrets.json
```

Gardez-les comme vous garderiez un mot de passe. Sans la première, les variables de CI sont perdues. Sans la seconde, les utilisateurs qui ont la double authentification ne peuvent plus se connecter tant qu'un administrateur ne l'a pas réinitialisée.

## 2. Arrêter GitLab et exporter la base

:::info
GitLab utilise [un PostgreSQL externe](#conseillé--passer-dabord-gitlab-sur-un-postgresql-externe) ? Il n'y a rien à exporter : arrêtez seulement GitLab, avec les dernières commandes de cette étape. Pour le laisser tourner, voir [Faire tourner les deux un moment](#faire-tourner-les-deux-un-moment).
:::

Seul PostgreSQL reste démarré, le temps du dump :

```shell
sudo gitlab-ctl stop
sudo gitlab-ctl start postgresql
```

```shell
sudo -u gitlab-psql /opt/gitlab/embedded/bin/pg_dump -h /var/opt/gitlab/postgresql -Fc gitlabhq_production > gitlab.dump
```

Arrêtez ensuite tout, et empêchez GitLab de redémarrer avec la machine. **Avec une copie de la base, GitLab et Gitness ne doivent jamais tourner ensemble sur les mêmes fichiers** : chacun ignorerait ce que fait l'autre.

```shell
sudo gitlab-ctl stop
sudo systemctl disable --now gitlab-runsvdir
```

## 3. Configurer Gitness

```shell
git clone https://gitness.cwcloud.tech/oss/gitness.git
cd gitness
```

Créez un fichier `.env` :

```shell
# Le dossier de GitLab, monté tel quel
GITNESS_DATA=/var/opt/gitlab

# Les clés de l'étape 1
GITNESS_DB_KEY_BASE=<db_key_base>
GITNESS_OTP_KEY_BASE=<otp_key_base>

# La même adresse que external_url dans /etc/gitlab/gitlab.rb
GITNESS_EXTERNAL_URL=https://gitlab.example.com
GITNESS_SSH_PUBLIC_PORT=2222

POSTGRES_PASSWORD=<un nouveau mot de passe>
```

Si GitLab utilise un PostgreSQL externe, donnez la même base à Gitness à la place de cette dernière ligne, puis ajoutez-y les tables de Gitness. Celles de GitLab ne changent pas :

```shell
POSTGRES_HOST=db.example.com
POSTGRES_PORT=5432
POSTGRES_USER=gitlab
POSTGRES_PASSWORD=<mot de passe>
POSTGRES_DB=gitlabhq_production
```

```shell
docker run --rm -v "$PWD/gitness-db/migrations:/flyway/sql:ro" flyway/flyway:10-alpine \
  -url=jdbc:postgresql://db.example.com:5432/gitlabhq_production -user=gitlab -password='<mot de passe>' \
  -baselineOnMigrate=true -baselineVersion=1 migrate
```

Relancez cette commande à chaque mise à jour de Gitness, avant de le démarrer.

Avec l'image Docker de GitLab, `GITNESS_DATA` est le dossier qui était monté sur `/var/opt/gitlab` (souvent `/srv/gitlab/data`), et `GITNESS_SSH_KEYS` celui qui était monté sur `/etc/gitlab` (souvent `/srv/gitlab/config`).

### Connexion avec Google, GitHub ou Keycloak

GitLab garde ces fournisseurs dans `gitlab.rb`, que Gitness ne lit pas. Réécrivez-les en [variables d'environnement](./sign-in.md#depuis-gitlabrb), et ajoutez la nouvelle adresse de redirection chez le fournisseur.

:::warning
Si la connexion par mot de passe est désactivée dans votre GitLab, faites-le maintenant : sinon personne ne pourrait se connecter à Gitness.
:::

### Le dossier monté

Voici les dossiers que Gitness utilise. Ce sont ceux d'Omnibus par défaut, il n'y a donc rien à régler :

| Contenu | Dossier | Variable, si vous l'avez déplacé |
|---|---|---|
| Dépôts git et wikis | `git-data/repositories` | `GITNESS_REPOS_PATH` |
| Artefacts de CI et journaux de jobs archivés | `gitlab-rails/shared/artifacts` | `GITNESS_ARTIFACTS_PATH` |
| Journaux des jobs en cours | `gitlab-ci/builds` | `GITNESS_BUILDS_PATH` |
| Fichiers envoyés (avatars, fichiers joints) | `gitlab-rails/uploads` | `GITNESS_UPLOADS_PATH` |
| Git LFS | `gitlab-rails/shared/lfs-objects` | `GITNESS_LFS_PATH` |

Ces variables sont des chemins **dans le conteneur** : si un dossier est sur un autre disque, montez-le aussi.

Le conteneur démarre en root, regarde à qui appartiennent les dépôts (le compte `git` de la machine, quel que soit son numéro) et prend cette identité pour de bon. Il ne change jamais le propriétaire ni les droits de ce qui est déjà là. `GITNESS_UID` et `GITNESS_GID` imposent un autre compte.

### Git en SSH

`docker-compose-gitlab.yml` monte les clés d'hôte SSH de la machine, en lecture seule. Vos utilisateurs n'ont pas l'avertissement *host identification has changed*.

Avec Omnibus, git en SSH passe par le serveur SSH de la machine, sur le port 22. Gitness a le sien, il y a donc deux choix :

- garder le port 2222 de l'exemple. Les utilisateurs doivent changer l'adresse de leurs clones en `ssh://git@gitlab.example.com:2222/groupe/projet.git` ;
- garder le port 22 pour git, ce qui ne change rien pour eux : déplacez le serveur SSH de la machine sur un autre port (`Port` dans `/etc/ssh/sshd_config`), **vérifiez que vous pouvez encore vous connecter**, puis mettez `GITNESS_SSH_PUBLIC_PORT=22`.

## 4. Restaurer la base

Sautez cette étape si Gitness utilise la base de GitLab.

```shell
docker compose up -d --wait db
```

```shell
docker compose exec -T db pg_restore -U gitness -d gitness --no-owner --no-acl --exit-on-error < gitlab.dump
```

:::info
Restaurez toujours avant le premier démarrage complet : sur une base vide, Gitness crée ses tables et la restauration échouerait.
:::

## 5. Démarrer

```shell
docker compose -f docker-compose.yml -f docker-compose-gitlab.yml up -d --build
```

L'administrateur de `.env.example` n'est pas ajouté à un GitLab repris : ses administrateurs gardent leurs comptes et leurs mots de passe. Pour en ajouter un, définissez les trois variables `GITNESS_ADMIN_*` dans `.env`.

Les migrations passent en premier. Sur la base de GitLab, elles ajoutent seulement les tables de Gitness : celles de GitLab ne sont ni modifiées ni supprimées. La première migration, qui crée le schéma de GitLab, ne sert que pour une base vide.

Si la base vient d'un GitLab plus ancien, la migration s'arrête tout de suite avec *this GitLab database is older than GitLab 19.0*, et ne change rien : mettez d'abord GitLab à jour.

Il manque quelques colonnes à la base des toutes premières versions. Avec GitLab 19.0, les variables CI/CD de l'instance ne peuvent pas être cachées (*masked and hidden*) : tout le reste est identique.

Un GitLab créé avant 2024 garde des identifiants plus petits (`integer` au lieu de `bigint`) dans beaucoup de tables. Gitness marche avec les deux, et ne les convertit pas.

Vérifiez que le stockage est le bon :

```shell
docker compose logs api | grep '"storage"'
```

`uid` doit être le numéro du compte `git` (`id -u git` sur la machine), et `ssh_host_keys` ne doit pas être 0.

## 6. Mettre le HTTPS devant

Omnibus avait son propre nginx pour le HTTPS. L'interface de Gitness écoute en HTTP sur le port 3000, placez donc votre reverse proxy habituel devant. Avec [Caddy](https://caddyserver.com), qui obtient le certificat tout seul :

```
gitlab.example.com {
    reverse_proxy localhost:3000
}
```

## 7. Vérifier

- Connectez-vous avec votre compte et votre mot de passe habituels.
- Ouvrez un projet, un ticket avec un fichier joint, une merge request, un ancien journal de job.
- Clonez et poussez, en HTTPS et en SSH.
- Regardez *Paramètres > CI/CD > Variables* d'un projet. Si la page échoue, la clé de l'étape 1 est fausse.
- Lancez un pipeline. Les runners GitLab n'ont besoin de rien : ils ont la même adresse et le même jeton.

## Faire tourner les deux un moment

Cela ne marche que si GitLab et Gitness utilisent [la même base externe](#conseillé--passer-dabord-gitlab-sur-un-postgresql-externe) et les mêmes dossiers. Ce que vous faites d'un côté est alors de l'autre : pushs, tickets, merge requests, utilisateurs, pipelines.

Laissez GitLab démarré à l'étape 2, et donnez une autre adresse à Gitness, avec `GITNESS_EXTERNAL_URL=https://gitness.example.com`. Quand vous êtes prêts, arrêtez GitLab et donnez son adresse à Gitness.

En attendant :

- gardez les projets en git : GitLab ne sait pas lire un projet [scion](./scion.md) ;
- gardez les runners sur une seule adresse. Un pipeline programmé démarre d'un côté ou de l'autre ;
- configurez le [fournisseur d'e-mails](./emails.md) d'un seul côté, sinon certains rappels partent deux fois ;
- ne mettez pas GitLab à jour : ses migrations changent les tables que Gitness utilise ;
- si GitLab ne montre pas une branche ou un commit poussé dans Gitness, videz son cache avec `sudo gitlab-rake cache:clear` ;
- ce que seul Gitness possède, comme ses [registres](./registry.md), ses [Pages](./pages.md) ou ses règles, n'est pas dans GitLab.

## Revenir à GitLab

Si des projets sont de type scion, [convertissez-les d'abord en git](./scion.md#convertir-un-projet-existant) : GitLab ne sait pas les lire. À part eux, le retour en arrière est sans risque : Gitness utilise le schéma et les répertoires de GitLab, et n'ajoute que ses propres tables `gitness_`, que GitLab ignore. Rien de ce qui appartient à GitLab n'est converti ni verrouillé, donc GitLab peut redémarrer à tout moment :

```shell
docker compose down
sudo systemctl enable --now gitlab-runsvdir
sudo gitlab-ctl start
```

Ce que GitLab retrouve dépend de la base utilisée par Gitness :

- **La base de GitLab elle-même** (vous l'avez [d'abord passée sur un PostgreSQL externe](#conseillé--passer-dabord-gitlab-sur-un-postgresql-externe), et `POSTGRES_HOST` est ce serveur) : GitLab voit tout ce qui a été fait dans Gitness (tickets, merge requests, utilisateurs, pipelines), puisqu'il lit les mêmes tables. Les dépôts et les répertoires sont aussi les mêmes : les pushs et les artefacts sont là.
- **Une base restaurée depuis le dump** (le défaut du fichier Compose, ou [votre propre serveur](#un-postgresql-externe-ou-plus-ancien)) : c'est une copie, donc la base d'origine de GitLab est intacte, et elle ne contient pas ce qui a été fait dans Gitness depuis le dump. Les dépôts et les répertoires restent partagés : les pushs et les artefacts sont là. Pour récupérer le reste, exportez la base de Gitness et restaurez-la dans celle de GitLab, ou restaurez l'instantané de la machine pour tout oublier.

Les comptes créés dans Gitness avec un rôle qui lui est propre sont vus par GitLab comme des utilisateurs externes qui ne peuvent créer ni projets ni groupes : voir [connexion](./sign-in.md).

## Un PostgreSQL externe ou plus ancien

:::warning
Cette partie fait **une copie** de la base de GitLab, que GitLab ne lit pas : il ne verra rien de ce qui est fait dans Gitness. Pour partager la même, [passez d'abord GitLab sur le PostgreSQL externe](#conseillé--passer-dabord-gitlab-sur-un-postgresql-externe).
:::

Pour utiliser votre propre serveur à la place du conteneur, créez une base vide et restaurez-y le dump (étape 4), lancez les migrations, puis mettez `POSTGRES_HOST`, `POSTGRES_PORT`, `POSTGRES_USER`, `POSTGRES_PASSWORD` et `POSTGRES_DB` dans le fichier `.env` :

```shell
docker run --rm -v "$PWD/gitness-db/migrations:/flyway/sql:ro" flyway/flyway:10-alpine \
  -url=jdbc:postgresql://db.example.com:5432/gitness -user=gitness -password=<mot de passe> \
  -baselineOnMigrate=true -baselineVersion=1 migrate
```

L'utilisateur de la base doit avoir le droit de créer les extensions `btree_gist` et `pg_trgm`.

Gitness marche à partir de PostgreSQL 13. Un dump fait par PostgreSQL 17 ne peut pas être restauré tel quel dans une version plus ancienne, car trois de ses instructions n'y existent pas. Cette commande les réécrit :

```shell
pg_restore -f - --no-owner --no-acl gitlab.dump \
  | sed -e '/^SET transaction_timeout/d' -e '/^.restrict /d' -e '/^.unrestrict /d' \
        -e 's/ NULLS NOT DISTINCT//' \
        -e 's/ON DELETE SET NULL ([a-z_, ]*)/ON DELETE SET NULL/' \
        -e 's/pg_inherits.inhdetachpending/false/' \
  | psql -v ON_ERROR_STOP=1 -h db.example.com -U gitness -d gitness
```

:::warning
`sed` lit aussi les données, pas seulement la structure : un texte qui a exactement ces mots (un ticket sur PostgreSQL, par exemple) les perdrait. Préférez PostgreSQL 17 quand vous pouvez.
:::

PostgreSQL 10, 11 et 12 ne peuvent pas marcher : le schéma de GitLab a des déclencheurs sur des tables partitionnées qui n'existent que depuis la 13.

## Stockage objet

Si les artefacts, les fichiers envoyés ou les fichiers LFS de votre GitLab sont dans un stockage objet, le plus sûr est de les ramener sur le disque avant l'étape 2, avec GitLab encore démarré. Retirez le stockage objet de `/etc/gitlab/gitlab.rb`, en suivant [la documentation de GitLab](https://docs.gitlab.com/administration/object_storage/), puis :

```shell
sudo gitlab-rake gitlab:artifacts:migrate_to_local
sudo gitlab-rake gitlab:lfs:migrate_to_local
sudo gitlab-rake gitlab:uploads:migrate_to_local:all
```

Une fois Gitness démarré, il peut de nouveau les [déplacer dans un bucket](./configuration.md#déplacer-les-fichiers).

Gitness donne à ses fichiers les noms que GitLab leur donne dans ses buckets, et lit les mêmes colonnes de la base. Il devrait donc aussi pouvoir garder les buckets de GitLab tels quels, un par type de fichiers :

```shell
GITNESS_S3_ENDPOINT=https://s3.example.com
GITNESS_S3_ACCESS_KEY=...
GITNESS_S3_SECRET_KEY=...
GITNESS_S3_ARTIFACTS=gitlab-artifacts
GITNESS_S3_UPLOADS=gitlab-uploads
GITNESS_S3_LFS=gitlab-lfs
```

:::warning
Cela n'a **pas été essayé** avec les buckets d'un vrai GitLab : les noms viennent de son code source. Essayez d'abord sur des copies de la base et des buckets.
:::

Les dépôts git ne sont jamais dans un stockage objet, ni dans GitLab ni dans Gitness.

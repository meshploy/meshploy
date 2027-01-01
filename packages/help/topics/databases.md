---
id: databases
title: Databases
summary: Managed databases in a project, how services connect to them, and how they are backed up and restored.
pages: [databases]
---

## Databases {#databases}

A **database** is a managed service in a project: Postgres, MySQL, MongoDB, Redis, Dragonfly or ClickHouse. Meshploy runs it with a volume for its data, creates its user and password, and keeps the password encrypted.

On an Ubuntu 26.04 machine that has its own MySQL installed, a MySQL database never finishes starting: that MySQL's AppArmor profile applies to the database's container too. Uninstall it from the machine, or unload its profile with `sudo apparmor_parser -R /etc/apparmor.d/usr.sbin.mysqld`, which lasts until the machine restarts, then restart the database.

## Connecting to one {#connecting}

A database **publishes its connection details** as a variable group, such as `PRIMARY_DB_URL`, host, port, user and password. Attach that group to a service and refer to it, as `DATABASE_URL=${PRIMARY_DB_URL}`, and the service always has the current values.

There are three ways to reach a database:

- **Internal**: from services in the same project, by its name in the cluster. The usual way.
- **Mesh**: from any machine on your mesh, such as your laptop, through a port published on the mesh.
- **Public**: through a TCP route on the gateway, for when something outside the mesh must connect. Keep it to an allowlist.

The **Explorer** runs queries against it from the console, and shows its tables. It is read-only until you turn that off, which takes **update** on the database; in production, writing then asks you to [confirm it's you](/concepts/users#confirm).

## Changing its password {#password}

**Change password** on a database's Overview gives it a new one: generated, or one you choose. Do it when the old one may have leaked, after a break-in, or when someone who knew it leaves.

Meshploy changes it inside the database, then wherever the project uses it: the published variables, and the services, jobs, variable groups, config files and stacks the old password is written in, at the database's own level and the levels below it that use it. The database **restarts**, which closes every connection opened with the old password, an intruder's too, and the services that connect to it are redeployed. Expect a short interruption. A job uses the new password from its next run.

Before you confirm, the dialog lists what is updated and what is **left to you**: a stack whose file is in Git, a password built into an image, something you may not edit, or an old password too common to replace safely, such as `postgres`. Anything outside the project, such as a tool on your laptop, needs the new password too.

A Postgres, MySQL or MongoDB database must be running, because its password is kept with its data. It takes **update** on the database; in production it asks you to [confirm it's you](/concepts/users#confirm).

A new password keeps an intruder out from now on. It does not undo what they read or changed, so check the data too, and change the other secrets they could have seen.

## Backups {#backups}

A database is backed up on a schedule to a **storage integration** (S3 or compatible), kept for as many days as you choose. Any backup can be **restored**, over the database it came from. A ClickHouse restore replaces the whole database, and only once the backup has been proved to restore. Redis and Dragonfly are backed up as snapshots; restoring one replaces all their data and restarts them, so they are away for a few seconds while it loads. Dragonfly backups taken before Meshploy 0.27.1 hold no data and cannot be restored.

A database with no backups has nothing to restore from if its volume is lost; the workspace overview lists those under Needs attention.

## Restore checks {#restore-checks}

A backup is only worth something if it restores. After a scheduled backup, at most once a day (or once a week, or never, as the Restore checks section says), Meshploy **restores the newest backup into a scratch copy** of the database: the same image, a password of its own and storage that goes with it, in a namespace of its own (`meshploy-restore-checks`) that no project can reach. It counts what came back (tables and rows, collections and documents, or keys), then throws the copy away. The database itself is never touched. **Check now** on its Backups page runs one at once.

Each check is kept on the Backups page with the backup it restored, how long the restore took and what came back; **Last proved** is the newest that passed. Row counts for SQL databases are the database's own estimate. A check that fails sends **Restore check failed** to the notification channels that listen for it, with the database's own reason: a backup cut short, a dump that no longer restores, or one that needs more disk than its copy may use (20 times the compressed backup, at least 2 GiB). Checks run one at a time, on whichever node has room. A copy uses at most one CPU core and 2 GiB of memory, and when its node is busy it gives the CPU to the apps there and takes longer instead; a restore that needs more memory fails its check and says so. A large database that changes little can be checked weekly.

## In environment levels {#levels}

Databases are never promoted. A level either uses the database of the level above (its writes change that data) or has its own copy, empty or cloned from the latest backup of the one above. See [Projects & environments](/concepts/environments#databases).

## Terms {#terms}

- **Published variables** {#published -> connecting}: The connection details a database publishes as a variable group, for services to attach and refer to.
- **Change password** {#change-password -> password}: Gives the database a new password, and gives it to everything in the project that connects with the old one.
- **Mesh address** {#mesh -> connecting}: Where machines on your mesh reach the database, through a port published on the mesh.
- **Storage integration** {#storage -> backups}: The S3-compatible bucket backups are written to.
- **Restore check** {#restore-check -> restore-checks}: A backup restored into a scratch copy of its database and counted, which proves it brings the data back without touching the database.

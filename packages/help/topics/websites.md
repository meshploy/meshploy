---
id: websites
title: Websites and CMSs
summary: Running WordPress and Drupal sites, new from a template or brought over from another host.
pages: [templates, services]
---

## A new site from a template {#new}

**WordPress** and **Drupal** are templates. Each deploys the site, a managed database beside it (MySQL for WordPress, PostgreSQL for Drupal) and a volume for its uploads, and gives it its own address with HTTPS. Open the address once it is ready and finish the installer at once, since until then anyone who opens it can claim the site. The database step is already done.

Core comes from the image, so upgrading WordPress or Drupal is a new image tag. Uploads, themes and plugins stay on the volume, and the database is backed up like any other.

The official MySQL 8.4 image needs a processor with the x86-64-v2 instructions. Every current cloud server has them, but some older virtual machines expose a generic processor without them, and MySQL then exits at once with "CPU does not support x86-64-v2".

## Bringing an existing site {#existing}

A site already running elsewhere moves in three parts.

1. **Its code.** A site whose code is in git (a custom theme, a Composer project) is built from the repository as a service, with a **Dockerfile** in the repository saying how. A plain WordPress or Drupal site can start from the template and take its themes and modules afterwards.
2. **Its database.** Make a dump on the old host (`mysqldump` or `pg_dump`), publish the new database on the mesh, and load the dump into it with `mysql` or `psql` from a machine on the mesh. Then point the site at the new database through the variables the database publishes.
3. **Its uploads.** Copy the uploads folder (`wp-content/uploads`, `sites/default/files`) into the site's volume, for example by fetching an archive from the service's terminal and unpacking it there.

Check the site on its new Meshploy address before moving the domain, then add the domain to its route.

## Terms {#terms}

- **Dump** {#dump -> existing}: A copy of a database as one file of SQL statements, made with `mysqldump` or `pg_dump` and loaded into another database.

---
layout: page
title: Getting Started
subtitle: Upgrading to the SQL Database
menubar: docs_devops_menu
show_sidebar: false
toc: true
---

The service now stores its data in a SQL database: SQLite by default (a
single file next to your existing data), or PostgreSQL for orchestrated
deployments (backend enablement in progress):

[PostgreSQL Setup]({{ site.baseurl }}/docs/devops/getting-started/postgresql/)

The legacy JSON store (`data.json`) is deprecated; see
[Deprecation](#deprecation) below.

## Before you upgrade

Do these first. Each one is what makes a rollback possible later.

1. **Back up your data.**
   - Coming from the JSON store: copy `data.json` (and its folder) somewhere safe. The migration never modifies it,
     but a copy costs nothing.
   - Already on SQLite: either stop the service and copy the file (with its `-wal` and `-shm` files, if present),
     or run `sqlite3 <file> ".backup <dest>"`, which is safe while the service runs.
   - On PostgreSQL: take a dump (`pg_dump`) or a snapshot of the database.
2. **Decide on your encryption key and store it separately from the backups.** Set `ENCRYPTION_PRIVATE_KEY`
   (see [Stored credentials are encrypted](#stored-credentials-are-encrypted)) before you start the new version.
   Keep a copy of the key outside the database and outside its backups: a backup together with its key
   contains every credential.
3. **Try it without committing** with the [dry run](#can-i-try-it-without-committing-dry-run).
4. **Note what you run today** (release number, container image tag or Helm revision) so you know exactly what to
   go back to, see [Rollback](#rollback).
5. **Read [What can go wrong](#what-can-go-wrong).** Two items there cannot be undone by installing the old
   version again.

## What happens on the first start after upgrading

1. **Detection** — the service looks for the legacy `data.json` in the
   database folder (`DATABASE_FOLDER`; if unset: `/etc/parallels-devops`
   when running as root, otherwise `~/.parallels-devops`). If the file is
   absent, unreadable, or holds no data, nothing happens — fresh installs
   just start.
2. **Schema** — the SQL schema is created and kept current on every start
   by `DB_AUTO_MIGRATE` (default `true`).
3. **Data migration** — all records are copied into the SQL database
   inside one single transaction. If any collection fails, the whole
   migration rolls back, the service logs the error and (for the API
   command) exits; your `data.json` is never modified.
4. **Marker** — a completion marker row is written **in the new
   database** (table `legacy_migration_marker`: source file path, size,
   modification time, content SHA-256, records total, completion time).
   Every later start sees the marker and skips the migration — even if
   `data.json` changed in the meantime.
5. **Serve** — the service runs against the SQL database.

## What you will see in the log

| Stage                              | Log line (abridged)                                                                                                  |
| ---------------------------------- | -------------------------------------------------------------------------------------------------------------------- |
| Fresh install / nothing to migrate | `legacy migration skipped: <reason>` (debug level)                                                                   |
| Per-collection progress            | `migrated 12/12 accounts records (total so far 12/57, 3ms)`                                                          |
| Record counts verified             | `legacy migration validation ok: accounts 12/12`                                                                     |
| Count mismatch (non-fatal)         | `legacy migration validation MISMATCH accounts: legacy=12 new=11 — investigate (migration NOT failed by validation)` |
| Failure and rollback               | `legacy migration rolled back: <detail>` and `Legacy data migration failed (all changes rolled back): <detail>`      |
| Every later start                  | `legacy store <file> already migrated (unchanged since migration)`                                                   |

Count mismatches are logged but never fail the migration; check the
service's support data if you see one.

## How long does the migration take?

Seconds on typical installations; the duration is proportional to the
size of your `data.json`. The service does not serve requests while the
startup migration runs. On Kubernetes, size the startup probe
accordingly.

## Can I try it without committing? (dry run)

`DB_MIGRATE_DRY_RUN=true` (or `--migrate-dry-run=true`) prints what would
be migrated and writes nothing:

```text
legacy migration (dry-run): would migrate 12 accounts records
legacy migration (dry-run): 57 records across 11 collections — nothing written
```

The real migration then runs on the next normal start.

## Stored credentials are encrypted

Some credentials have to be stored so that the service can use them later. When `ENCRYPTION_PRIVATE_KEY` is set,
the SQL database holds them only encrypted, on SQLite and PostgreSQL:

- catalog manager passwords and API keys,
- the credentials an orchestrator uses to call a host (`orchestrator_hosts.authentication`),
- reverse proxy TLS private keys (`reverse_proxy_hosts.tls`; the certificate itself is public and stays readable),
- catalog provider credentials (`catalog_manifests.provider`): the password, the API key and the secret
  entries of `meta` such as an S3 secret key or a SAS token. Host, port, user and the other `meta` entries stay
  readable.

Passwords of users and API-key secrets are different: they are never stored reversibly, only as one-way hashes,
with or without a key.

### Setting the key

`ENCRYPTION_PRIVATE_KEY` is a base64-encoded RSA private key. Generate one with the `gen-rsa` command, store it
in your secret manager, and give the same value to the service on every start (an environment variable, the
configuration file, or `security.encryption_private_key` in the [Helm chart]({{ site.baseurl }}/docs/devops/getting-started/kubernetes/helm-chart/)).
See [Configuration]({{ site.baseurl }}/docs/devops/getting-started/configuration/) for all ways to set it.

- **Choose it once and keep it.** There is no key rotation: a different key cannot read what the previous one
  wrote, and nothing re-encrypts stored values from one key to another.
- **Every service that shares a database must use the same key.** Replicas of an orchestrator on one
  PostgreSQL database, or pods that restart, must all receive the same value; a replica with another key
  cannot read what the others stored.
- **Nodes that do not share a database may use different keys.** Each node decrypts with its own key and hands
  the plain value to the node that needs it (for example an orchestrator calling a host), so credentials keep
  working across nodes with different keys. That hand-over happens over the API: **use HTTPS between your
  nodes.**
- **Check the log after the first start.** A key that is not valid base64 is logged as an error and then
  treated as if no key was set (see [What can go wrong](#what-can-go-wrong)).

### What happens without a key

Upgrading without a key does not break anything. The service stores these credentials in clear text, exactly as
earlier versions did, and logs a warning with how many records are affected. Nothing is refused.

One exception: a **host-only node** (the prlctl service run on its own with SQLite, no orchestrator) that has no
key generates one the first time it needs it and keeps it in its data folder as `credentials.key` (readable by
its owner only). That file is now the key to those credentials: **back it up together with the database**, and
do not lose it. Orchestrators, catalog nodes and PostgreSQL nodes never generate a key, because replicas and
containers with a throwaway disk would each invent a different one. Set `ENCRYPTION_AUTO_KEY=false` to turn the
generated key off everywhere.

### Adding a key later

You can start without a key and add one afterwards. On every start that has a key, the service looks for
credentials that are still in clear text and encrypts them in place, then logs how many it encrypted. This also
applies to credentials that were just imported from a legacy `data.json`: they are encrypted in the same start
as the import. A start with the same key afterwards changes nothing.

Until you restart with the key, anything that is created is stored in clear text.

### What the API shows

The API never returns catalog manager passwords or API keys, nor a reverse proxy TLS private key: responses show
`********` in their place (the TLS certificate stays readable). They are write-only. Sending a response back as
an update keeps the stored value; to change one, send the new value.

### Log lines to look for

| Line (abridged) | Meaning |
| --- | --- |
| `[Security] encrypted N stored credential record(s) that were saved in clear text by an earlier version` | The key was applied to old clear-text values. |
| `[Security] N record(s) hold credentials in CLEAR TEXT ... ENCRYPTION_PRIVATE_KEY is not set` | No key: they stay readable until you set one and restart. |
| `[Security] N stored credential(s) are encrypted with a different ENCRYPTION_PRIVATE_KEY and cannot be read` | Wrong key. Nothing was changed; restore the original key. |
| `ENCRYPTION_PRIVATE_KEY is not set; this host-only node uses a locally generated credential key` | The host-only local key is in use; back up `credentials.key`. |
| `stored credential cannot be decrypted: check that ENCRYPTION_PRIVATE_KEY is the key that was used to store it` | A request needed a credential this key cannot open. |

## What can go wrong

This list is not complete. Read it before you upgrade a production system, and test the upgrade on a copy first.
Earlier releases have not been re-tested against a database that holds encrypted credentials; the entry about
installing the previous version again describes what to expect, not a supported path.

| What happens | Why | What to do |
| --- | --- | --- |
| Hosts, catalog managers, TLS keys or catalog providers stop working after a restart, and the log says a credential `cannot be decrypted`. | The key is missing, changed, or not the one that encrypted the values. | Restore the original key and restart; nothing was overwritten. If the key is lost for good, the credentials cannot be recovered: register the hosts again and re-enter the catalog manager, TLS key and provider credentials. Users, roles, API keys, VMs and the rest of the data are unaffected. |
| The service starts but credentials it stored are in clear text, although you set a key. | The key is not valid base64. The log shows an error about decoding the key, and the service then behaves as if no key was set. | Fix the value (use the output of `gen-rsa` as is), restart, and check the log for the `encrypted N stored credential record(s)` line. |
| Some replicas of an orchestrator work and others report undecryptable credentials. | Replicas on one database were given different keys. | Give every replica the same key. |
| A host-only node loses its credentials after a reinstall or a disk change. | `credentials.key` was not backed up and the node had no `ENCRYPTION_PRIVATE_KEY`. | Restore the file from your backup. Otherwise re-enter the credentials. |
| **Installing the previous version again does not bring the credentials back.** | Once the key is in use, the credentials are stored in a format earlier versions do not know. They read the stored text as if it were the credential itself, so calls to hosts, the reverse proxy TLS key and provider credentials fail. There is no command that converts them back to clear text. | Roll back from a backup taken before the upgrade, see [Rollback](#rollback). |
| An import stops the service at start. | The JSON import is all or nothing: any failure rolls it back, the service logs `legacy migration rolled back` and, for the API command, exits. `data.json` is left untouched. | Read the error in the log, fix the cause (disk space, permissions, a corrupt file), and start again. Nothing was half-imported. |
| A virtual machine is missing after the import. | A VM id listed under two hosts in the old file becomes a single row, because a VM id can only exist once. The log shows a `VirtualMachines` count mismatch (`legacy=N new=N-1`). | Check the two entries in `data.json` to see which one is the real VM. |
| A backup or monitoring job that reads the SQLite file as another user can no longer read it. | The SQLite file and its journal files are now created owner-only (mode 0600), and an existing file that others could read is restricted at start. | Run the job as the service's user, or take the backup with `sqlite3 <file> ".backup <dest>"` from it. Do not make the file readable by others: it holds password hashes and encrypted credentials. |
| The service does not start after upgrading. | The database could not be reached, the schema step failed, or the data folder is not writable. Schema changes run in one transaction, so a failure leaves the database as it was. | Read the first error in the log, correct it, and start again. If you cannot, [roll back](#rollback). |

The one-off JSON import only reads `data.json`. It does not read an encrypted legacy store without the key that
protected it; use the same `ENCRYPTION_PRIVATE_KEY` that the old installation used.

## Backups after upgrading

The built-in file backups (`DATABASE_NUMBER_BACKUP_FILES`,
`DATABASE_BACKUP_INTERVAL_MINUTES`) were a feature of the legacy JSON
engine and only ever covered `data.json`. With SQLite (the default) your
backup routine must include the SQLite file — copy it with
`sqlite3 <file> ".backup <dest>"` or snapshot it while the service is
stopped. No SQL backup is built in today.

## Rollback

Which rollback applies depends on where you started. Whichever you choose, first **stop the service** so
nothing writes while you switch.

### A. You came from the JSON store and want it back

This works only **before you create new data**: anything changed in the SQL database is not in `data.json`.
Your `data.json` was not modified by the migration, so the older release can read it again.

1. Stop the service.
2. Start the older release against the same `DATABASE_FOLDER`. A release from before the SQL deprecation does
   not print the deprecation warnings; that is expected. A current release also keeps serving from the old engine
   when you set `DB_TYPE=legacy`; it then logs, on every start:

   | Legacy-mode startup warning (verbatim) |
   | -------------------------------------- |
   | `[Database] DEPRECATED: legacy JSON data layer selected (DB_TYPE=legacy). The legacy layer is deprecated since v1.2.0 and will be removed in v1.3.0 (issues #426/#417). Plan migration to DB_TYPE=sqlite — see CHANGELOG.` |

3. Data created or changed in the SQL database while it was live is not in `data.json`.
4. If you start in SQL mode again later, the migration does **not** re-run: the marker says it happened and the
   SQL data (possibly stale) is kept. Removing the marker row from the `legacy_migration_marker` table forces a
   re-run, an advanced operation that is not recommended.

### B. You were already on the SQL database and want the previous release back

Do not just install the previous release over the current database. If credentials have been encrypted (see
[What can go wrong](#what-can-go-wrong)), the earlier release cannot use them, and a schema change made by this
release has already been applied. Restore the backup you took before the upgrade instead:

1. Stop the service.
2. Restore the database from your backup:
   - SQLite: put the backed-up file back in place of the current one and delete the `-wal` and `-shm` files
     next to it.
   - PostgreSQL: restore your dump or snapshot into the database (an empty database, or after dropping the
     current one).
3. Start the previous release: the earlier binary, container image tag, or `helm rollback <release> <revision>`.
   On Kubernetes with PostgreSQL enabled, the Helm chart keeps an existing volume claim, so a rollback does not
   remove it.
4. Anything created after the backup was taken (VMs, users, settings) is lost.
5. The key: the restored database holds clear-text credentials (if the backup was taken before the key was set)
   or values encrypted with the key that was current then. Keep the key from that time with the backup.

### C. You have no backup and must go back

There is no supported way to turn encrypted credentials back into clear text, and an earlier release cannot read
them. The safest path is to stay on the current release and fix the problem there: restore the key, or re-enter
the affected credentials (host registrations, catalog manager passwords, TLS keys, provider credentials). Users,
roles, API keys, VMs and the other data are not affected by encryption.

If you must run an earlier release, expect to re-enter those credentials there as well. Take a backup of the
current database first.

### After a rollback

Check that the service starts, that you can sign in, and that hosts and catalog managers show their expected
state. Keep the database file and the key you rolled back from until you are sure; they are your way forward
again.

This page targets releases that already contain the SQL layer. If you are coming from older releases, upgrade
directly to a release from this one onward: the JSON migration is identical on every later release and is never
re-run on already-migrated databases.

## Deprecation

The legacy JSON data layer (`data.json` and the `DB_TYPE=legacy` mode) is
deprecated (#426, feature #417). The deprecation is in effect from the
[CHANGELOG entry](https://github.com/Parallels/prl-devops-service/blob/main/CHANGELOG.md).
The changelog is the authoritative source for the exact removal version.
Removal progress is tracked in
[issue #426](https://github.com/Parallels/prl-devops-service/issues/426).

When the removal happens, all of the following stop working:

- `DB_TYPE=legacy` is no longer accepted (startup rejects the value),
- the `data.json` file is no longer read or migrated — the automatic
  first-start migration goes away with the engine,
- the legacy-only settings are removed.

Never re-introduce `data.json` after a successful migration: the SQL
database is the live record and the legacy file goes stale immediately.
A deployment that runs the legacy engine on a store that was already
migrated gets a loud warning naming the frozen file on every start:

| Frozen-store warning (verbatim)                                                                                                                                                                                   |
| ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `[Database] DEPRECATED: legacy data file <file> was already migrated and is now FROZEN/stale — this instance serves stale data; writes here never reach the SQL database. Switch to DB_TYPE=sqlite (#424, #426).` |

## FAQ

**Does the migration delete my `data.json`?**
No. The file is never modified or deleted by the migration. After a
successful migration it is a frozen snapshot of the data at migration
time; you may archive — or delete — it yourself.

**Can I move from SQLite to PostgreSQL later?**
There is no supported conversion path in this release; the automatic
migration only covers the legacy JSON store. Plan a fresh PostgreSQL
setup, or export what you need via the API before switching. Conversion
tooling between database backends is future work.

**Why is there no backup for my SQLite file?**
The built-in backups were a JSON-engine feature; SQL backups are the
operator's tooling — see [Backups after upgrading](#backups-after-upgrading).

# Users, credentials and masking

By default every linked app uses the database's one generated password.
For production that is often not enough: an app that only reads should not
be able to drop tables, a person debugging an order should get their own
login that expires, passwords should change on a schedule, and copies of
production data should not carry real e-mail addresses. This page covers
each of those:

```
PUT /api/apps/shop--production--report
{"addons": [{"addon": "shop--production--main", "role": "readonly"}], …}

PUT /api/addons/shop--production--main
{"kind": "postgres", "rotate": {"every": "30d"},
 "masking": [{"table": "users", "column": "email", "rule": "email"}]}
```

```sh
flotila addon connect shop/production/main -ttl 30 -m "fix order 1234"   # a user for 30 minutes
```

| Section | For |
| --- | --- |
| [Users per app](#users-per-app) | each app its own user with owner, readwrite or readonly rights; [users made by hand](#users-made-by-hand) for tools |
| [A database per app](#a-database-per-app) | several apps on one add-on, each with a database of its own |
| [Temporary credentials](#temporary-credentials) | a person's own user for 15 minutes to a day, revoked on time |
| [Password rotation](#password-rotation) | a new password on a schedule, apps restarted with it |
| [Data masking](#data-masking) | rules that rewrite personal data in previews, copies, clones and dumps |

## Users per app

By default every app linked to a database signs in as its one shared user
(`app`), with full rights. A link can instead get a user of the app's own
with only the rights it needs (Postgres, MySQL, MariaDB):

```
PUT /api/apps/shop--production--web
{"addons": [{"addon": "shop--production--main", "role": "owner"}], …}

PUT /api/apps/shop--production--report
{"addons": [{"addon": "shop--production--main", "role": "readonly"}], …}

GET /api/addons/shop--production--main/users
{"addon": "…", "supported": true, "shared_user": "app",
 "users": [{"app": "shop--production--report", "user": "u_report_3f2a9c", "role": "readonly"}, …]}
```

| `role` | Postgres | MySQL / MariaDB |
| --- | --- | --- |
| `owner` | creates tables (`CREATE` on schema `public`) and owns them: tables the shared user made are handed to it, so migrations can alter them | `ALL PRIVILEGES` on the database |
| `readwrite` | `SELECT, INSERT, UPDATE, DELETE` on the tables, sequences usable | the same, plus temporary tables, locks and routines |
| `readonly` | `SELECT` | `SELECT, SHOW VIEW` |

In the UI: app → Edit → Databases → a linked database → **User**; the
database page lists the users per app. In `flotila.yaml` and Terraform
it is the link's `role`.

- The user is named after the app (`u_<name>_<hash>`), with a password of
  its own that only the control plane and the app's link variable hold;
  the app's URL and `env_parts` carry them. Other apps keep the shared
  user.
- One app per database can be `owner` (it owns the tables). Postgres:
  tables created later by the owner or the shared user get the
  `readwrite`/`readonly` grants automatically (default privileges);
  saving any linked app grants them on what exists again.
- Saving the app creates or updates the user through exec as the
  database's superuser, so the database must run (a save waits up to 3
  minutes for one that is starting). Replicas get the users through
  replication; a `replica` link can have a role too.
- A link with a role cannot be `pooled` (PgBouncer signs in as the shared
  user).
- Removing the role or the link, or deleting the app, drops its user.
  Postgres hands what an owner owned back to the shared user first.
- [Password rotation](#password-rotation) renews these passwords too.

### Users made by hand

A tool or a person that is not an app of the cluster (a BI tool, a
migration runner, an analyst) can get a named user of its own, with the
same roles. The project's admin makes it; the password is in the answer
once and never again:

```
POST /api/addons/shop--production--main/users
{"user": "metabase", "role": "readonly", "schema": "reporting", "rotate_with_addon": false}
→ {"user": {"user": "metabase", "role": "readonly", "schema": "reporting", "manual": true,
            "by": "ana", "created": "…"},
   "password": "…", "connection": {"user": "metabase", "url": "postgres://metabase:…@10.0.1.12:5432/main", …}}

POST   /api/addons/shop--production--main/users/metabase/rotate   → a new password (once)
DELETE /api/addons/shop--production--main/users/metabase          drop it, end its sessions
```

They are listed with the users per app in `GET …/users` (`"manual": true`,
`app` empty), on the database page's **Database users** card (create,
rotate, delete for admins), with `flotila addon users DB` and managed with
`flotila addon users create|rotate|delete DB NAME`, and in Terraform as
`flotila_addon_user`.

- Names: a lowercase letter, then lowercase letters, digits or `_` (at most
  31). Refused: the shared user `app`, `root`, `postgres` and other
  built-in names, `flotila_*`, `tmp_*` (temporary credentials), `pg_*`,
  `mysql_*` and the link users' pattern `u_<name>_<6 hex>`.
- The rights are a link role's (the table above), granted with the same
  statements: Postgres default privileges cover tables made later. One
  `owner` per database, links and hand-made users together.
- `schema` (Postgres only) limits the user to one schema instead of
  `public`; the schema is made when missing, owned by the shared user (so
  its new tables get the grants). Not with `owner`. A MySQL/MariaDB user
  gets the database.
- The password is stored next to the link users' in
  `flotila/db-users/<db>` with a record of who made it; every sync of the
  database's users (saving a linked app with a role, creating another
  user) makes the user again if it is missing and grants its rights again.
- Rotating sets a new password at once (no grace period: the old one
  stops working; sessions already open stay). With `rotate_with_addon` the
  database's [password rotation](#password-rotation) renews it too; since
  nobody else holds it, get the new one by rotating the user.
- Deleting ends the user's sessions and drops it; Postgres hands what it
  owned to the shared user. Creating, rotating and deleting are
  `db_user` events and in the audit log.

## A database per app

Small apps rarely need a database server each. Link them to the same
Postgres, MySQL or MariaDB add-on and give each link a `database`: the app
gets a database of its own inside the add-on, with its own user, and cannot
open the others.

```
PUT /api/apps/shop--production--blog
{"addons": [{"addon": "shop--production--main", "database": "blog"}], …}

PUT /api/apps/shop--production--wiki
{"addons": [{"addon": "shop--production--main", "database": "wiki"}], …}

GET /api/addons/shop--production--main/databases
{"addon": "…", "kind": "postgres", "databases": [
  {"name": "main", "main": true, "size": 412000000, "apps": []},
  {"name": "blog", "size": 8200000, "apps": [{"app": "shop--production--blog", "role": "owner"}]}, …]}
```

In the UI: app → Edit → Add-ons → a linked database → **Database**. The
add-on's Settings tab lists the databases inside, their sizes and the apps
that use them. In `flotila.yaml` and Terraform it is the link's `database`.

- **Made on save.** flotila makes the database and the app's user when you
  save the app, before it deploys. `DATABASE_URL` and `env_parts` name them.
- **Names**: a lowercase letter, then lowercase letters, digits or `_` (at
  most 48), not the add-on's main database.
- **Sharing one.** Give a second app the same `database` and the
  [role](#users-per-app) `readwrite` or `readonly`. Without a role a link
  with a `database` is its `owner`, and each database has one owner.
- **Closed to each other.** An app's user can only connect to the databases
  the app links to. On Postgres the main database closes to them too; users
  that existed before keep their access to it. An app without a role still
  signs in as the shared user `app`, which administers the whole server on
  Postgres and may use every database on MySQL and MariaDB: give links on a
  shared add-on a role or a database.
- **Backups hold them all.** A snapshot has every database of the add-on, and
  restores, clones, restore drills and major upgrades bring them all back.
  See [Backups](/guide/database-backups#databases-inside-an-add-on).
- **Never dropped by flotila.** Unlinking or deleting the app leaves its
  database. The project's admin deletes one no app links to: **Databases
  inside** → Delete, or `DELETE /api/addons/{id}/databases/{database}`. An app
  in the trash still counts as linked.

The apps share more than the disk: memory, connections, restarts, password
rotation and major upgrades are the add-on's. Keep an app that is busy, or
must not go down with the others, on an add-on of its own.

Once there is more than the main one, the Console, Schema and Insights tabs,
an import and a restore of single tables have a **Database** list; `flotila
addon query`, `schema`, `import` and `restore -table` take `-database NAME`.

These work with the main database only: [masking](#data-masking), the connection
pooler and <code v-pre>${{db.URL}}</code> references.

## Temporary credentials

Instead of handing out the app's password, a Postgres, MySQL or MariaDB
database gives a person their own user for a while: **Temporary
credentials** on the database page (deployer), `flotila addon connect`,
[`flotila dev`](/guide/cli#running-locally-against-the-app-s-databases)
(your local code with an app's links pointed at such users), or the API.

- The user is `tmp_<you>_<random>`, **readonly** by default (`SELECT` on
  the `public` schema, Postgres sessions read-only too; MySQL `SELECT`,
  `SHOW VIEW`). Admins of the project may ask for **readwrite** (rows,
  not the schema).
- It is for one database of the add-on: its main one, or one that an app
  has for itself (`-database trek`, **Database** in the form).
- It lasts 15 minutes to a day (default an hour) and takes at most 5
  connections. Postgres also gets `VALID UNTIL`, so the password stops
  working on time on its own.
- The password is shown once and not stored. A loop drops expired users
  and ends their open sessions; **Revoke** does it at once. A database
  keeps at most 50.
- Creating, revoking and expiry are `db_credential` events with who and
  the optional reason; the requests are in the audit log.
- With the project's [access policy](/guide/access) set to
  `credentials`, only someone with an elevation in force gets one, and it
  ends with the elevation.

```sh
flotila addon connect shop/production/main        # psql (or mysql) through a tunnel; revoked on exit
flotila addon connect shop/production/main -rw -ttl 30 -m "fix order 1234"
flotila addon connect shop/production/main -database blog   # one that an app has for itself
flotila addon connect shop/production/main -print # the URL, for a GUI; Ctrl-C revokes it
```

```sh
curl -X POST https://admin.example.com/api/addons/shop--production--main/temp-credentials \
  -H "Authorization: Bearer $FLOTILA_TOKEN" -d '{"ttl_minutes":60,"reason":"checking yesterday's orders"}'
# → {"credential":{"user":"tmp_ana_3f9c2a","role":"readonly","expires":…},"password":"…","connection":{…}}
```

The users are made in the primary; replicas get them through
replication.

## Password rotation

A database's password can change without downtime planning: flotila sets
a new one in the running database, stores it and restarts the linked apps
with it. Turn it on per database, then rotate from the database page or
let a schedule do it:

```
PUT /api/addons/shop--production--main
{"kind": "postgres", "rotate": {"every": "30d"}}

POST /api/addons/shop--production--main/rotate      (rotate now)
GET  /api/addons/shop--production--main/rotation
{"enabled": true, "every": "30d", "status": "idle", "last": "…", "next": "…",
 "runs": [{"time": "…", "by": "schedule", "ok": true}, …]}
```

(UI: the database form, More settings → Credentials and masking; the database page's Password
rotation card with Rotate now.) `rotate: {}` allows rotating on demand
only; `every` is days (`30d`) or a duration (`720h`), from 1 to 365 days.
The first scheduled rotation is one interval after the schedule is set.

Postgres, MySQL (8 or newer), MariaDB, Redis and Valkey rotate; databases with
replicas do not yet. A rotation:

1. sets the new password in the running database (as its superuser,
   through exec, the way [insights](/guide/database-insights#query-insights) run): Postgres
   `ALTER USER`; MySQL `ALTER USER … RETAIN CURRENT PASSWORD` and Redis
   `ACL SETUSER … >new`, which keep the old password valid; MariaDB
   `ALTER USER`;
2. stores it in the database's variable, the backup, WAL stream and drill
   jobs, and the link variable of every app, cron job and release command
   linked to it; apps restart with it a few seconds apart, and apps whose
   env references the database (<code v-pre>${{db.URL}}</code>) are redeployed by a rollout;
3. MySQL and Redis: drops the old password 5 minutes later. Postgres and
   MariaDB have one password per user: connections already open stay, and
   an app that opens a new one with the old password before its restart is
   refused until it restarts.

Turning rotation on restarts the database once: its password template
stops restarting it when the variable changes (the running server gets the
new password from the rotation itself, and the template only matters when
it starts). Rotating waits for that job (409 until then). A connection
pooler reloads its user list without a restart.

Runs are kept per database (`flotila/db-rotations/<id>`, the last 10) and
reported to [notifications](/guide/notifications): `db_rotation_failed` by
default, `db_rotated` too if a channel picks it. A rotation that fails
before the database took the new password changes nothing; once it has,
flotila keeps storing it until that works. Anything outside flotila that
holds a copy of the password (a BI tool, a laptop) needs the new one from
the database page (Show credentials).

Rotating also gives every [user of a link](#users-per-app) a new password
(MySQL keeps the old one through the same grace period); a failure there
is shown on the rotation and leaves the shared password rotated.
[Users made by hand](#users-made-by-hand) get one only with
`rotate_with_addon`.

## Data masking

A copy of production data (a preview's `backup` data, an
[environment copy](/guide/concepts) with `data`, a clone) should not
carry personal data into less protected places. A database's `masking`
lists rules; every copy *made from* that database runs them after its
restore, in the copy, before it is marked done:

```json
"masking": [
  {"table": "users", "column": "email", "rule": "email"},
  {"table": "users", "column": "full_name", "rule": "name"},
  {"table": "users", "column": "phone", "rule": "phone"},
  {"table": "users", "column": "password_hash", "rule": "fixed:x"},
  {"table": "billing.cards", "column": "last4", "rule": "null"},
  {"table": "audit_log", "rule": "truncate"}
]
```

| Rule | What the column gets |
| --- | --- |
| `null` | NULL |
| `fixed:<value>` | the value (non-null rows) |
| `email` | `user+<10 hex>@example.com` |
| `hash` | the MD5 of the value |
| `name` | `Person <6 HEX>` |
| `phone` | `+1555` and 7 digits |
| `truncate` | the table is emptied (no column; postgres `TRUNCATE … CASCADE`, mysql/mariadb `DELETE`) |

- Postgres, MySQL and MariaDB; at most 200 rules, one per column. The
  table is `name` or `schema.name`.
- The values are derived from the original (MD5), so the same email masks
  to the same address in every table: joins on it and uniqueness mostly
  survive. NULLs stay NULL.
- All rules run in one transaction as the database's superuser (mysql and
  mariadb with foreign key checks off); a failing rule (an unknown column
  after a migration) rolls the whole masking back and the fill is
  `failed`, with the error, so an unmasked copy is never reported done.
- The rules belong to the source database and apply to copies of it, not
  to the database itself. A preview's copy shows the status `masking` and
  then how many rules ran.
- **Check** (`POST /api/addons/{id}/masking/check`, the button in the form)
  counts the rows each rule would touch in the database itself, without
  changing anything, and warns about tables or columns that do not exist.
- A clone with masking: restoring another database's backup (the Backups
  tab, *Mask the data after the restore*, or `{"snapshot", "from",
  "mask": true}`) runs the source's rules after the restore. The page then
  shows it like a preview's fill.

While the restore runs, the copy's apps may already read the restored,
not yet masked rows (for minutes on a large database). Apps that send
email or call out on startup should wait for the fill, or the copy's
data should come from a seed instead.

Dumps (`flotila addon dump`) of a database with rules are masked by default;
see [Masked dumps](/guide/database-backups#masked-dumps).

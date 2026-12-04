# Outpost Hub

A lightweight, self-hosted dashboard for the services on your home network.
Outpost Hub asks [Caddy](https://caddyserver.com)'s admin API which sites it
serves and shows them as a grouped card grid. You arrange it in the browser,
and the arrangement is kept in a single SQLite file, `dashboard.db`.

- Single static binary: templates, CSS and icons are embedded with `embed.FS`.
- Four dependencies outside the standard library: `pelletier/go-toml/v2`,
  `golang.org/x/image` for decoding WebP and resizing icons,
  `golang.org/x/crypto` for bcrypt password hashing, and
  [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite), a pure-Go
  SQLite, so it still builds with `CGO_ENABLED=0` and needs no database
  server.
- Config edits apply live (the file is polled every 2s, or send `SIGHUP`).
  An invalid edit is logged and the previous config stays in use.
- Light and dark themes, phone-friendly layout, live search (press `/`).
- **Edit** mode in the browser, behind an admin password: rename and
  reorder groups, rename and move cards, change icons, and hide or restore
  cards. The **Admin panel** changes the dashboard title and downloads or
  restores backups.

## Run

```bash
go build -o outpost-hub ./cmd/server
```

```bash
./outpost-hub --port 8080 --config ./config.toml --caddy-api http://localhost:2019
```

If `config.toml` doesn't exist yet, a commented default is written.
`dashboard.db` and the `icons/` folder are created next to it.

### Docker

```bash
docker compose -f docker/compose.yaml up -d --build
```

See [`docker/README.md`](docker/README.md) for config storage and
connecting to Caddy's admin API from a container.

| Flag | Env | Default | |
|---|---|---|---|
| `--port` | `OUTPOST_PORT` | `8080` | HTTP port |
| `--addr` | `OUTPOST_ADDR` | all interfaces | Listen address |
| `--config` | `OUTPOST_CONFIG` | `config.toml` | Config file path |
| `--caddy-api` | `OUTPOST_CADDY_API` | from config | Caddy admin API, `http://host:port` or `unix:///path.sock`; seeds the Admin panel setting (see [Caddy connection](#caddy-connection)) |
| `--debug` | `OUTPOST_DEBUG` | off | Log each request |
| | `OUTPOST_ADMIN_PASSWORD_HASH` | none | Optional bcrypt hash of the admin password, instead of creating it in the browser (see [Signing in](#signing-in)) |
| | `OUTPOST_ADMIN_PASSWORD` | none | Optional plain admin password, used if no hash is set |

Flags take precedence over environment variables, and both take precedence
over the config file.

## Endpoints

- `GET /`: the dashboard
- `GET /api/services`: the same data as JSON
- `GET /api/layout`, `PUT /api/layout`: used by Edit mode (see below)
- `POST /api/icons`: icon upload (see below); `GET /icons/<file>` serves icons
- `PUT /api/settings`: the Admin panel's General tab (title, Caddy admin
  endpoint, animations)
- `GET /api/admin/caddy/status`: checks the saved Caddy endpoint now;
  `POST /api/admin/caddy/test`: checks an address without saving it
- `GET /api/backup`, `POST /api/restore`: the Admin panel's Backup & Restore
- `GET /api/auth/status`, `POST /api/auth/login`, `POST /api/auth/logout`
- `POST /api/auth/setup`: creates the admin password on first start
- `PUT /api/auth/password`: changes it (signed in, needs the current one)

- `GET /rive/badge.riv` and `GET /rive/canvas-lite-<version>/…`: the
  animated badge and the Rive runtime (see [Animations](#animations))
- `GET /healthz`: liveness check (`{"status":"ok"}`)

Everything that changes the dashboard, the editor's data (`/api/layout`),
the Caddy connection endpoints and backups need a signed-in session; without one these return `401`. The
dashboard, `/api/services` and `/healthz` stay public.

## Where settings live

Two files in the same folder (`/data` in Docker):

- **`dashboard.db`**, a SQLite database, holds the dashboard: the title,
  group order, default group, `show_unconfigured`, and for each card its
  name, group, position, icon, description, link and whether it's hidden.
  Edit mode and the Admin panel write here. Tables:
  - `settings`: one row with `title`, `group_order` (a JSON list),
    `default_group`, `show_unconfigured`, `caddy_admin_url`, `enable_rive`.
  - `services`: one row per host with `host` (the key), `name`,
    `group_name`, `sort_order`, `icon`, `description`, `url`, `hidden`.
- **`config.toml`** holds how the server runs: `icon_base_url`, `refresh_seconds` and the optional `[auth]` password
  hash. Edits apply live.

**Moving from an older version:** the first time `dashboard.db` doesn't
exist, Outpost Hub creates it and imports `title`, `[defaults]` and
`[services]` from `config.toml`. After that, the database is what counts:
changing `title`, `group_order`, `default_group` or `show_unconfigured`, or
an existing `[services]` entry, in `config.toml` has no effect. One thing
still works by hand: a host listed under `[services]` that the database
doesn't have yet is added (at startup and whenever `config.toml` changes),
so you can still add a link that Caddy doesn't serve:

```toml
[services."router"]
name = "Router"
url = "http://192.168.1.1"
```

The tables are created at startup. The database uses a single connection
with a 5-second busy timeout, so it's safe to inspect with the `sqlite3`
tool while the server runs.

## Configuration

See [`config.example.toml`](config.example.toml). Keys under `[services."…"]`
are the hostnames Caddy serves; they're matched case-insensitively. They
seed the dashboard database as described above.

| Key | Meaning |
|---|---|
| `name`, `group`, `description` | Card text. Default name comes from the host (`home-assistant.lan` → "Home Assistant"). |
| `icon` | One of:<br>• an uploaded icon (`/icons/<file>.png`, see [Custom icons](#custom-icons))<br>• a bundled icon (`home`, `router`, `server`, `media`, `files`)<br>• a [dashboard-icons](https://github.com/homarr-labs/dashboard-icons) name loaded from `icon_base_url`<br>• a full URL<br>If an icon fails to load, the card shows a letter badge. |
| `hidden` | `true` removes the host from the dashboard. |
| `url` | Overrides the link. An entry with a `url` is shown even if Caddy doesn't serve the host, so you can add any link. |
| `order` | Sorts cards within a group (lower first, then by name). |

`[defaults]` holds the global settings:
- `default_group`
- `show_unconfigured`: show hosts that have no `[services]` entry
- `group_order`
- `icon_base_url`: set it to `""` to never load icons from outside your network
- `refresh_seconds`: how long the host list from Caddy is cached

Unknown keys are rejected, so typos show up in the log instead of being ignored.

## Signing in

Editing needs the admin password. Clicking **Edit** while signed out asks
for it. After you sign in, the header also shows **Admin panel** and
**Sign out**.

**First start:** open the dashboard in a browser and you're asked to
create the admin password (at least 8 characters). Its bcrypt hash is
stored in `dashboard.db`, and you're signed in straight away. **Whoever
does this first becomes the admin**, so do it before making the dashboard
reachable from the internet. Once a password exists, setup is refused.
"Not now" closes the prompt; it comes back on the next visit, or when you
click **Edit**.

Change it later in **Admin panel → General → Admin password**. You need
the current password, and every other browser is signed out. The password
is never part of a backup, and restoring a backup keeps the current one.

You can also set the password from outside instead. The first one found
wins, and then the browser setup and the change form are turned off (the
Admin panel says where the password is set):

1. **`OUTPOST_ADMIN_PASSWORD_HASH`**, a bcrypt hash. Make one with the
   built-in command, which reads the password from standard input:

   ```bash
   ./outpost-hub hash-password
   ```

   In Docker: `docker run --rm -i outpost-hub hash-password`. Hashes
   contain `$`, so in a `.env` file wrap the value in single quotes.
2. **`OUTPOST_ADMIN_PASSWORD`**, the plain password. It's hashed at startup
   and kept only in memory.
3. **`password_hash`** under `[auth]` in `config.toml`. Changing it there
   takes effect without a restart.

**Forgot the password?** Start the server once with
`OUTPOST_ADMIN_PASSWORD` set to a temporary password and sign in with it.
To go back to a password kept in the database, which you can change in the
browser, remove the variable and restart: the one saved in `dashboard.db`
applies again. If there's no saved one, or you've forgotten it too, delete
the `admin` table's row with the `sqlite3` tool while the server is
stopped, and you'll be asked to create a new one:

```bash
sqlite3 /path/to/dashboard.db 'DELETE FROM admin'
```

How sessions work:

- **Cookie:** signing in sets an `HttpOnly`, `SameSite=Lax` cookie, marked
  `Secure` when the request came over HTTPS.
- **Length:** a session lasts 7 days.
- **Restarts and password changes:** sessions are kept in memory, so
  restarting the server signs everyone out. Changing the password signs
  out everyone except the browser that changed it.
- **Wrong passwords:** they all get the same message. After 5 in a row
  from the same address, you have to wait 30 seconds, and the wait doubles
  with each further miss, up to 15 minutes. Behind a reverse proxy all
  visitors share the proxy's address, so the wait applies to everyone.

## Admin panel

The Admin panel has two tabs.

**General** sets the dashboard title. Saving updates the header right away.
Changing the title in the middle of an Edit session doesn't block saving
that session. It also has the [animations](#animations) switch and the
Caddy connection, below.

### Animations

**Enable interactive Rive animations** in the General tab turns the logo
in the header into a small animated badge, made with
[Rive](https://rive.app): every few seconds a soft ring pings out from it,
it lifts when you point at it, and it turns amber while Caddy can't be
reached. It's **off by default** and saved in `dashboard.db` (backups
include it).

- **Off:** the page is exactly as before: no animation script, runtime or
  canvas, and nothing extra is downloaded.
- **On:** the page also loads a small script, `motion.js`. Once the page has
  loaded and the browser is idle, it downloads the badge and the Rive
  runtime (about 0.5 MB of JavaScript and 0.9 MB of WebAssembly, cached by
  the browser) and draws the badge over the logo. The logo stays
  underneath at the same size, so nothing on the page moves. If anything
  fails, the logo just stays.
- **Each visitor can opt out:** a footer switch, **Animations: On/Off**,
  turns them off on that device (remembered in the browser). Devices set
  to *reduce motion* never load the animation, and the switch says why.
  Either way the Rive runtime isn't downloaded at all.

The runtime is served by Outpost Hub itself (no CDN, works offline); see
[`web/rive/runtime/README.md`](web/rive/runtime/README.md). While
animations are on, the page's Content-Security-Policy allows
`'wasm-unsafe-eval'`, which WebAssembly needs; it doesn't otherwise.

**Your own animation:** put a `.riv` file at `assets/badge.riv` in the data
folder (`/data/assets/badge.riv` in Docker) and it replaces the built-in
badge; no restart needed. It's drawn in a 48×48 px area centred on the
32×32 logo. Outpost Hub plays the state machine named `status` (or the
file's first state machine, or its first animation) and sets its boolean
inputs `hover` and `warning` if it has them. The built-in badge is made by
`go run ./tools/rivgen` from code you can read.

### Caddy connection

The General tab shows where Outpost Hub reads Caddy's admin API, and
whether that works right now:

- **Connected • 7 services discovered** (green): the admin API answered
  with its config.
- **Not connected** (amber): with the reason, e.g. `connection refused`,
  `socket not found`, `permission denied`, `403 host not allowed` or
  `timeout`, and a hint about what to check.

The status is checked each time you open the panel. **Test connection**
checks the address in the box without saving it. **Save endpoint** saves
it and switches discovery over immediately, no restart needed; the
dashboard refreshes when you close the panel. An address that can't be
reached is still saved (Caddy may just be down), but one that isn't a
valid address is refused.

Two kinds of address work:

- a **TCP URL**, `http://caddy:2019` (or `https://…`);
- a **Unix socket**, `unix:///run/caddy/admin.sock` (`unix:/run/…` also
  works). Outpost Hub needs read and write permission on the socket file
  (see [`docker/README.md`](docker/README.md#c-a-unix-socket)).

Outpost Hub only ever sends `GET` requests to the admin API; it never
changes Caddy's config. Only signed-in users can see, test or change the
address.

**Where the address comes from.** It's saved in `dashboard.db`, so changes
made in the panel survive restarts. `--caddy-api` / `OUTPOST_CADDY_API`,
or else `caddy_admin_url` in `config.toml`, *seeds* it: the seed is used
when the database is created, and again whenever the seed itself changes
(e.g. you edit the env var and restart). Starting again with the same seed
keeps whatever you saved in the panel. A backup includes the address, and
restoring one switches to it.

**Backup & Restore:**

- **Download backup** saves a copy of `dashboard.db`, named like
  `outpost-hub-backup-2026-12-04-141722.db`. It's made with SQLite's
  `VACUUM INTO` while the server keeps running, so it's always consistent.
  The temporary copy in the data folder is deleted once it's sent. A
  backup doesn't include uploaded icon images or `config.toml`; to keep
  those too, back up the whole data folder.
- **Restore** uploads a backup (at most 32 MB) and replaces the current
  dashboard with it, after a warning and a confirmation. The file is
  checked first: it must be a SQLite database, pass `PRAGMA
  integrity_check`, and be an Outpost Hub database with valid settings. If
  any check fails, you get a message saying why and nothing changes.
  Otherwise the page reloads with the restored dashboard. The database
  that was replaced is kept as `dashboard.db.pre-restore` until the next
  restore.
- After a restore, any Edit session open in another tab can't be saved;
  reload it. Cards whose uploaded icon no longer exists show a letter badge.

**Sign out** is in the header, and also in the Admin panel while you're
editing. Signing out leaves edit mode, asking first if there are unsaved
changes.

## Edit mode

Click **Edit** at the top right (you'll be asked to sign in first). While
editing, cards don't open their links. In edit mode you can:

- **Rename a group** by typing in its name box. Every service in that group
  moves with it, including hidden ones and ones Caddy isn't reporting right
  now. Renaming the default group also updates `default_group`.
- **Reorder groups** with the ↑ ↓ buttons next to each group name.
- **Move a card** with its ↑ ↓ buttons, its group menu, or by dragging it.
  All of these work with the keyboard except dragging. **+ Add group** makes
  a new group.
- **Hide a card** with **Hide**. **Show hidden** lists hidden cards, plus
  hosts kept off the dashboard by `show_unconfigured = false`. **Unhide**
  puts a card back in the chosen group.

- **Rename a card** by typing in its name box. Clear the box to go back
  to the name made from the address (`home-assistant.lan` → "Home
  Assistant").
- **Change a card's icon** by clicking the icon (see below).

**Save changes** writes everything at once. **Cancel** (or Esc) discards
your edits.

What a save writes, in one database transaction: the group order and, for
each card, its group, position (10, 20, 30…), whether it's hidden, and its
name or icon if you changed them.

What can go wrong:

- **Someone changed the dashboard in the meantime:** if another tab saved,
  or a backup was restored, after you clicked Edit, the save is refused and
  you're asked to reload. Nothing is overwritten.
- **The write fails:** the error is shown and nothing changes.

### Custom icons

In Edit mode, click a card's icon to open the icon dialog, then choose an
image. **Recommended: 96×96 px square, PNG or WebP** (JPG and GIF also
work, up to 5 MB).

- **Processing:** the server shrinks the image to fit 96×96, keeping its
  shape and transparency, and saves it as a PNG of a few KB. Smaller images
  keep their size; nothing is enlarged. Metadata is dropped, and for a GIF
  only the first frame is used.
- **Saving:** the dialog shows the processed result. **Use this icon**
  applies it, and **Save changes** stores it as the card's icon,
  `/icons/<name>-<hash>.png`. **Remove icon** clears a card's icon,
  so it shows a letter badge.
- **Where files go:** icons are stored in an `icons/` folder next to
  `dashboard.db` (`/data/icons` in Docker).
- **Caching:** each file name includes a hash of its content, so browsers
  can cache icons forever and a replaced icon shows up immediately.
- **Cleanup:** uploads no service uses any more are deleted on a later save,
  once they're an hour old.

You can also put your own files in the `icons/` folder and reference them
as `icon = "/icons/myicon.svg"`. Names may use only `a-z`, `0-9`, `-` and
`_`, with a `.png`, `.webp`, `.jpg`, `.gif`, `.svg` or `.ico` extension.
Cleanup never deletes these files.

### How discovery works

Outpost Hub reads `GET /config/apps/http/servers` from the admin API. It
collects the hosts in each route's `host` matchers, including nested
`subroute` handlers, and skips wildcards and placeholders. The link scheme
comes from the server's listen address: `:443` gives `https`, `:80` gives
`http`, and other ports are added to the URL. If Caddy can't be reached, the
last known list is shown with a warning banner.

## Layout

```
cmd/server/        entry point: flags/env, wiring, graceful shutdown, config watcher
internal/config/   TOML schema, thread-safe store, default file, atomic writes
internal/store/    SQLite dashboard database: schema, import, backup, restore
internal/caddy/    admin API client, cached host discovery
internal/service/  merges discovered hosts with overrides, groups and sorts
internal/server/   net/http routes, templates, JSON API, health check
web/               embedded templates, CSS, JS and icons
web/rive/          the animated badge (outpost.riv) and the vendored Rive runtime
tools/rivgen/      generates web/rive/outpost.riv
```

# Outpost Hub

A lightweight, self-hosted dashboard for the services on your home network.
Outpost Hub asks [Caddy](https://caddyserver.com)'s admin API which sites it
serves and shows them as a grouped card grid. A small `config.toml` sets each
card's name, group, icon and description, or hides it.

- Single static binary: templates, CSS and icons are embedded with `embed.FS`.
- Two dependencies outside the standard library: `pelletier/go-toml/v2`,
  and `golang.org/x/image` for decoding WebP and resizing icons.
- Config edits apply live (the file is polled every 2s, or send `SIGHUP`).
  An invalid edit is logged and the previous config stays in use.
- Light and dark themes, phone-friendly layout, live search (press `/`).
- **Edit** mode in the browser: rename and reorder groups, move cards
  between groups, and hide or restore cards. Changes are saved to
  `config.toml`.

## Run

```bash
go build -o outpost-hub ./cmd/server
```

```bash
./outpost-hub --port 8080 --config ./config.toml --caddy-api http://localhost:2019
```

If `config.toml` doesn't exist yet, a commented default is written.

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
| `--caddy-api` | `OUTPOST_CADDY_API` | from config | Overrides `caddy_admin_url` |
| `--debug` | `OUTPOST_DEBUG` | off | Log each request |

Flags take precedence over environment variables, and both take precedence
over the config file.

## Endpoints

- `GET /`: the dashboard
- `GET /api/services`: the same data as JSON
- `GET /api/layout`, `PUT /api/layout`: used by Edit mode (see below)
- `POST /api/icons`: icon upload (see below); `GET /icons/<file>` serves icons
- `GET /healthz`: liveness check (`{"status":"ok"}`)

## Configuration

See [`config.example.toml`](config.example.toml). Keys under `[services."…"]`
are the hostnames Caddy serves; they're matched case-insensitively.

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

## Edit mode

Click **Edit** at the top right. While editing, cards don't open their links.
In edit mode you can:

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

- **Change a card's icon** by clicking the icon (see below).

**Save changes** writes everything at once. **Cancel** (or Esc) discards
your edits.

What a save writes:

- `group_order` and, for each card, `group`, `order` (10, 20, 30…) and
  `hidden`.
- The file is written atomically, and the previous version is kept as
  `config.toml.bak`.
- **Comments in `config.toml` are not kept** when Edit mode saves.

What can go wrong:

- **Someone changed the file in the meantime:** if `config.toml` was edited
  by hand after you clicked Edit, the save is refused and you're asked to
  reload. Nothing is overwritten.
- **The disk write fails:** the error is shown and nothing changes.

**Who can edit:** there's no login. Anyone who can open the dashboard can
change its layout. The server refuses edit requests that come from other
websites, but if your network has guests, protect the two editing
requests, `PUT /api/layout` and `POST /api/icons` (icon uploads), with
authentication in Caddy, for example:

```caddyfile
home.example.lan {
	@edit {
		method PUT POST
		path /api/layout /api/icons
	}
	basic_auth @edit {
		admin <hash from `caddy hash-password`>
	}
	reverse_proxy outpost-hub:8080
}
```

### Custom icons

In Edit mode, click a card's icon to open the icon dialog, then choose an
image. **Recommended: 96×96 px square, PNG or WebP** (JPG and GIF also
work, up to 5 MB).

- **Processing:** the server shrinks the image to fit 96×96, keeping its
  shape and transparency, and saves it as a PNG of a few KB. Smaller images
  keep their size; nothing is enlarged. Metadata is dropped, and for a GIF
  only the first frame is used.
- **Saving:** the dialog shows the processed result. **Use this icon**
  applies it, and **Save changes** writes it to `config.toml` as
  `icon = "/icons/<name>-<hash>.png"`. **Remove icon** clears a card's icon,
  so it shows a letter badge.
- **Where files go:** icons are stored in an `icons/` folder next to
  `config.toml` (`/data/icons` in Docker).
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
internal/caddy/    admin API client, cached host discovery
internal/service/  merges discovered hosts with overrides, groups and sorts
internal/server/   net/http routes, templates, JSON API, health check
web/               embedded templates, CSS, JS and icons
```

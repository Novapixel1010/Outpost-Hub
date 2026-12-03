# Outpost Hub

A lightweight, self-hosted dashboard for the services on your home network.
Outpost Hub asks [Caddy](https://caddyserver.com)'s admin API which sites it
serves and shows them as a grouped card grid. A small `config.toml` sets each
card's name, group, icon and description, or hides it.

- Single static binary: templates, CSS and icons are embedded with `embed.FS`.
- One dependency outside the standard library (`pelletier/go-toml/v2`).
- Config edits apply live (the file is polled every 2s, or send `SIGHUP`).
  An invalid edit is logged and the previous config stays in use.
- Light and dark themes, phone-friendly layout, live search (press `/`).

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
- `GET /healthz`: liveness check (`{"status":"ok"}`)

## Configuration

See [`config.example.toml`](config.example.toml). Keys under `[services."…"]`
are the hostnames Caddy serves; they're matched case-insensitively.

| Key | Meaning |
|---|---|
| `name`, `group`, `description` | Card text. Default name comes from the host (`home-assistant.lan` → "Home Assistant"). |
| `icon` | A bundled icon (`home`, `router`, `server`, `media`, `files`), a [dashboard-icons](https://github.com/homarr-labs/dashboard-icons) name loaded from `icon_base_url`, or a full URL. If an icon fails to load, the card shows a letter badge. |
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

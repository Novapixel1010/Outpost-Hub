# Running Outpost Hub in Docker

All commands are run from the **repository root**.

```bash
docker compose -f docker/compose.yaml up -d --build
```

Open `http://<docker-host>:8080`. To use another host port, set
`OUTPOST_HOST_PORT=9000` in the environment or a `.env` file next to
`compose.yaml`.

To build only the image:

```bash
docker build -f docker/Dockerfile --build-arg VERSION=v0.1.0 -t outpost-hub .
```

## The image

- Two stages. A `golang` builder compiles a static binary (`CGO_ENABLED=0`)
  with the templates, CSS and icons embedded. The binary is copied into
  `gcr.io/distroless/static-debian12:nonroot`, which has CA certificates
  but no shell or package manager. The image is about 26 MB. SQLite is
  compiled in (pure Go), so there's no database container.
- Runs as the non-root user `65532:65532`.
- Settings: `OUTPOST_PORT=8080` and `OUTPOST_CONFIG=/data/config.toml`.
  Every flag and `OUTPOST_*` variable from the main README works.
- `compose.yaml` also makes the root filesystem read-only, drops all Linux
  capabilities and sets `no-new-privileges`. The app only writes to `/data`.

## Setting the admin password

After `docker compose -f docker/compose.yaml up -d`, open the dashboard in a
browser. You're asked to create the admin password, and you're signed in.
**Whoever does this first becomes the admin**, so do it before Caddy makes
the dashboard reachable from the internet. Change it later in **Admin
panel → General**.

The image has no shell, so `docker exec -it outpost-hub sh` doesn't work,
and you don't need it.

**Setting the password in the compose file instead** (it then can't be
changed in the browser):

1. Make a hash. This runs Outpost Hub's own command, not a shell; type the
   password and press Enter:

   ```bash
   docker run --rm -i outpost-hub hash-password
   ```

2. Put the hash in `docker/.env`, in **single quotes** so Compose doesn't
   treat the `$` signs in it as variables:

   ```bash
   OUTPOST_ADMIN_PASSWORD_HASH='$2a$10$...'
   ```

   `docker/.env` is in `.gitignore`.
3. Restart with `docker compose -f docker/compose.yaml up -d`.

## Where data lives

`compose.yaml` mounts a named volume, `outpost-data`, at `/data`:

- `config.toml`: written with comments on the first start. Edits are picked
  up without a restart.
- `dashboard.db`: the dashboard's title, groups and cards, including the
  custom cards added in Edit mode (SQLite), created
  on the first start from `config.toml`. With the Donetick add-on set up it also
  holds its API token, as do backups made in the Admin panel: keep them
  private.
- `icons/`: icons uploaded in Edit mode.
- `themes/`: one folder per theme (`theme.css`, optional `theme.json`,
  images and fonts). The built-in ones are added on start when missing and
  updated by new releases only while unedited, so you can edit them here; themes uploaded in the
  Admin panel land here too (see *Themes* in the main README).
- `rive/`: card animations (`.riv`) uploaded in Edit mode (✨). Uploading a
  file with the same name replaces it on every card using it; you can also
  copy files in here directly (lower-case letters, digits, `-` and `_`,
  ending in `.riv`) and pick them in Edit mode.
- `assets/badge.riv` (optional): your own header animation, used when
  animations are enabled (see *Animations* in the main README). To add one
  from the current folder:

  ```bash
  docker run --rm -v docker_outpost-data:/data -v "$PWD":/in alpine sh -c 'mkdir -p /data/assets && cp /in/badge.riv /data/assets/'
  ```

Everything survives `docker compose down`; only `down -v` deletes it.
Temporary files for backups and restores are also written to `/data` (the
rest of the filesystem is read-only) and removed straight away.

To keep everything, including icons, copy the whole volume, for example:

```bash
docker run --rm -v docker_outpost-data:/data -v "$PWD":/out alpine tar czf /out/outpost-data.tgz -C /data .
```

For just the dashboard, use **Admin panel → Backup & Restore** instead
(it keeps which theme and animations are chosen, but not the uploaded
icon, theme and `.riv` files themselves).

Edit `config.toml` in place, for example:

```bash
docker run --rm -it -v docker_outpost-data:/data alpine vi /data/config.toml
```

The volume name gets the compose project name as a prefix (`docker_` by
default); `docker volume ls` shows the exact name.

**Prefer a host folder?** Replace the volume line with
`- ./data:/data` and give the folder to the container user first:

```bash
mkdir -p docker/data && sudo chown 65532:65532 docker/data
```

Without the `chown`, the first start fails with
`write default config: … permission denied`. Mount the **folder**, not
single files: a restore swaps `dashboard.db` by renaming a new file over
it, and SQLite needs to create its journal file next to the database.

## Connecting to Caddy's admin API

Inside the container, `localhost` is the container itself, so the default
`http://localhost:2019` can't reach Caddy. Point `OUTPOST_CADDY_API` at
Caddy instead, or set it later in the Admin panel's General tab, which also
shows whether the connection works. `OUTPOST_CADDY_API` is applied on first
start and whenever you change it; otherwise the address saved in the panel
is kept across restarts. Use one of these setups.

Caddy's admin API has **no authentication** and can change Caddy's whole
config. Never publish port 2019 to your LAN or the internet. Only expose it
where Outpost Hub can reach it.

### A. Caddy runs on the Docker host (the default)

`compose.yaml` maps `host.docker.internal` to the host through
`extra_hosts: host-gateway` and uses `http://host.docker.internal:2019`.

Caddy's admin API listens on `localhost:2019` by default, which containers
can't reach. Make it listen on the Docker bridge address in the Caddyfile's
global options:

```caddyfile
{
	admin 172.17.0.1:2019
}
```

`172.17.0.1` is the usual address of `docker0`; check yours with
`ip -4 addr show docker0`. Caddy must start after Docker for that address to
exist. You can use `admin 0.0.0.0:2019` instead, but then you must block
port 2019 from other machines with your firewall.

### B. Caddy runs in a container

Put both containers on the same Docker network and use Caddy's container
name:

1. Make Caddy's admin API listen on its container network:

   ```caddyfile
   {
   	admin :2019
   }
   ```

   Don't add `2019` to Caddy's `ports:`; the shared network is enough.
2. Make sure Caddy is on a named network, e.g. `docker network create caddy`,
   and attach Caddy's container to it.
3. In `docker/compose.yaml`, uncomment both `networks` sections and start
   Outpost Hub with the container's address:

   ```bash
   OUTPOST_CADDY_API=http://caddy:2019 docker compose -f docker/compose.yaml up -d
   ```

   (Or put `OUTPOST_CADDY_API=http://caddy:2019` in `docker/.env`.)

### C. A Unix socket

Caddy can serve its admin API on a Unix socket instead of a port, so
nothing on the network can reach it. Share the socket's **folder** with
Outpost Hub:

1. In the Caddyfile:

   ```caddyfile
   {
   	admin unix//run/caddy/admin.sock|0660
   }
   ```

2. Mount that folder into both containers (or, for Caddy on the host, into
   Outpost Hub), e.g. in `docker/compose.yaml`:

   ```yaml
       volumes:
         - /run/caddy:/run/caddy
   ```

   Mount the folder, not the socket file: Caddy recreates the socket when it
   restarts, and a file mount would keep pointing at the old one.
3. Use `OUTPOST_CADDY_API=unix:///run/caddy/admin.sock`, or enter it in the
   Admin panel.

Outpost Hub runs as user `65532`, so it needs read and write permission on
the socket, and permission to enter its folder (`x`). Either add
`group_add: ["<gid of the socket>"]` to the `outpost-hub` service and keep
the socket mode `0660`, or make the socket `0666` if only these containers
can see the folder. Otherwise the panel shows `permission denied`.

### Checking the connection

Sign in and open the Admin panel: the General tab shows **Connected** with
the number of services found, or **Not connected** with the reason, and
**Test connection** tries an address without saving it.

If Outpost Hub can't reach Caddy, the dashboard also shows a "Couldn't reach Caddy"
banner with the error. `/api/services` also includes it as `warning`. Common
causes:

- `connection refused`: Caddy's admin API is still on `localhost`.
- `no such host`: the containers aren't on the same network.
- `403 host not allowed`: Caddy's admin `origins` setting rejects the
  request. Add the address Outpost Hub uses, e.g. `origins caddy:2019`.
- `socket not found`: the socket's folder isn't mounted, or the path is
  wrong.
- `permission denied`: see the socket permissions above.

There's no Docker `HEALTHCHECK` because the distroless image has no shell or
curl. `GET /healthz` is there for an external monitor or a reverse proxy.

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
  but no shell or package manager. The image is about 20 MB.
- Runs as the non-root user `65532:65532`.
- Settings: `OUTPOST_PORT=8080` and `OUTPOST_CONFIG=/data/config.toml`.
  Every flag and `OUTPOST_*` variable from the main README works.
- `compose.yaml` also makes the root filesystem read-only, drops all Linux
  capabilities and sets `no-new-privileges`. The app only writes to `/data`.

## Setting the admin password

Editing is locked until an admin password is set:

1. Make a hash. Type the password and press Enter:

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

## Where config.toml lives

`compose.yaml` mounts a named volume, `outpost-data`, at `/data`. On the
first start Outpost Hub writes a commented default `config.toml` there.
Icons uploaded in Edit mode are stored in `/data/icons`. Edits
are picked up without a restart. The file survives `docker compose down`;
only `down -v` deletes it.

Edit it in place, for example:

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
`config.toml` on its own: config saves replace the file by renaming a temp
file over it, and that can't work on a single bind-mounted file.

## Connecting to Caddy's admin API

Inside the container, `localhost` is the container itself, so the default
`http://localhost:2019` can't reach Caddy. Point `OUTPOST_CADDY_API` at
Caddy instead; it overrides `caddy_admin_url` in `config.toml`. Use one of
these setups.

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

### Checking the connection

If Outpost Hub can't reach Caddy, the dashboard shows a "Couldn't reach Caddy"
banner with the error. `/api/services` also includes it as `warning`. Common
causes:

- `connection refused`: Caddy's admin API is still on `localhost`.
- `no such host`: the containers aren't on the same network.
- `403 Forbidden`: Caddy's admin `origins` setting rejects the request. Add
  the address Outpost Hub uses, e.g. `origins caddy:2019`.

There's no Docker `HEALTHCHECK` because the distroless image has no shell or
curl. `GET /healthz` is there for an external monitor or a reverse proxy.

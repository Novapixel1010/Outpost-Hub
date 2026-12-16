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
  reorder groups, rename and move cards, change icons, give cards Rive
  animations, and hide or restore cards. The **Admin panel** changes the
  dashboard title, the theme and animations, and downloads or restores
  backups.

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
| | `OUTPOST_OPEN_METEO_URL` | `https://api.open-meteo.com` | A self-hosted Open-Meteo for the Big Screen's weather (`/v1/forecast` is added) |
| | `OUTPOST_OPEN_METEO_GEOCODING_URL` | `https://geocoding-api.open-meteo.com` | A self-hosted Open-Meteo geocoder for the weather place lookup (`/v1/search` is added) |

Flags take precedence over environment variables, and both take precedence
over the config file.

## Endpoints

- `GET /`: the dashboard
- `GET /api/services`: the same data as JSON
- `GET /api/layout`, `PUT /api/layout`: used by Edit mode (see below)
- `GET /api/cards`: lists the custom cards (hidden ones too);
  `POST /api/cards`: adds one; `PUT /api/cards/<id>`: replaces one;
  `DELETE /api/cards/<id>`: deletes one (see [Custom cards](#custom-cards)).
  The JSON fields are `title` and `url` (required), `group`, `icon`,
  `description`, `hidden`, and optionally `order` and `version` (the
  dashboard version you started from; `DELETE` takes it as `?version=`).
  A stale version gets `409`, bad input `400`, an unknown id `404`
- `POST /api/icons`: icon upload (see below); `GET /icons/<file>` serves icons
- `PUT /api/settings`: the Admin panel's General and Theme tabs (`title`,
  `caddy_admin_url`, `theme`, `snow_enabled`, `enable_rive`, `rive_theme`,
  `rive_loop`: `visible`, `always`, `hover`, `disabled`, or `""` to follow
  the theme);
  a theme that isn't installed gets a `400` listing the installed ones, and
  `snow_enabled` takes `true`, `false` or `null` (follow the theme)
- `GET /api/addons`: the Add-ons tab's settings and the list of add-ons
  (for Donetick, only whether a token is saved, never the token);
  `PUT /api/addons` (or `POST`): saves them (`clock_enabled`;
  `clock_format`: `auto`, `12h` or `24h`; `donetick_enabled`;
  `donetick_url`; `donetick_token`, where leaving it out keeps the saved
  one and `""` removes it). With Donetick on, the answer includes
  `donetick_check`, the result of asking Donetick right away. Calendar
  sync uses `calendar_sync_enabled`, `calendar_url` and `calendar_api_key`
  (kept or removed like the Donetick token; `GET` only says
  `calendar_api_key_set`), and with it on the answer includes
  `calendar_check`
- `GET /api/tabs`: the [Tabs](#tabs) add-on: `{"version", "enabled",
  "default_tab", "tabs": [{"id", "name", "system", "cards"}]}`;
  `PUT /api/tabs`: changes it. Every field is optional: `enabled`,
  `default_tab` (a tab id), `tabs` (the complete list in order: existing
  tabs as `{"id", "name"}`, new ones as `{"name"}`; a custom tab left out is
  removed) and `version` (a stale one gets `409`). Bad input gets `400`.
  Both need the admin session (`401` otherwise). In `PUT /api/layout`,
  `"tabs": {"<host or custom/id>": "<tab id>"}` moves cards to other tabs,
  and `POST /api/cards` takes a `tab`
- `GET /api/addons/calendar?month=YYYY-MM&tz=Area/City`: one month of
  events from BeaconCal by local date, for the Time & Date calendar (see
  [Add-ons](#admin-panel)); `month` defaults to the current one, and
  `offset` (minutes east of UTC) can stand in for `tz`. The answer is
  `{"month", "tz", "days": {"2026-12-05": [{"title", "time", "all_day",
  "start", "end", "part"}]}, "status": "ok"|"error", "error"}`. It's public
  like the dashboard, but `404` while calendar sync is off, and it never
  contains the API key
- `GET /api/search?q=…`: searches the Linkding bookmarks (see
  [Linkding search](#admin-panel)). The answer is `{"query", "source"
  (the display name), "count", "results": [{"id", "url", "title",
  "description", "notes", "tags"}], "status": "ok"|"error", "error"}`.
  Public like the dashboard, but `404` while Linkding search is off; it
  never contains the token or Linkding's address. The Add-ons settings
  above take `linkding_enabled`, `linkding_url`, `linkding_name` (`""`
  for *Linkding*) and `linkding_token` (kept or removed like the
  Donetick token), and answer `linkding_check` when it's on
- `GET /big-screen`: the [Big Screen](#big-screen) family wall display
  (open to its trusted networks while it's on, a `404` page while it's
  off; see [Trusted networks](#trusted-networks))
- `GET /api/big-screen/settings`, `PUT /api/big-screen/settings`: its
  settings (admin session; tokens only as `*_token_set`, see
  [Big Screen](#big-screen))
- `GET /api/big-screen/tasks?member=<id>|all`: Donetick tasks for the wall
  display, `{"status": "ok"|"unconfigured"|"no_token"|"loading"|"error",
  "member", "message", "total", "tasks": [{"id", "name", "due",
  "due_label", "overdue", "priority", "who", "who_id", "who_color",
  "members"}], "people": [{"id", "name", "color", "open", "due_today",
  "done_today", "done_names", "points"}], "done_today"}`. A person's list
  is read with their own Donetick token only (`no_token` with a setup
  `message` when they have none); `all` is the union of every token's
  list. `members` says who can tick a task off. No token is ever in the
  answer
- `POST /api/big-screen/tasks/complete`: `{"member_id", "chore_id",
  "pin"}` (same-origin JSON body; never the query string) ticks a chore
  off in Donetick with that person's token, credited to them, after the
  server checks their PIN. `403 {"code": "wrong_pin", "attempts_left"}`,
  `429 {"code": "locked", "retry_in"}` after 3 wrong PINs (10 seconds),
  `409 {"code": "no_pin"|"no_token"}`, `404` for a chore not on their list
- `POST /api/big-screen/pin`: `{"member_id", "pin"}` checks a PIN (the
  first step of Add Event), with the same lockout and answers
- `GET /api/big-screen/calendar?start=YYYY-MM-DD&end=YYYY-MM-DD`: events
  for the wall (default today and the next 8 days, at most 62), BeaconCal's
  and the wall's own, `{"status": "ok"|"unconfigured"|"error", "events":
  [{"id", "title", "start", "end", "all_day", "start_date", "end_date",
  "who", "added_by", "source", "read_only"}]}`; `404` while the Calendar
  card is off
- `POST /api/big-screen/calendar/events`: `{"member_id", "pin", "title",
  "who": [ids], "date": "YYYY-MM-DD", "all_day", "start": "HH:MM",
  "minutes"}` adds an event (PIN-checked, `201 {"event", "undo_seconds",
  "saved_to": "beaconcal"|"wall"}`; `502` with the reason when BeaconCal
  can't save it, `400` with BeaconCal's message for an event it turns
  down); `POST /api/big-screen/calendar/events/<id>/undo` takes it back
  from the same display within 90 seconds (`410` after), deleting it from
  BeaconCal too
- `GET /api/big-screen/events`: the wall display's Server-Sent Events
  (timers, announcements, refreshes, voice state, note changes)
- `POST /api/big-screen/timers`: starts a timer from the wall
  (`{"seconds", "label"}`, same-origin JSON); `POST
  /api/big-screen/timers/<id>/cancel` cancels one
- `GET /api/big-screen/note`: [The Note](#big-screen)'s strokes,
  `{"strokes", "rev", "updated_at"}`; `POST /api/big-screen/note` changes
  it (same-origin JSON: `{"op": "stroke", "stroke": {…}}`, or `undo`,
  `clear` and `unclear` with an `id`)
- `GET /api/big-screen/front`: the [front page](#the-front-page)'s words,
  `{"date", "masthead", "supper": {"text", "planned", "override",
  "source": "override"|"tandoor"|"weekly"|"none", "recipes": [{"name",
  "servings", "working_time", "waiting_time", "ingredients": [{"amount",
  "unit", "food", "note", "header"}], "steps": [{"name", "text",
  "minutes"}]}]}, "countdown": {"title", "date", "days", "source"} | null,
  "weather": {"status": "ok"|"unconfigured"|"error", "temp", "high",
  "low", "condition", "code", "unit", "location"}}` (wall; the weather's
  `error` only for the signed-in admin)
- `GET /api/big-screen/weather/places?q=Albany`: looks a place up with
  Open-Meteo's geocoder for the Front Page tab, `{"places": [{"label",
  "lat", "lon"}]}` (signed in only)
- `POST /api/big-screen/tandoor/pull`: **Force Pull**: reads today's
  supper from [Tandoor](#tandoor-recipes) now and caches it; answers
  `{"message": "Pulled: …" | "No meal planned for today in Tandoor.",
  "warning", "tandoor": {"date", "supper", "recipes", "today"}}`, or `502`
  with Tandoor's error (signed in, same-origin)
- `GET /api/big-screen/photo`: the picture of the day,
  `{"status": "ok"|"unconfigured"|"error", "url", "taken", "place",
  "years_ago"}` (`years_ago` when it was taken on this day in an earlier
  year);
  `GET /api/big-screen/photo/image?day=YYYY-MM-DD` serves the image
  itself (fetched from Immich by the server)
- `POST /api/big-screen/immich/albums`: lists Immich's albums for the
  Admin panel's picker (signed in only; uses the typed address and key, or
  the saved ones)
- `POST /api/big-screen/beaconcal/calendars`: lists the calendars
  BeaconCal's key was granted, and its `access` (`write`, `read` or
  `unsupported`), for the Admin panel's picker (signed in only; typed or
  saved address and key; checking access writes nothing)
- `POST /api/big-screen/donetick/members`: lists the Donetick circle's
  members (`id` and `name` only) for the roster's account picker (signed
  in only; typed or saved address and token; needs Donetick Plus)
- `GET /api/big-screen/map`: the [Home Map](#home-map)'s floors and pins,
  `{"floors": [{"id", "name", "width", "height", "v", "pins"}], "pins":
  [{"id", "floor_id", "label", "kind", "x_pct", "y_pct", "lit"}],
  "signed_in"}` (`entity_id` only for a signed-in admin); `GET
  /api/big-screen/map/floors/<id>/svg` serves a floor's cleaned drawing
  (`image/svg+xml`, sandboxed); `POST /api/big-screen/map/pins/<id>/toggle`
  lights or snuffs a candle (`{"lit": true}`, or `{}` to flip it;
  same-origin JSON, from the wall). A candle linked to a Home Assistant
  light switches it too; when Home Assistant can't, the candle still
  changes and the answer carries `"ha": {"ok": false, "error"}`
- `GET /api/big-screen/ha/lights`: Home Assistant's `light.*` entities,
  `{"configured", "lights": [{"entity_id", "name", "state"}]}` by name,
  for the candle picker in Edit Pins (signed in only; `"configured":
  false` with a message when it isn't set up, `502` with an `error` when
  it can't be reached; `?fresh=1` skips the 5-second cache)
- `GET`/`POST /api/big-screen/map/floors`, `PUT`/`DELETE
  /api/big-screen/map/floors/<id>`: list, add, rename or replace, and
  delete floors (signed in only; multipart `name` and `svg`, at most 2 MB;
  replacing the SVG keeps the floor's pins, deleting the floor deletes
  them)
- `POST /api/big-screen/map/pins`, `PUT`/`DELETE
  /api/big-screen/map/pins/<id>`: add, move or change, and delete pins
  (signed in only; same-origin JSON `{"floor_id", "label", "kind",
  "entity_id", "x_pct", "y_pct"}`; `kind` is `candle`, `presence` or
  `media`; `x_pct` and `y_pct` run from 0 to 100 across and down the
  floor's drawing)
- `POST /api/big-screen/voice/webhook`: actions from a voice assistant,
  with `Authorization: Bearer <webhook token>` (timers, announcements,
  refreshes, the voice state, and the front page's `tonight_supper`; see
  [Voice](#big-screen)); `POST
  /api/big-screen/voice/talk`: the Talk button's fallback (same-origin)
- `GET /api/themes`: lists the installed themes and the saved choice;
  `POST /api/themes`: uploads one (multipart field `file`, a `.css` or
  `.zip`, with optional `slug` and `name`; see [Themes](#themes))
- `GET /themes/<slug>/<file>`: a theme's `theme.css`, `theme.json`, images
  and fonts (public, since every visitor's page loads the active theme)
- `GET /api/admin/caddy/status`: checks the saved Caddy endpoint now;
  `POST /api/admin/caddy/test`: checks an address without saving it
- `GET /api/backup`, `POST /api/restore`: the Admin panel's Backup & Restore
- `GET /api/auth/status`, `POST /api/auth/login`, `POST /api/auth/logout`
- `POST /api/auth/setup`: creates the admin password on first start
- `PUT /api/auth/password`: changes it (signed in, needs the current one)

- `GET /api/rive`: lists the card animations (built in and uploaded);
  `POST /api/rive`: uploads one (multipart field `file`, see
  [Card animations](#card-animations))
- `GET /rive/badge.riv`, `GET /rive/cards/<file>.riv`,
  `GET /rive/custom/<file>.riv` and `GET /rive/canvas-lite-<version>/…`:
  the header badge, built-in and uploaded card animations, and the Rive
  runtime (see [Animations](#animations))
- `GET /healthz`: liveness check (`{"status":"ok"}`)

Everything that changes the dashboard, the editor's data (`/api/layout`,
`/api/cards`),
the Caddy connection endpoints, the theme list, backups, theme and animation uploads and the Big Screen settings need a signed-in session; without one these return `401`. The
dashboard, `/api/services` and `/healthz` stay public. `/big-screen` and its
tasks, events and buttons answer only its [trusted networks](#trusted-networks)
(or a signed-in admin) while it's on. The voice webhook takes only its own
Bearer token, not the session, and also only from the trusted networks.

## Where settings live

Two files in the same folder (`/data` in Docker):

- **`dashboard.db`**, a SQLite database, holds the dashboard: the title,
  group order, default group, `show_unconfigured`, and for each card its
  name, group, position, icon, description, link and whether it's hidden.
  Edit mode and the Admin panel write here. Tables:
  - `settings`: one row with `title`, `group_order` (a JSON list),
    `default_group`, `show_unconfigured`, `caddy_admin_url`, `enable_rive`,
    `theme` (the active theme's folder name, default `default`),
    `snow_enabled` (`1`, `0`, or `NULL` to follow the theme), `rive_theme`
    (default `default`), `addon_clock_enabled` (default `0`),
    `addon_clock_format` (`auto`, `12h` or `24h`; default `auto`),
    `addon_donetick_enabled` (default `0`), `addon_donetick_url`,
    `addon_donetick_token` (the Donetick API token, so treat
    `dashboard.db` and its backups as secrets when it's set), `rive_loop`
    (card animation playback; default empty = the theme's default, else
    `visible`), `addon_calendar_sync_enabled` (default `0`),
    `addon_calendar_url`, `addon_calendar_api_key` (the BeaconCal API key,
    a secret too; schema version 10), `linkding_enabled` (default `0`),
    `linkding_url`, `linkding_token` (the Linkding API token, a secret),
    `linkding_name` (default `Linkding`; schema version 11),
    `tabs_enabled` (default `0`), `default_caddy_tab` (the tab cards
    without one of their own go to, new hosts from Caddy among them;
    default `services`; schema version 12).
  - `services`: one row per host with `host` (the key), `name`,
    `group_name`, `sort_order`, `icon`, `description`, `url`, `hidden`,
    `rive_asset` (default empty), `rive_trigger` (default `hover`; replaced
    by `rive_loop` since schema version 9), `rive_loop` (default empty =
    follow the theme), `rive_enabled` (default `1`), `rive_state` (default
    empty = `card`), `tab_id` (the card's tab; empty = the default tab).
  - `custom_cards`: one row per card added with **Add card**: `id` (a
    slug made from the title, such as `my-blog`), `title`, `url`,
    `group_name` (empty = the default group), `icon`, `description`,
    `sort_order`, `hidden` (`0` or `1`; the table is `STRICT`, which has no
    `BOOLEAN` type), and the same animation columns as `services`
    (`rive_asset`, `rive_loop`, `rive_enabled`, `rive_state`) and `tab_id`.
    Saving these rows never adds or removes a `services` row.
  - `tabs`: the [Tabs](#tabs) add-on's tabs: `id` (a slug such as `media`
    or `kids-2`; the key), `name`, `sort_order` and `is_system` (`1` for
    the built-in *Services* and *Bookmarks* tabs, which are seeded at
    startup when missing and can't be removed).
  - `big_screen_settings`: one row (schema version 13) for the
    [Big Screen](#big-screen): `big_screen_enabled` (default `0`),
    `title`, `donetick_url`, `donetick_token` (the optional household
    token), `donetick_members_json` (the roster without secrets:
    `[{"id", "name", "donetick_user_id", "color"}]`),
    `voice_ws_url`, `voice_webhook_token`, `ai_endpoint_url`,
    `beaconcal_url`, `beaconcal_token`, `beaconcal_calendar_id` (`3,7`;
    blank for every calendar), `beaconcal_write_calendar_id` (the
    BeaconCal calendar events added on the wall go to; `0`, the default,
    keeps them in Outpost Hub), `immich_url`, `immich_token`,
    `immich_album` (the chosen album's id), `ha_url` and `ha_token` (Home
    Assistant's address and long-lived access token, for the Home Map's
    candles; schema version 14), `map_mode` (`floorplan` or
    `tiles`), `map_config_json`, `show_calendar`, `show_photos`,
    `show_map`, `show_timers`, `show_note` (each default `1`), `wall_nets`
    (default `private`) and `newspaper_minutes` (default `10`; `0` turns
    the newspaper off). The [front page](#the-front-page) (schema version
    14): `masthead_title` (default `THE DAILY DASHBOARD`),
    `voice_button_label` (default `Talk to AI`), `supper_weekly_json`
    (`{"sun": "Roast", "fri": "Pizza", …}`, days without a meal left out),
    `supper_override_date` (`YYYY-MM-DD`) and `supper_override_text`
    (tonight's special), `countdown_mode` (`auto`, the default, or
    `pinned`), `countdown_title`, `countdown_date` (`YYYY-MM-DD`),
    `weather_location`, `weather_lat`, `weather_lon` and
    `weather_unit` (`fahrenheit`, the default, or `celsius`);
    [Tandoor](#tandoor-recipes)'s `tandoor_url`, `tandoor_token`,
    `tandoor_meal_type` (default `Dinner`) and its daily cache:
    `tandoor_cached_date` (`YYYY-MM-DD`), `tandoor_cached_supper` (the
    meal's title, `''` when nothing was planned) and
    `tandoor_cached_recipes_json` (the planned recipes' names, servings,
    times, ingredients and steps). The six tokens are secrets.
  - `big_screen_members`: the roster, one row per person: `id`, `name`,
    `avatar_color`, `donetick_user_id`, `donetick_token` (their own
    Donetick API token, a secret), `pin_hash` (a bcrypt hash of their
    4-digit PIN; the PIN itself is never stored) and `sort_order`.
  - `big_screen_events`: events added on the wall: `id` (`wall-…`),
    `title`, `start_at`, `end_at` (RFC 3339 UTC), `all_day`, `start_date`,
    `end_date` (all-day events, end exclusive), `who_json` (roster ids),
    `added_by` and `created_at`. Restoring a backup keeps the current
    events, like the note.
  - `big_screen_note`: one row for The Note: `strokes_json` (the lines,
    `[{"id", "p": [[x, y], …], "c", "w"}]` with points from 0 to 1000
    across and down the sheet), `cleared_json` (what the last **Clear**
    removed, so it can be brought back for a minute), `rev` and
    `updated_at`. Restoring a backup keeps the current note.
  - `big_screen_floors` (schema version 14): the [Home Map](#home-map)'s
    floors: `id` (a slug), `name`, `sort_order`, `svg` (the cleaned
    drawing), `width`, `height` (its viewBox size) and `updated_at`.
  - `big_screen_map_pins` (schema version 14): the map's pins: `id`,
    `floor_id`, `label`, `kind` (`candle`, `presence` or `media`),
    `entity_id` (the Home Assistant light a candle switches, or empty), `x_pct`,
    `y_pct` (0 to 100 across and down the floor's drawing), `lit` (candles
    only) and `updated_at`. Pins are never written into the SVG, so
    replacing a floor's drawing keeps them. Backups include both tables;
    restoring a backup made before them keeps the current map, and every
    drawing is cleaned again on the way in.

  Older databases get the new columns and tables, with their defaults, at
  startup (schema version 9; a card that already had an animation keeps
  playing the way its `rive_trigger` said; a version 4 `base_theme` of `classic` becomes the
  `default` theme, `halloween` stays `halloween`).
  Restoring a backup made before a setting existed keeps that setting's
  current value (a backup from before custom cards keeps the current
  custom cards).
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

The Admin panel has four tabs.

**General** sets the dashboard title. Saving updates the header right away.
Changing the title in the middle of an Edit session doesn't block saving
that session. It also has the Caddy connection, below.

**Theme** keeps the look and the animations apart:

- **Main theme** (marked *No Rive needed*): **Default** (blue and white),
  **Christmas** (deep evergreen and charcoal with crimson and gold, in light
  and dark), **Halloween** (pumpkin orange and purple) or any
  [custom theme](#themes) you've added. Plain CSS: picking one previews it
  at once in your browser only, **Save theme** makes it everyone's, and it
  works the same with animations off.
- **Snow**: **Theme default** (on for Christmas, off for the others), **On**
  or **Off**. See [Snow](#snow).
- **Enable interactive Rive animations**: the global switch for every
  [animation](#animations), the header badge and card characters.
- **Rive theme** (marked *Requires Rive*, dimmed and disabled while the
  switch is off): the animated header badge, **Default** (blue),
  **Halloween** (pumpkin and purple) or **None** (no header animation; card
  animations still play).

Below them, **Add a custom theme** uploads a theme (see [Themes](#themes)).

Saving shows *Saved* or the reason it failed. Turning animations or snow on
or off, or changing the Rive theme, refreshes the dashboard when you close
the panel. These settings are in `dashboard.db`, and backups include them
(the theme files themselves are in the `themes` folder).

**Add-ons** turns on extras shown in the header, next to the title:

- **Time & Date**: the visitor's local time and date (for example
  *3:45 PM Sat, Dec 5*), in their own time zone. **Time format** is
  **Automatic** (the visitor's usual format), **12-hour** or **24-hour**.
  It's kept current in the browser, redrawn once a minute, with no requests
  to the server; the script is only downloaded while it's on. On narrow
  screens or with a long title it wraps under the title. Its colours come
  from the theme (`--surface`, `--text`, `--muted`, `--border`).
  - **Calendar sync**, under Time format: clicking (or pressing Enter or
    Space on) the time opens a month calendar below it, with dots on the
    days that have events in a [BeaconCal](https://github.com/Novapixel1010/BeaconCal)
    server. **‹** and **›** change the month, arrow keys move between
    days, clicking a day lists its events, and Escape or a click outside
    closes it. Enter BeaconCal's **API URL** (for example
    `https://cal.example.com`) and an **API Key** (in BeaconCal: Admin →
    API Keys; it only needs to read the calendars you want shown). Saving
    asks BeaconCal straight away and says on how many days this month it
    found events. Details:
    - Outpost Hub reads `GET <API URL>/api/v1/events?start=…&end=…` with
      `Authorization: Bearer <key>`, on the server: the key never appears
      in the page, in any API answer or in the log, and the key field
      shows *Saved* once it is (**Remove saved key** deletes it).
    - The browser sends its time zone, so events land on the visitor's
      local dates: a 03:30 UTC call is on the 4th in New York and the 5th
      in Tokyo. All-day events keep their dates in every time zone, and
      events that span days get a dot on each day (*From 18:00*, *All
      day*, *Until 10:00*). Times are shown in the chosen time format.
    - Each month is cached for 45 seconds (failures for 15), with one
      request to BeaconCal at a time per month however many people look.
      Requests time out after 4 seconds and answers over 4 MB are refused.
    - If BeaconCal can't be reached, refuses the key or answers with
      something unexpected, the calendar still opens, without dots, and
      shows a short note (the reason only when you're signed in).
    - The popover is about 340 pixels wide on computers, and on phones at
      most 92% of the screen wide and 70% high, kept inside the screen.
      Its colours come from the theme (`--surface`, `--accent`,
      `--badge-text`, `--border`, `--muted`).
    - With calendar sync off (or Time & Date off), the time is plain text
      again and the calendar endpoint answers `404`.
    - **When it doesn't connect**, the Admin panel and the log say which
      step failed and what to check. The log line `beaconcal check failed`
      has `stage` (`dns`, `connect`, `tls`, `response`, `status`, `parse`),
      `request` (the exact URL asked, without the key), `addr` (the IP and
      port tried), `elapsed`, `steps` (each step with its time) and
      `cause` (Go's own error). A good save logs `beaconcal check ok`.
      Common cases:
      - Enter the base address only. A pasted `/api/v1/events` (or
        `/api/v1`) is dropped when you save.
      - `stage=connect`, *couldn't open a connection … within 4s*: nothing
        answered at that IP and port. Usually the Outpost Hub container
        can't reach that network (another VLAN, a firewall, or Docker's
        bridge), or BeaconCal isn't on that port. Test from the container
        with `docker exec outpost-hub wget -qO- http://<ip>:<port>/api/healthz`
        if your image has a shell, or put both containers on one Docker
        network and use BeaconCal's container name.
      - `stage=connect`, *refused the connection*: the host answered, but
        nothing listens on that port (check BeaconCal's published port).
      - `stage=tls`, *certificate isn't trusted*: BeaconCal's HTTPS uses a
        self-signed or private-CA certificate. Mount your CA certificate
        into the container's `/etc/ssl/certs` folder, for example in
        `docker-compose.yml`:
        `volumes: ["./home-ca.pem:/etc/ssl/certs/home-ca.pem:ro"]`.
        Outpost Hub reads every certificate in that folder, next to the
        public ones already there, so other HTTPS sites keep working.
        Setting `SSL_CERT_FILE` to the file works too and also keeps the
        public certificates; only `SSL_CERT_DIR` replaces the folder. Or
        use BeaconCal's plain `http://` address on a shared Docker network
        (for example `http://beaconcal:8081`).
- **Donetick**: the top 3 tasks from a [Donetick](https://donetick.com)
  server, in a short list titled *Important tasks that need to get done*
  right above the first group, with a link to open Donetick. Enter
  Donetick's address (for example `https://donetick.example.com` or
  `http://donetick:2021`) and an API token (in Donetick: Settings → Access
  tokens). Saving asks Donetick straight away and says whether it worked
  and how many open tasks it found. Details:
  - Outpost Hub reads `GET <address>/eapi/v1/chore`, sending the token in
    the `secretkey` header. It keeps active tasks only, puts prioritised
    ones first (P1, then P2…), then the soonest due (overdue first, tasks
    without a due date last), then by name, and shows 3. Overdue tasks
    are marked, and due dates show as *Due today*, *Due tomorrow*,
    *Due Wednesday* and so on (in the server's time zone).
  - The list is kept for 60 seconds, so Donetick is asked at most about
    once a minute however often the page loads; after that the page still
    shows the last list at once while a fresh one loads in the background.
    Only the first load after starting waits for Donetick, and for at most
    0.8 seconds. Requests time out after 4 seconds and answers over 2 MB
    are refused.
  - If Donetick can't be reached, refuses the token or answers with
    something unexpected, the section is left out (or the last good list
    stays up), the dashboard works as usual, and the log says why. The
    token never appears in the page, in any API answer or in the log; the
    token field shows *Saved* once it is, and **Remove saved token**
    deletes it.
- **Linkding search**: typing in the search bar also searches the
  bookmarks on a [Linkding](https://github.com/sissbruecker/linkding)
  server. Matching bookmarks are listed above the cards under
  **Bookmarks**, each with a badge showing the **Display name** (default
  *Linkding*), its site, description, notes and tags; clicking one opens
  it in a new tab. Enter Linkding's **URL** (for example
  `https://bookmarks.example.com`, or `http://linkding:9090` on a shared
  Docker network) and an **API token** (in Linkding: Settings →
  Integrations → REST API). Saving asks Linkding straight away and says
  how many bookmarks it has. Details:
  - Outpost Hub reads `GET <URL>/api/bookmarks/?q=…&limit=25` with
    `Authorization: Token <token>`, on the server: the token never
    appears in the page, in any API answer or in the log. Linkding's own
    search syntax works, so `#recipes` finds a tag. Bookmarks whose link
    isn't `http` or `https` are left out.
  - Cards are filtered at once as you type, as before; bookmarks are
    asked for after a short pause (about 0.3 seconds, from 2 characters),
    and a newer search cancels an older one. Each search is cached for
    30 seconds (failures for 10), with one request to Linkding at a time
    per search. Requests time out after 4 seconds.
  - If Linkding is off, can't be reached, refuses the token or answers
    with an error, card search works as usual and the Bookmarks area
    shows a short note (the reason only when you're signed in).
  - Everyone who can see the dashboard can search the bookmarks, notes
    included, just as they can see the cards; turn it off if your
    bookmarks are private.
- **Weather** is listed as *coming soon*.
- **Tabs**: see [Tabs](#tabs) below; it has its own **Save tabs** button.

Saving refreshes the dashboard when you close the panel. When every add-on
is off, nothing is added to the page. The settings are in `dashboard.db` and
in backups; restoring a backup made before Add-ons existed keeps the
current ones.

### Tabs

The **Dashboard tabs** section of the Add-ons tab splits the dashboard into
top-level tabs. It starts with two built-in tabs, **Services** and
**Bookmarks**, and you can add your own (up to 24).

- **Tabs** turns the tab bar on. While it's off, every visible card is on
  one page as before; the tabs and each card's tab are kept for next time.
- **Default tab for auto-generated (Caddy) cards** is where a site Caddy
  reports for the first time goes, and any card you haven't moved to a tab.
  Changing it doesn't move cards already on the dashboard: they're pinned
  to the tab they were on, and only sites that appear from now on use the
  new default.
- The list renames tabs (names are required, at most 40 characters, and
  can't repeat), reorders them with ↑ ↓, and **Remove**s custom tabs. A
  removed tab's cards move to the default tab (to Services if the removed
  tab was the default), so no card is ever lost. **Add tab** adds one; its
  id is a slug of its name (`Media & TV` → `media-tv`, then `-2`, `-3`… if
  it's taken).

On the dashboard, the tab bar sits above the groups and shows how many cards
each tab has. The tabs are plain links (`?tab=media`), so a tab can be
bookmarked and they work without JavaScript; with it, they switch in place
and the arrow keys move between them. A tab with no cards says how to fill
it. **Search covers every tab**: while you type, the matches from all tabs
are shown under each tab's name and each tab shows its number of matches;
clicking a tab clears the search and opens it.

In Edit mode, the same tab bar switches between tabs: you edit one tab's
cards at a time. Each card has a **Tab** menu that moves it to another tab;
↑ ↓, dragging and the group menu move cards within the open tab (groups are
shared by all tabs, so a group shows on every tab that has cards in it).
**+ New tab** adds a tab straight away, and **+ Add card** puts the new
card on the open tab. Renaming, reordering and removing tabs is done in the
Admin panel. Tab settings are in `dashboard.db` and in backups; restoring a
backup from before tabs existed keeps the current tabs.

For developers, `internal/addons` holds the add-on list and the extension
point for weather: a `WeatherProvider` (`Weather(ctx) (WeatherStatus,
error)`, with an icon name, condition, temperature and unit) set with
`Server.SetWeather` fills the header's weather slot, next to the clock. None
is wired up, so no weather service or API key is needed. A provider should
cache its readings: each page load waits at most 250 ms for it, and leaves
the slot out on an error.

### Themes

A theme is a folder in `themes/`, next to `dashboard.db` (`/data/themes` in
Docker), named with its slug (lower-case letters, digits, `-` and `_`):

```
themes/
  default/    theme.css  theme.json
  christmas/  theme.css  theme.json
  halloween/  theme.css  theme.json
  my-theme/   theme.css  theme.json  background.webp
```

- **`theme.css`** (required) sets the page's CSS variables, the colours
  every part of the dashboard uses. `themes/default/theme.css` lists them
  all with comments; copy it to start a theme:

  | Variable | Used for |
  | --- | --- |
  | `--bg`, `--surface`, `--surface-hover` | page, cards and panels, hovered cards |
  | `--text`, `--muted` | main and secondary text |
  | `--accent`, `--badge-text` | links, buttons, focus rings; text on accent |
  | `--border`, `--shadow`, `--modal-shadow`, `--backdrop` | outlines and depth |
  | `--warn-bg`, `--warn-border`, `--danger-bg`, `--danger-border` | notices |
  | `--logo-tile`, `--logo-house` | the header logo |
  | `--radius` | card corners |
  | `--snow` | snowflake colour |

  Put light values on `:root`, and dark ones in both
  `@media (prefers-color-scheme: dark) { :root:not([data-theme="light"]) { … } }`
  and `:root[data-theme="dark"] { … }`, as the default theme does, so the
  visitor's light/dark choice keeps working. Anything a variable doesn't
  cover can be styled with ordinary CSS (the Christmas theme adds a stripe
  and gold headings this way, plus frosted-glass cards with a cap of settled
  snow on top, tuned with its own `--card-bg`, `--card-border`,
  `--card-blur`, `--card-snow` and related variables). A variable a theme
  leaves out keeps the built-in default value.
- **`theme.json`** (optional): `name`, `description`, `snow` (`true` to
  snow by default), `swatch` (up to four `#hex` colours for the picker) and
  `rive_loop` (the default [card animation playback](#animation-playback):
  `visible`, `always`, `hover` or `disabled`).
- **Images and fonts** (`.png`, `.jpg`, `.webp`, `.gif`, `.woff`,
  `.woff2`) next to `theme.css`, referenced as `url(background.webp)`. The
  page only loads files from Outpost Hub itself, so URLs on other sites
  don't load.

**Uploading:** in the Theme tab, choose a `.css` file, or a `.zip` holding
`theme.css` (at the top or in one folder) and the other files, and
optionally a name and folder name (the file name is used otherwise).
Uploads are at most 2 MB (unzipped too), and anything that isn't a plain
file with an allowed name is refused, including paths with `..`, `/` or
`\`. Uploading to an existing custom theme's folder name replaces it. The
new theme is previewed straight away; **Save theme** to use it. Built-in
themes can't be replaced by an upload, but you can edit their files.

The built-ins are copied into `themes/` at startup when missing. A
built-in file you haven't touched is updated when a new release changes it;
files you edited are left as they are (delete one to get the current
original back). If the
saved theme's folder is removed, the page falls back to **Default** and the
log says so. Theme files are served with a version in the URL, so a change
shows up on the next page load.

### Snow

A light snowfall drawn over the page on one canvas: at most 80 flakes,
about 30 frames a second, paused while the tab is hidden. It's
decoration only: it never takes clicks, and search (`/`), cards and Edit
mode work the same. It doesn't run on devices set to reduce motion, and
visitors can switch it off with **Animations** at the bottom of the page
(shared with the Rive animations). It's plain JavaScript (`snow.js`), with
no Rive involved, and only downloaded while snow is on.

The snow is drawn in `<div id="fx-layer">`, a fixed, click-through layer,
so a different effect (your own canvas, or a Rive animation) could draw
there instead.

### Animations

Animations are made with [Rive](https://rive.app) and **off by default**.
With **Enable interactive Rive animations** on (Theme tab):

- the logo becomes the Rive theme's badge: every few seconds a soft ring
  pings out from it, it lifts when you point at it, and it turns red or
  amber while Caddy can't be reached;
- cards you've given an animation get it (see
  [Card animations](#card-animations)).

- **Off:** the page is exactly as before: no animation script, runtime,
  canvas or `.riv` file, and nothing extra is downloaded.
- **On:** if the page has anything animated, it also loads a small script,
  `motion.js`. Once the page has loaded and the browser is idle, it
  downloads the `.riv` files and the Rive runtime (about 0.5 MB of
  JavaScript and 0.9 MB of WebAssembly, once, cached by the browser) and
  draws the animations. The logo stays underneath the badge at the same
  size, so nothing on the page moves. If anything fails, the page just
  looks as it would without Rive.
- **Each visitor can opt out:** a footer switch, **Animations: On/Off**,
  turns them all off on that device at once (remembered in the browser).
  Devices set to *reduce motion* never load them, and the switch says why.
  Either way no Rive runtime or `.riv` file is downloaded.

The runtime is served by Outpost Hub itself (no CDN, works offline); see
[`web/rive/runtime/README.md`](web/rive/runtime/README.md). While
animations are on, the page's Content-Security-Policy allows
`'wasm-unsafe-eval'`, which WebAssembly needs; it doesn't otherwise.

**Your own header badge:** put a `.riv` file at `assets/badge.riv` in the data
folder (`/data/assets/badge.riv` in Docker) and it replaces the Rive theme's
badge; no restart needed. It's drawn in a 48×48 px area centred on the
32×32 logo. Outpost Hub plays the state machine named `status` (or the
file's first state machine, or its first animation) and sets its boolean
inputs `hover` and `warning` if it has them. The built-in animations are
made by `go run ./tools/rivgen web/rive` from code you can read.

### Card animations

A card can have its own Rive character, such as the built-in **Movie
watcher** (a popcorn-eating film fan) on a Movies or Jellyfin card, the
**Ghost**, or **Robot2**, a card-sized cousin of HyperNova's
[robot1](https://github.com/Novapixel1010/hypernova-rive) (white shell, black
visor, mint eyes, orange belt and antenna beacon) that rises from behind the
card and waves. It peeks over the card's top-right edge (when it plays is up
to the [playback](#animation-playback) setting). Clicking the card opens the
service as usual, and searching hides it with its card: the animation never
takes the click and never moves the layout. Custom cards can have one too.

In [Edit mode](#edit-mode), click a card's **✨** button:

- **Animation:** None, a built-in one, or one you've uploaded.
- **Upload .riv…:** a `.riv` file exported from Rive (format 7, at most
  8 MB). It's saved in the data folder's `rive/` folder (`/data/rive` in
  Docker) under a cleaned-up name (`Movie Watcher (v2).riv` →
  `movie-watcher-v2.riv`). Wrong type, empty, too big or old-format files
  are refused with the reason.
- **Play this card's animation:** untick to turn it off on this card and
  keep the rest of its settings.
- **Plays:** *Like the theme* (the default), *While on screen*, *On hover or
  keyboard focus*, *On keyboard focus only*, or *Always, even off screen*.
- **State machine** (optional): the state machine to play; `card` when
  empty. A file without one of that name plays its first state machine.

Then **Save changes**. Each card stores `rive_asset` (`movie-watcher.riv`
for a built-in file, `custom:<file>.riv` for an upload), `rive_loop`,
`rive_enabled` and `rive_state`.

**Swapping an animation:** pick another one with ✨, or upload a new
version **with the same file name**: every card using it switches to it at
the next page load (its URL carries a new `?v=`, so browsers don't keep the
old one). You can also copy files into the `rive/` folder yourself.

**Making one:** it's drawn in a 64×64 px area whose bottom edge sits on the
card's top edge, so a character rising from the bottom pops up over the
card. Give it a state machine named `card` with a boolean input `active`:
Outpost Hub sets it to true while the card should play (see
[playback](#animation-playback)) and false afterwards, then pauses the
animation. A file without them still works: its
first animation shows while the card is active. Cards without an animation
get no canvas at all.

Files driven by **data binding** (view models) instead of state machine
inputs work too: Outpost Hub binds the file's default view model instance
and sets a property where there's no input of that name. On a card, the
boolean properties `active` and `happy` follow the hover or focus, and a
trigger called `wave` fires each time the card becomes active. The header
badge sets `hover` and `warning` the same way.

### Animation playback

**Admin panel → Theme → Card animation playback** decides how card
animations play, for every card that doesn't choose its own:

- **While on screen** (the default, recommended): each card plays while
  it's visible and pauses as soon as it scrolls away.
- **Always, even off screen:** keeps drawing all the time. Smooth, but it
  costs a phone battery on long pages.
- **On hover or focus:** plays while a card is pointed at or focused.
- **Off for every card:** no card animations, except on cards that pick
  their own mode.
- **Theme default:** whatever the theme's `theme.json` says
  (`"rive_loop"`), else *While on screen*.

A card's own choice (✨ in Edit mode) always wins over the theme-level one:
a card can loop *Always* while the theme says *Off*, follow the theme, or be
turned off on its own. Whatever is chosen:

- Apart from *Always*, a card's `.riv` file isn't even downloaded until the
  card comes near the screen, and an animation that scrolls out of view
  stops drawing frames at once (an `IntersectionObserver` watches each
  animated card).
- Devices set to reduce motion (`prefers-reduced-motion: reduce`) never
  load or play animations, and visitors can switch them off with
  **Animations: On/Off** at the bottom of the page.
- A missing or broken `.riv` file just leaves the card with its normal icon
  or letter badge.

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
  backup includes the themes and each card's animation setting, but not
  uploaded icon images, uploaded `.riv` files or `config.toml`; to keep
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

## Big Screen

`/big-screen` is a family wall display for a 1920×1080 touch monitor (it
also works on a tablet or phone), laid out as a newspaper front page in
warm, dark glass (see [The front page](#the-front-page)): a masthead with
the weather and the clock, a photo from this day in years past, the day
ahead and the chore report, tonight's supper, a countdown and **The
Note**, and a dock with the **Home Map**, a big voice button
(**Talk to AI** unless you rename it) and a small link back to the
dashboard. It has its own settings, separate from the dashboard's.

**Admin panel.** The switch at the top of the Admin panel chooses what you
edit: **Main Dashboard** (General, Theme, Add-ons, Backup & Restore) or
**Big Screen (/big-screen)**; the badge next to the title says which. The
Big Screen tabs are:

- **General & Roster**: turn the display on, its title, the family roster
  (a name, the person's Donetick user id, a colour, their own Donetick API
  token and a 4-digit PIN; up to 12 people),
  which cards to show (a hidden card leaves its place empty), the trusted
  networks, and how many idle minutes before the newspaper.
- **Donetick**: the address and an optional household token (it fills
  *Everyone* and the people board). Leave both blank to use the
  dashboard's Donetick add-on. Saving checks the household token and each
  person's token and says what each can see.
- **Voice & AI**: the voice assistant's WebSocket, the AI endpoint, and
  the webhook token (generated here, shown once).
- **Calendar · Immich · Map**: BeaconCal's address, API key,
  (optionally) which calendar ids to show, and where events added on the
  wall go (**Load calendars** fills the list); Immich's address and API key
  and the album the picture of the day comes from (**Load albums** fills
  the list); the [Home Map](#home-map)'s floors (add, rename, replace
  or delete each floor's SVG); and Home Assistant's address and
  long-lived access token, for the map's candles (saving checks them and
  says how many lights it found).
- **Front Page**: the masthead title and the voice button's label; the
  weather place (**Look up** finds it with Open-Meteo, and a picker
  chooses between towns with the same name) and °F or °C; the week's
  suppers and tonight's special (**Tonight** fills in today's date);
  [Tandoor Recipes](#tandoor-recipes) (its address and API token with
  **Force Pull** beside them, and the meal type); and the countdown
  (automatic or pinned).

Saved tokens and PINs are never sent back to the browser: the fields say
*Saved*, leaving one blank keeps it, and **Remove** deletes it. The wall
display never sees a token, a PIN (or its hash), or Donetick's,
BeaconCal's or Immich's address.

**The Chore Report and task lists.** Donetick stays the backend; the wall
is a view of it. The Chore Report has a tile per person: their initials
in their colour, a ring that fills as they finish today's chores (*2 of 3*
counts what they finished since midnight against what was due by tonight,
overdue included), and a ★ badge with the Donetick points they have to
spend. A person without their own Donetick token shows **—**. Tap a tile
for that person's list in a sheet over the page (the chores assigned to
their Donetick user, the ones they take turns at, and the chores no one is
assigned), or **Everyone** for everyone's. **✕ Close**, Escape, or three
minutes untouched closes it. The list is soonest due first, overdue in
red.

**Who can tick a chore off** follows Donetick's *assigned to*: a chore
assigned to someone can only be ticked off by the roster person whose
Donetick user id matches, and a chore assigned to no one can be ticked off
by anyone on the roster. That's what each person's **Donetick account**
is for: it links their tile to their Donetick user (it also matches their
points and what they did today). In Admin → Big Screen → General & Roster
it's a dropdown of your Donetick circle's members, loaded with the saved
token (or the one you've just typed), and a new person whose name matches
an account is matched to it, highlighted so you can check. Pick *No
Donetick account* for someone without one, or *Type an id…* to enter a
user id. Listing the circle needs Donetick Plus; without it, or before
Donetick is connected, each row has a plain user id box instead. Two
people can't share one account. **Show unassigned tasks** (Donetick tab, on by
default) can hide the chores no one is assigned, from every list.

**Each person's own Donetick token.** Make a Donetick API token while
signed in as each person and paste it in
their roster row. Their list is read with their token, and their chores are
ticked off with it, so Donetick records it as them (no `completedBy` is
sent, so it can't credit anyone else); nobody's token is used
for anyone else. A person without a token gets a clear *add a token in
Admin* message on their tile instead of someone else's list. The household
token, if you set one, fills **Everyone** and the people board; without it
**Everyone** is everyone's own lists put together.

**PINs.** **Done** asks who did it (the people who have that chore,
preselected when it's obvious) and their 4-digit PIN on a big keypad with
four dots, **Clear** and **Back**. The server checks the PIN (a bcrypt
hash; PINs go in the JSON body, never a URL) and that the chore is theirs
(or no one's) before it calls Donetick. If Donetick turns it down, the pad
says why (*not assigned to that task*, or *too early: it's outside the
completion window*).
After 3 wrong PINs that person's pad rests for 10 seconds, with a live
*Try again in 10s* countdown; even the right PIN waits it out. Every open
display reloads after a chore is ticked off.

Donetick only lets API tokens tick chores off and read the circle's
members and points on a **Plus** account. Without that the list still
works and the board leaves points out; the signed-in admin sees
why on the screen and in the Admin panel's check. Without Donetick the card
explains how to connect it; if Donetick doesn't answer, it says so and
tries again.

**Calendar.** **The Day Ahead** lists what's left today (up to four, under
a headline like *Three More Things Today*): the time, the title and a
coloured badge for each person it's for (a house badge when it's for the
whole family). The next timed event is marked **Next** (or **Now** while
it's on). When today is done it shows the next day with anything on.
BeaconCal events that name a person (*Ada dentist*) get their badge. Tap
**The Day Ahead ›** for the full view: **Home**, **Add event**, **‹ ›** to page, and **Today**,
**Week** and **Month** (six weeks, a few events per day and *+N more*;
tap a day to see it all).

**Add event** takes four touch steps, with the event filling in at the top
as you go and **Back**, **Cancel** and **Save**:

1. **Who**: tap your name and type your PIN (same pad and lockout as
   above).
2. **What**: type the title on the on-screen keyboard, and tap who it's
   for (no one means the whole family).
3. **Day**: tap a day tile (four weeks at a time, up to a year ahead).
4. **Time**: tap the hour on the clock face, then :00/:15/:30/:45, AM or
   PM (or **All day**), and how long: 30 minutes to 3 hours.

**Added** then offers **Home**, **Undo** (for a minute) and **Add
another** (keeps who you are, so no second PIN).

**Where new events go.** With a BeaconCal API key that has **Read &
Write** access (BeaconCal → Admin → API Keys; needs a BeaconCal with API
writes), pick a calendar under **Save events added on the wall to** and
the wall's events go to BeaconCal, which writes them to your CalDAV
server, so they show up in everyone's calendar apps. Who it's for and who
added it travel in the event's description (*For: Ada, Bo* / *Added on
the Outpost Hub wall by Bo*), which is also how the wall gets their badges
back. **Undo** deletes it from BeaconCal again. If BeaconCal can't save it
(down, the key turned read-only, a date outside BeaconCal's sync window)
the wall says why and nothing is kept elsewhere. Saving the setting checks
the key can write and was granted that calendar, without writing anything.

With **Keep them in Outpost Hub** (the default, and the only choice with a
read-only key), events added on the wall are kept in Outpost Hub's
`dashboard.db` (and its backups) and shown next to BeaconCal's; they don't
reach your CalDAV calendar. Events kept here before you chose a calendar
stay here. The calendar sits behind a Go `calendar.Provider` interface
(`ListEvents`, `CreateEvent`, `DeleteEvent`). Without BeaconCal the card
still works with the wall's own events; if BeaconCal is down it says so
and still shows them.

**Timers.** Running timers show in a **Stop Press** bar under the
dateline, as a chip with a ring that empties as it counts down; the bar
is gone while none run. With two or more running, the soonest shows with
*+N more* next to it, which opens the **Timers** card: every running
timer, soonest first (a ringing one on top), each with its ring and the
time left, and **+ Start another timer**. Escape, ✕ or a tap outside
closes it. The stopwatch **+** next to the clock opens **Start a timer**: pick a
name if you like (Dinner, Bath, Homework, Piano, Reading, Bedtime,
Laundry, Tidy up, Teeth, Dogs), then tap a length (1 minute to 2 hours)
and it starts; or type the minutes on the keypad and tap **Start**. Tap a
chip (in the bar or the card) once and it asks *Cancel?*; tap again to cancel it. A finished timer
chimes and fills the screen with a **Stop** button. Timers started on the
wall, by the webhook or by the voice assistant all show up on every
display.

**The Note.** A sheet of lined paper pinned to the wall that anyone can
write on with a finger. Tap it to open the full board: five inks (black,
blue, red, green, gold), an eraser, three widths, **Undo**, and **Clear**,
which offers **Bring it back** for 30 seconds. Every line is saved in
`dashboard.db` as it's drawn and appears on every open display. On the
front page it sits in the right-hand column, under the countdown, as a
small copy of the whole note on its slip of paper; tap it to write. The note holds up
to 400 lines.

**One Year Ago Today.** With Immich set up and an album chosen, the front
page's lead is a photo from that album taken on this day in an earlier
year: the most recent such year first (*One Year Ago Today*, *Three Years
Ago Today*), with the date, how long ago and where. When the album has
none for today it shows the **Picture of the Day** instead: one photo a
day (the same one on every display, changing at midnight). Without Immich
the frame explains how to set it up.
Only the chosen album is read, and videos are skipped. Make the API key in
Immich under Account Settings → API Keys with the `album.read` and
`asset.view` permissions. The server fetches the photo; the wall never
sees Immich's address or key.

**The newspaper.** After the screen has been left alone for the set number
of minutes (10 by default), it turns into a broadsheet named after the
display (*The Burrow* becomes *The Daily Burrow*): the date and edition, a
lead story (the picture of the day when there is one, otherwise a headline
from today's progress such as *2 done, 3 to go*), a line on who leads the
house and what's overdue, then three columns: still to do by person, done today by
person, the points table, running timers and the last announcement. It
moves a few pixels every minute against burn-in. A tap anywhere brings the
wall back (without pressing what's underneath); a timer, an announcement or
the voice assistant brings it back too.

### The front page

The wall is set like a newspaper's front page, in the wall's own colours:

- **The masthead**: the weather on the left (the temperature, a word for
  the sky, today's high and low, and the place), the title in the middle
  (**THE DAILY DASHBOARD** until you change it in Admin → Big Screen →
  Front Page, with the display's title under it), and the clock with the
  edition on the right (*Morning* until noon, *Afternoon* until 5 PM, then
  *Evening*). The weather comes from [Open-Meteo](https://open-meteo.com)
  (no API key), asked by the server at most every 15 minutes; pick the
  place with **Look up**.
- **The dateline**: *Vol. XXVI · No. 350* (the year since 2000 and the day
  of the year), the full date and the edition.
- **Stop Press**: running timers, only while there are some.
- **One Year Ago Today**: see above.
- **The Day Ahead** and **The Chore Report**: see above.
- **Tonight's Supper**, first match wins: tonight's special when one is
  set for today (in the Front Page tab, or by the voice webhook's
  `tonight_supper`); else [Tandoor](#tandoor-recipes)'s supper pulled for
  today; else the weekly menu's meal for today; else *No supper planned
  yet*. With a Tandoor recipe, the meal's name is a link (*Recipe ›*)
  that opens it.
- **Counting Down**: *14 days until Beach week*, or **Today!** on the day.
  *Automatic* counts down to the nearest event from today on whose title
  has `#countdown` or `#milestone` in it (in BeaconCal or added on the
  wall; the tag isn't shown), looking about four months ahead. *Pinned*
  counts down to the event and date set in Admin, and goes back to
  automatic once that day has passed.
- **The Note**: the family's handwritten note (see above).

Changes from Admin or the webhook show on every open display at once.
Everything on the page is set as text, never as HTML.

### Tandoor Recipes

[Tandoor Recipes](https://github.com/TandoorRecipes/recipes) can fill in
**Tonight's Supper** from its meal plan. In Admin → Big Screen → Front
Page, enter Tandoor's address and an API token (make one in Tandoor under
*Settings → API*), and save. **Force Pull**, beside them, pulls today's
supper straight away and says what came back: *Pulled: Shepherd's Pie*,
*No meal planned for today in Tandoor*, or Tandoor's error (*401
Unauthorized* for a bad token, or *Couldn't reach Tandoor*).

- **Once a day.** Outpost Hub pulls on its own when Tandoor is set up
  and the cache isn't today's: at startup, after a save, and every ten
  minutes it checks. After a failure it waits 30 minutes, logs a warning,
  and the wall carries on with the weekly menu. Force Pull always asks.
- **What it reads.** `GET <address>/api/meal-plan/` (paged or a plain
  list) with `Authorization: Bearer <token>`. Tandoor filters both dates
  against an entry's *end*, so it asks for a week ahead and keeps the
  entries that cover today. The **meal type** (default *Dinner*; *Dinner*
  and *Supper* match each other) picks supper; with no entry of that
  type, all of the day's entries are used rather than none. Several
  entries make one title (*Shepherd's Pie & Green Salad*).
- **Recipes.** For an entry with a recipe, `GET <address>/api/recipe/<id>/`
  gives its name, servings, prep and waiting time, every step's
  ingredients (amount, unit, food, note; in order, exact repeats dropped;
  ingredient headers kept as groups) and its steps in order (Markdown
  turned into plain text; `{{ ingredients[0] }}` filled in). If a recipe
  doesn't load, its title still shows and Force Pull says so.
- **Cached in SQLite.** The day, the title and the recipes are kept in
  `big_screen_settings`, so the wall reads them at once, even after a
  restart, and never waits on Tandoor. Changing the address, token or
  meal type empties the cache. Backups carry the settings and the cache.
- **On the wall.** A supper with a recipe shows its name as a link with
  *Recipe ›* (or *2 recipes ›*). Tapping it opens the recipe: its name,
  servings and times, then **Ingredients** (tap one to tick it off), then
  numbered **Steps**, with a tab per recipe when there are several. ✕
  Close, Escape or a tap outside closes it. A meal without a recipe (a
  Tandoor note, a title only, the weekly menu, or tonight's special that
  doesn't name a Tandoor recipe) shows as plain text.
- **Secrets.** The token stays on the server: Admin shows only
  *Saved — leave blank to keep it*, and nothing the wall loads carries it.
  Saving the settings and Force Pull need the admin session.

### Home Map

**Home Map** (a card on the wall and a button in the dock) opens the
house's floor plans drawn on old parchment: the sheet unfolds, the walls
ink themselves in from the middle of each floor outwards, the room names
and the cartouche (*The Family's Map of the House*, kept by the display's
title) are written in, and the pins appear. **Draw it again** in the
cartouche plays it once more. With *reduce motion* set on the device the
map is simply shown, finished. **Back to the wall**, Escape, or leaving
the screen alone closes it.

**Floors.** Upload each floor as an SVG in Admin → Big Screen → Calendar
· Immich · Map (up to 8 floors, 2 MB each). Any drawing program's SVG
works; whatever colours it uses, the map draws it in ink. Uploads are
cleaned on the server: only shapes and text are kept, and scripts, links,
images, styles, ids and event handlers are taken out. On a wide screen
one or two floors sit side by side; otherwise buttons switch floors.

**The key** tells pins apart by shape, not colour: a candle that burns or
sleeps, footprints (*someone is about*), a gramophone (*music plays*) and
paw prints (*the dogs*: a presence pin whose label mentions a dog, pup or
paw). Anyone at the wall can tap a candle to light or snuff it; every
display follows.

**Edit Pins** (next to *the dogs* in the key) needs the dashboard's admin
password: it asks for it on the wall if this display isn't signed in.
While editing, the button reads **Done Editing** and the floors show a
crosshair: tap a floor to drop a pin, then give it a label, a type
(Candle, Presence or Media) and, optionally, a Home Assistant entity id;
drag a pin to move it (arrow keys nudge the selected one); **Delete** asks
twice. Pins are stored as percentages of the floor's drawing, so they stay
put at any screen size and when the drawing is replaced.

**Candles that switch lights.** With Home Assistant's address and a
long-lived access token saved (Admin → Big Screen → Calendar · Immich ·
Map; make the token on your Home Assistant profile page under Security),
a candle can be linked to a light: in Edit Pins, the candle's **Light it
switches** list shows every `light.*` entity with its name and whether
it's on (or type an entity id by hand, or leave it *Not linked*).
Tapping a linked candle on the wall turns that light on or off
(`light.turn_on` / `light.turn_off`), and the map shows each linked
candle the way its light is, so a light switched elsewhere shows up on
an open map within about 15 seconds. If Home Assistant isn't set up or
can't be reached, candles still light and snuff on the map, and the
wall says what went wrong. The token and Home Assistant's address stay
on the server: the wall only learns that a candle is linked, and the
entity id is shown only to a signed-in admin. Outpost Hub only switches
lights; it doesn't run scenes or scripts.

**Trusted networks.** The display, its live updates, its task buttons and
the voice webhook only answer devices on the networks listed in **Trusted
networks** (`403` otherwise). `private` (the default) means the home
network: 10/8, 172.16/12, 192.168/16, 169.254/16, Tailscale's 100.64/10,
IPv6 ULA and link-local, and the server's own machine. Add addresses or
ranges separated by commas (`private, 203.0.113.0/24`), or `any` to allow
everywhere. Behind a reverse proxy, every address the proxy forwards
(`X-Forwarded-For`, `X-Real-IP`, `True-Client-IP`, `Forwarded`) must be
trusted too, so a made-up header can't let anyone in, and anything that
came through a Cloudflare Tunnel (`CF-Connecting-IP`) is refused. A
signed-in admin can open the display from anywhere; the webhook can't use
that.

The wall also ignores long presses, text selection, image dragging and
pinch-zoom, so leaning on the screen doesn't pop anything up.

**Voice assistant.** Two ways to connect one, e.g.
[Linux Voice Assistant](https://github.com/OHF-Voice/linux-voice-assistant)
or Home Assistant:

- **WebSocket** (optional): the display's browser connects to
  `voice_ws_url`, Linux Voice Assistant's event feed (`ws://127.0.0.1:6055`
  when it runs on the display's own computer). The feed sends
  `{"event": "...", "data": {...}}` frames: the Talk button follows
  `wake_word_detected`/`listening`, `thinking`, `tts_speaking` and
  `idle`/`tts_finished`; `stt_text` and `tts_text` show what was said and
  the answer in a card above the dock; `timer_ticking`, `timer_updated`
  and `timer_ringing` put the assistant's own timers in the header,
  counted down on the page, and a ringing one fills the
  screen with a **Stop** button. Tapping Talk sends
  `{"command":"start_listening"}`, or `{"command":"cancel_run"}` while it's
  busy; Stop sends `{"command":"stop_timer_ringing"}`. Talking to the
  assistant also stops a ring, and the page gives up on one after two
  minutes. The assistant plays its own alarm, so these don't chime. The
  state it replays when the page connects is ignored, and a state that goes
  quiet (15 seconds listening, a minute thinking or speaking) falls back
  to idle.
- **AI endpoint** (optional): without an open WebSocket, tapping Talk
  makes the server POST `{"source":"outpost-hub","action":"talk"}` to
  `ai_endpoint_url` (at most once every 3 seconds).

The **webhook** lets the assistant act on every open display at once:

```bash
curl -X POST http://outpost.lan:8080/api/big-screen/voice/webhook \
  -H "Authorization: Bearer $WEBHOOK_TOKEN" -H 'Content-Type: application/json' \
  -d '{"action":"start_timer","seconds":300,"label":"Pasta"}'
```

| Action | Fields | Effect |
|---|---|---|
| `start_timer` | `seconds` (1–86400), `label` | Adds a countdown to the header; when done it chimes and fills the screen with a **Stop** button. At most 10 run at once. |
| `cancel_timer` | `id` or `label`; neither cancels all | Removes timers. |
| `announce` | `text` (up to 280 characters), `seconds` (default 12, up to 300) | Shows the text full screen; a tap dismisses it. |
| `refresh` | `target`: `tasks` (default), `calendar`, `map`, `front` or `page` | Reloads the task list, the calendar, the Home Map, the front page's words, or the whole page. |
| `tonight_supper` (or `supper`) | `text` (up to 120 characters; `""` clears it) | Sets tonight's special for today; the weekly menu is back tomorrow. |
| `voice_state` | `state`: `idle`, `listening`, `thinking`, `speaking` | Shows the assistant's state on the Talk button. |

The answer is `{"ok": true, "event": {…}, "displays": <open displays>}`
(with `supper` for `tonight_supper`).
The webhook answers `404` while the Big Screen is off, `403` from outside
the trusted networks or until a token is generated, `401` for a missing or wrong token and `400` for a bad
action. Timers live in memory: a restart clears them.

Displays get these as Server-Sent Events from `/api/big-screen/events`
(the current timers and voice state first, then each change), and
reconnect by themselves. The Big Screen settings are in `dashboard.db` and
in backups; restoring a backup from before the Big Screen existed keeps the
current settings.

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
- **Move a card to another tab** with its **Tab** menu, while the
  [Tabs](#tabs) add-on is on.
- **Hide a card** with **Hide**. **Show hidden** lists hidden cards, plus
  hosts kept off the dashboard by `show_unconfigured = false`. **Unhide**
  puts a card back in the chosen group.

- **Rename a card** by typing in its name box. Clear the box to go back
  to the name made from the address (`home-assistant.lan` → "Home
  Assistant").
- **Change a card's icon** by clicking the icon (see below).
- **Give a card an animation** with its ✨ button (see
  [Card animations](#card-animations)).
- **Add a card** of your own, such as a favourite blog, with **+ Add card**
  at the very bottom (see [Custom cards](#custom-cards)).

**Save changes** writes everything at once. **Cancel** (or Esc) discards
your edits.

What a save writes, in one database transaction: the group order and, for
each card, its group, position (10, 20, 30…), whether it's hidden, and its
name, icon, animation or tab if you changed them.

What can go wrong:

- **Someone changed the dashboard in the meantime:** if another tab saved,
  or a backup was restored, after you clicked Edit, the save is refused and
  you're asked to reload. Nothing is overwritten.
- **The write fails:** the error is shown and nothing changes.

### Custom cards

Not everything worth a card is behind Caddy. **+ Add card**, at the very
bottom of the page in Edit mode, opens a form for a link card:

- **Title** and **URL** (required). The URL must be an `http://` or
  `https://` address with a host name; `javascript:`, `data:` and other
  kinds of links are refused, by the form and by the server.
- **Group** (optional): pick an existing group or type a new one; empty
  means the default group. A new card goes last in its group.
- **Icon** (optional): the same choices as other cards: an icon name such
  as `plex` (bundled, or from `icon_base_url`), an image uploaded with
  **Upload…** (stored like [Custom icons](#custom-icons)), or nothing for a
  letter badge.
- **Description** and **Hidden** (optional).

The card is saved as soon as you click **Add card**, into the
`custom_cards` table of `dashboard.db`, and appears in the editor; any
layout changes you haven't saved yet are kept. From there it behaves like
any other card: move it with the arrows, its group menu or by dragging,
hide or unhide it, change its icon, and **Save changes**. Its ✎ button
opens the same form to change its title, link, group, icon, description or
visibility, or to **Delete card**. Custom cards can't have animations.

On the dashboard, custom cards are sorted with the others (group order,
then position, then name) and show the link's host name, such as
`blog.example.com`. They're included in backups, and saving or deleting one
never touches the services Caddy reports.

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
- **Cleanup:** uploads no service or custom card uses any more are deleted on a later save,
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
internal/addons/   header add-ons: the list, and the weather provider interface
internal/donetick/ Donetick API client: fetch, top-3 order, complete, cache
internal/bigscreen/ the Big Screen's live state: timers, announcements, voice state, event subscribers, The Note's edits
internal/calendar/  the Big Screen calendar: the Provider interface, BeaconCal (read, and write with a write key), the wall's own events and the two combined
internal/immich/   Immich API client: albums, an album's photos, the picture of the day, this day in years past
internal/weather/  Open-Meteo client: the current weather, today's high and low, place lookup
internal/tandoor/  Tandoor Recipes client: the day's meal plan, a recipe's ingredients and steps
internal/beaconcal/ BeaconCal API client: fetch, events by local date, cache, event writes
internal/linkding/ Linkding API client: bookmark search, cache
internal/caddy/    admin API client, cached host discovery
internal/service/  merges discovered hosts with overrides, groups and sorts
internal/server/   net/http routes, templates, JSON API, health check
web/               embedded templates, CSS, JS and icons
web/rive/          header badges (outpost*.riv), card animations (cards/) and the vendored Rive runtime
tools/rivgen/      generates the built-in .riv files in web/rive
```

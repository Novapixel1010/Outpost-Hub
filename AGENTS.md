# AGENTS.md

A guide for AI coding agents (and people) working on Outpost Hub. Read it
before changing anything. `README.md` is the user-facing manual: every
endpoint, setting and screen is described there. This file explains how
the code is laid out, the rules it follows, and how to ship a change.

## What this is

Outpost Hub is a self-hosted home dashboard. It discovers the services
behind a Caddy reverse proxy (through Caddy's Admin API) and shows them as
cards, with optional add-ons (Donetick chores, a Time & Date card with
calendar sync, Linkding bookmark search, Tabs). It also has a `/big-screen`
family wall display laid out as a newspaper front page: weather, a
masthead and clock, an Immich photo from this day in years past, the day
ahead (BeaconCal plus events added on the wall), a chore report from
Donetick, tonight's supper (with Tandoor Recipes' meal plan and recipe
pop-up), a countdown and the handwritten note, plus
timers (a Timers card when two or more run), the Home Map, an idle
newspaper, and a voice assistant.

It is **one Go binary**: Go `net/http`, Go `html/template` pages, vanilla
JS and CSS, and SQLite through `modernc.org/sqlite` (pure Go, no CGO).
Static files and templates are embedded with `embed`.

## Hard rules

These have been asked for explicitly. Don't break them.

- **Single binary, no CGO.** `CGO_ENABLED=0 go build ./cmd/server` must
  keep working. No second database, no second backend process, no Bun or
  Node at runtime.
- **No frameworks on the frontend.** Go templates plus vanilla JS (IIFEs,
  no build step). Don't add React or TypeScript to the simple
  server-rendered parts.
- **Secrets never reach the browser.** This covers the Donetick token
  (household and per-person), BeaconCal, Immich and Linkding keys, the
  Home Assistant token, and the voice webhook token. Don't put them in page markup, JS, or any
  unauthenticated response. Admin `GET` responses report only
  `*_token_set`. Admin inputs show *Saved: leave blank to keep it*. A
  blank field keeps the value and `""` (the **Remove** button) deletes it.
  Settings `String()`/`GoString()` print *set* or *unset*, never the value.
- **PINs** (4 digits, Big Screen) are stored only as bcrypt hashes, sent
  only in JSON POST bodies (never a URL), checked server-side, and never
  returned. Three wrong PINs lock that person for 10 s.
- **Writes need auth.** Admin settings use `protected(...)` (401 without
  a session) plus `checkSameOrigin` (403). Wall endpoints use
  `wallAllowed` (the trusted-network fence, 403) and same-origin JSON.
  An unauthenticated `POST` must never change settings.
- **Escape untrusted text.** Names, chore titles, events, captions and
  transcripts are set with `textContent`, never `innerHTML` with data.
- **Don't change unrelated behaviour.** Leave these alone unless the task
  is about them:
  - the main `/` dashboard;
  - Caddy Admin API discovery;
  - the card grid and custom cards, and custom `96×96` icons;
  - base and Rive themes, snow;
  - the Donetick task banner, Linkding search and the Tabs add-on;
  - the `VACUUM INTO` backup/restore.
- **Per-person Donetick tokens never fall back** to someone else's token.
  A person without a token gets a setup message.

## Layout

```
cmd/server/main.go        flags/env, opens config + store, starts the server
internal/config/          the Config types, validation, config.toml parsing
  config.go, cards.go, tabs.go, riveloop.go, bigscreen.go (BigScreen, Member)
  frontpage.go            front page settings, TonightSupper, ResolveCountdown
  store.go                config.toml file store (read-only seed source)
internal/store/           SQLite: schema, migrations, load/save, backup, restore
  store.go                schema (CREATE TABLEs), ALTER list, load*/write*
  restore.go              restore from a backup (keepNote, keepWallEvents)
  note.go, events.go      Big Screen note and wall-added calendar events
  mapdata.go              Home Map floors and pins (own tables, restored apart)
internal/server/          HTTP handlers; routes are in server.go New()
  server.go               routes, CSP, checkSameOrigin, writeJSON/writeError
  addons.go, search.go, tabs.go, cards.go, themes.go, rive.go, backup.go
  bigscreen.go            /big-screen page, settings GET/PUT, roster, people board
  bigscreen_tasks.go      Donetick proxy, complete (PIN), account list
  bigscreen_cal.go        calendar + Add Event + BeaconCal writes
  bigscreen_more.go       timers, note, photo of the day
  bigscreen_map.go        Home Map: floors (Admin), pins (Edit Pins)
  bigscreen_ha.go         Home Assistant lights list, candle toggle, live sync
  bigscreen_front.go      front page: /front (supper, countdown, weather),
                          Open-Meteo cache, place lookup, webhook supper
  bigscreen_tandoor.go    Tandoor: daily pull (Server.Run), Force Pull, cache
  wallnets.go             trusted-network fence for the wall
internal/service/         Caddy discovery -> cards, layout, tabs
internal/caddy/           Caddy Admin API client
internal/donetick/        Donetick client (chores, complete, members, history)
internal/beaconcal/       BeaconCal client (read, write, access check)
internal/calendar/        calendar providers: BeaconCal, Local (wall), Combined
internal/immich/          Immich client (albums, picture of the day)
internal/homeassistant/   Home Assistant client (light.* states, turn_on/off)
internal/weather/         Open-Meteo client (current weather, high/low, geocoding)
internal/tandoor/         Tandoor Recipes client (meal plan, recipe ingredients/steps)
internal/floorplan/       floor SVG sanitizer (allowlist of shapes and text)
internal/linkding/        Linkding search client
internal/bigscreen/       Big Screen SSE hub (timers, announcements) and note ops
internal/auth/            admin sign-in, sessions, client keys, rate limits
internal/icons/           custom icon uploads (resized to 96×96)
web/templates/            index.html (dashboard + Admin), big-screen.html
web/static/               app.js, edit.js (Admin + Edit mode), addons.js,
                          big-screen.js/.css, big-screen-front.css (the
                          newspaper layout), big-screen-map.js/.css (the
                          Home Map), style.css, motion.js, snow.js
web/themes/, web/rive/    built-in CSS themes and Rive animation files
tools/rivgen/             generator for the built-in .riv files
docker/                   Dockerfile and compose.yaml
```

## How things fit together

- **Config flow.** `config.toml` seeds a new database. After that, the
  SQLite database (`dashboard.db` next to the config) is the source of
  truth. `s.db.Get()` returns a `config.Config` snapshot. Changes go
  through `s.db.Update(ctx, expectVersion, func(*config.Config) error)`,
  which validates and writes the whole state in one transaction.
- **Store.** `store.State` mirrors `config.Config`: `stateOf` goes one way,
  `apply` the other. A setting usually touches:
  1. the field on the config struct (with a default in
     `Default*()` if it isn't the zero value);
  2. validation in `internal/config`;
  3. the column in the `CREATE TABLE` in `store.go`;
  4. the idempotent ALTER list (`{"table", "column", "TYPE ... DEFAULT ..."}`);
  5. the loader (guard with `hasColumn` so old databases and old backups
     still load) and the writer (`INSERT ... ON CONFLICT DO UPDATE`, and
     count the `?` placeholders);
  6. the settings `GET` map and the `PUT` input struct (pointer fields:
     `nil` means "leave it");
  7. the Admin form in `index.html`, plus reset/submit in `edit.js`;
  8. a test in `internal/store` (round trip) and `internal/server`.
- **Schema version.** `PRAGMA user_version` is `schemaVersion` in
  `store.go` (14 now: 14 added the Home Map's `big_screen_floors` and
`big_screen_map_pins`). New columns can use the
  ALTER list at the current version. Bump the version (and document it in
  the comment above `schemaVersion`) when you add tables or change a
  meaning. Never reuse or drop a column silently: restores of older
  backups must still work (see `restore.go` and the `has*` flags on
  `State`).
- **Backups** are `VACUUM INTO` copies with admin secrets stripped
  (`stripAdmin`). Restore validates, rebuilds a fresh DB from the backup's
  State, and keeps the live note and wall events. New tables must be added
  to backup/restore deliberately.
- **Big Screen live updates.** `internal/bigscreen.Hub` fans out
  Server-Sent Events (`/api/big-screen/events`). Call
  `s.big.hub.Apply(bigscreen.Action{Action: "refresh", Target: "tasks"|"calendar"|"map"|"front"|"page"})`
  after a change so every display reloads that part.
- **Caching.** Donetick lists are cached per token (30 s), the people
  board 30 s, the calendar 60 s, and BeaconCal has its own cache. Call the
  `forget*()` helpers after writes.

## Donetick facts (verified against Donetick's `chore/api.go`)

- The external API is `/eapi/v1/...`, with the token in a `secretkey`
  header. `GET /eapi/v1/chore` lists the circle's chores.
- `POST /eapi/v1/chore/{id}/complete` credits the **token's owner** unless
  `completedBy` is set. We never send `completedBy`. Completing,
  `PUT /eapi/v1/chore/{id}` and `GET /eapi/v1/circle/members` need a
  **Donetick Plus** account (`RequirePlusMemberMiddleware`). A 400 carries
  `{"error": "..."}`, e.g. *User is not assigned to chore* or *Chore is out
  of completion window* (`donetick.RefusedError.Friendly`).
- There is no "who am I" endpoint, so each roster person is linked to a
  Donetick user id (picked in Admin from `circle/members`, or typed).
- Who may tick a chore off on the wall: the person whose user id the chore
  is assigned to (or one of its rotating assignees), or anyone with a token
  when no one is assigned (`mayComplete`/`whoCan` in `bigscreen.go`).
- `/api/v1/chores/history` (done today) is not an eapi route and may not
  accept API tokens; the board treats it as optional.

## BeaconCal facts

- Keys are read-only or read & write (`bcal_` prefix; old `bcal_ro_` keys
  still work). Reads use `GET /api/v1/events` and `/api/v1/calendars`.
  Writes use `POST /api/v1/events` and `DELETE /api/v1/events/{id}`.
  Errors look like `{"error":{"code","message"}}`. A read-only key gets
  403 `read_only_key`.
- The non-destructive access check is `DELETE /api/v1/events/0`: 400 for
  a write key, 403 `read_only_key` for a read-only key, 405 for an old
  BeaconCal.

## Front page facts

- The wall's words come from `GET /api/big-screen/front`; the photo,
  calendar and chores from their own endpoints. Rules live in pure
  helpers in `internal/config/frontpage.go` (`TonightSupper`,
  `ResolveCountdown`, `CountdownTitle`, `DaysUntil`), unit-tested there.
- Supper: tonight's override only on its own date, else the weekly menu
  (Sunday first, stored as JSON), else "No supper planned yet".
- Countdown: pinned wins while its date is today or later; otherwise the
  nearest `#countdown`/`#milestone` calendar event (two `calendar.MaxRange`
  windows ahead). The tag is stripped from the title.
- Weather: Open-Meteo, no key, cached 15 min (5 min after an error);
  `OUTPOST_OPEN_METEO_URL` / `OUTPOST_OPEN_METEO_GEOCODING_URL` point at a
  self-hosted one (or a fake in E2E tests).
- The voice webhook's `tonight_supper` writes the setting through
  `db.Update` and broadcast `refresh` → `front`.
- Supper order (`BigScreen.TonightSupper`): tonight's override, then
  Tandoor's cache for today, then the weekly menu, then "No supper
  planned yet". `Supper.Recipes` indexes the cached recipes that go with
  it (an override only gets the ones it names).

## Tandoor facts (checked against Tandoor's `serializer.py` and `api.py`)

- `GET /api/meal-plan/?from_date=&to_date=` with `Authorization: Bearer
  <token>`; the answer is a page (`{"results": [...]}`) or a plain array.
  Both query dates filter on the entry's **end** (`to_date__date`), so we
  ask a week ahead and keep entries whose `from_date`..`to_date` covers
  today. Dates may be `YYYY-MM-DD` or date-times.
- Entries have `title`, `note`, `recipe` (`{id, name}` or null),
  `meal_type` (`{name}`) and the older `meal_type_name`.
- `GET /api/recipe/<id>/`: `servings`, `working_time`, `waiting_time`,
  `steps[]` (`name`, `instruction` in Markdown, `time`, `order`,
  `ingredients[]` with `food`, `unit`, `amount` (a Decimal: number or
  string), `note`, `is_header`, `no_amount`, `original_text`).
- The daily pull runs in `Server.Run` (started by `main`, not by tests).
  The cache lives in `big_screen_settings` and is written through
  `db.Update`; a pull checks the address, token and meal type haven't
  changed meanwhile. Tests call `s.dailyTandoorPull` directly.

## Home Assistant facts

- REST API with `Authorization: Bearer <long-lived token>`. Lights come
  from `GET /api/states` (filtered to `light.*`). Switching uses
  `POST /api/services/light/turn_on` (or `turn_off`) with
  `{"entity_id": "light.x"}`. 401 means a bad token.
- A candle pin is linked when its `entity_id` is a `light.*`. Toggling
  always updates the pin in SQLite; a Home Assistant failure
  is reported (`"ha": {"ok": false}`), never fatal. The map reflects live
  states through a 5 s cache (`haCache`); the wall polls every 15 s while
  the map is open and a candle is linked.

## Checks before every commit

Run all of these and fix anything they report:

```bash
gofmt -l .
```

```bash
go vet ./...
```

```bash
go test -race ./...
```

```bash
CGO_ENABLED=0 go build -o /tmp/outpost-hub ./cmd/server
```

If the Go toolchain tries to download a newer version, prefix the
commands with `GOTOOLCHAIN=local`.

For UI changes, also run the app and check it in a browser. Templates and
static files are **embedded**, so rebuild the binary after editing them.
Run it like this:

```bash
OUTPOST_PORT=8099 OUTPOST_CONFIG=/tmp/oh/config.toml OUTPOST_ADMIN_PASSWORD=test /tmp/outpost-hub
```

Then point it at fake services: small HTTP servers that answer like
Donetick, BeaconCal and Immich. Playwright end-to-end scripts are a good
way to do this. Check the main dashboard, Admin, and `/big-screen` at
desktop and phone widths (no sideways scroll), and check that the browser
console has no errors. The end-to-end scripts used during development
aren't in the repo; write new ones in a scratch folder.

Server tests use fakes in `*_test.go` (`fakeBigScreenDonetick`,
`fakeWritableBeaconCal` and others). Extend those fakes rather than
calling real services. Useful helpers include `send`, `signedIn()`,
`putBigScreen`, `onLAN` and `newTestServerStore`.

## Shipping a change

1. Branch from `dev`. PRs target **`dev`**, not `main`.
2. Keep one feature set per PR. Write the code, tests, README section and
   Admin hint together.
3. Update `README.md`: the endpoint list, *Where settings live*, and the
   feature's section.
4. Run every check above, plus a browser check for UI changes.
5. Commit messages: a short subject (`Area: what changed`) and a body that
   says why.
6. In the PR description, list the user-visible changes, the API and
   storage changes, security notes, and what was tested (and what was only
   tested against fakes).

## Style

- Go: small packages, errors in plain words meant for the person reading
  them ("Donetick didn't take that: ..."). Use `capitalize(err.Error())`
  when an error is shown to users. Admin-only detail goes behind
  `s.auth.Authenticated(r)`.
- JSON handlers: check the `Content-Type` (415), use
  `http.MaxBytesReader`, `DisallowUnknownFields`, and `writeJSON` or
  `writeError`.
- JS: IIFEs (`(function () { ... })()`), `el(...)` helpers, `textContent`, `fetch` with
  `Accept: application/json`, `reauth()` on 401. No inline event
  handlers: the CSP (`script-src 'self'`) blocks them.
- CSS: the dashboard uses tokens in `style.css` (`var(--accent)` and
  others). The wall uses `--bs-*` tokens in `big-screen.css` (dark glass,
  amber accent).
- Accessibility: real buttons, `aria-label`s on icon controls, visible
  focus, and hit targets of 44px or more on the wall.

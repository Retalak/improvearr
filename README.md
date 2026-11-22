# improvearr

An *arr-style companion for **Sonarr** and **Radarr** that takes over *upgrades* and makes them more selective.

improvearr watches new releases from **Prowlarr** and **autobrr** and asks Sonarr/Radarr whether each one would be an upgrade under your existing **quality profiles and custom formats**. It then adds rules of its own before it pushes the release back to the *arr to grab:

| Rule | What it does |
|---|---|
| **Upgrade limit** | Upgrade one episode/movie at most *N* times (`max_upgrades`). |
| **Delay** | Hold a qualifying upgrade for a set time (`delay`) so better releases can replace it. The best release is pushed when the hold ends. |
| **Schedule** | Push upgrades only inside allowed time windows (`schedule.windows`, timezone aware, windows can wrap past midnight). |
| **Playback gate** | Ask **Tracearr** whether anyone is watching the episode/movie (or the series, or anything) and wait until they stop. |
| **Min score gain** | Require custom-format-only upgrades to gain more than the profile's own minimum (`min_format_score_gain`). |

Every rule can be set globally and overridden per Sonarr/Radarr instance.

## How it works

```
 Prowlarr (poll) ─┐                       ┌──────────── Sonarr / Radarr ───────────┐
 autobrr (push) ──┼─► improvearr ─ parse ─►  /api/v3/parse  (quality, CFs, score)    │
 manual/API ──────┘        │        ◄──── /episodefile, /moviefile, /qualityprofile  │
                           │                                                          │
            upgrade? ──► limits ──► hold (delay) ──► schedule? ──► Tracearr: watching?│
                                                                   │                  │
                                                     best release ─┴─► /api/v3/release/push
                                                                       (the *arr decides again and grabs)
```

1. **Intake.** A release arrives from Prowlarr polling, an autobrr action, or `POST /api/v1/releases`.
2. **Evaluate.** improvearr calls the *arr's `/api/v3/parse` to get the matched series/episodes or movie, the detected quality, and the custom format score. It compares that against the existing file and the quality profile the same way the *arrs do: quality rank (groups count as equal), cutoff, propers/repacks, `minFormatScore`, `cutoffFormatScore` and `minUpgradeFormatScore`. It then checks the upgrade limit.
3. **Hold.** A qualifying release is held until the delay ends. The delay starts with the *first* qualifying release for that episode/movie, so later releases join the same hold.
4. **Gate.** When the hold ends, improvearr checks the schedule and Tracearr. If either blocks, the release stays held and is retried every `tick_interval`, up to `max_hold`.
5. **Push.** The best held release goes first (quality rank, then CF score, then revision). improvearr re-evaluates it against the current library state, then sends it to `/api/v3/release/push`. The *arr runs its own decision engine one last time and grabs it. The other held releases are marked *superseded*.

Releases for items that have **no file yet** are passed straight through (`missing: passthrough`). That lets improvearr act as your only RSS feed without delaying new episodes.

## Recommended setup

To make improvearr the *only* path for upgrades, stop Sonarr/Radarr from grabbing upgrades on their own RSS sync:

1. In **Prowlarr → Settings → Apps → Sync Profiles**, create a profile with **RSS disabled** (keep Automatic/Interactive Search enabled) and assign it to your Sonarr/Radarr apps.
   Alternatively, turn off *Enable RSS* on each indexer in Sonarr/Radarr.
2. Leave **"Upgrades Allowed"** turned *on* in your quality profiles. improvearr uses the profiles to decide, and the *arr still has to approve the final push.
3. Point improvearr at Prowlarr (polling) and/or autobrr (see below). With `missing: passthrough`, new episodes and movies still flow through immediately.

### autobrr

Pick one of two options:

- **Sonarr/Radarr action (simplest).** Add a Sonarr or Radarr action, set the host to `http://improvearr:7979/compat/<instance-name>`, and use improvearr's API key. improvearr accepts the same `/api/v3/release/push` call autobrr would send to the *arr.
- **Webhook action.** Use `POST http://improvearr:7979/api/v1/webhook/autobrr?apikey=<key>` with this payload:
  ```json
  {"release_name":"{{ .TorrentName }}","download_url":"{{ .TorrentUrl }}","magnet":"{{ .MagnetURI }}",
   "indexer":"{{ .Indexer }}","size":"{{ .Size }}","type":"sonarr"}
  ```
  Use `"instance":"<name>"` instead of `"type"` to target a single instance.

### Tracearr

Create a public API key in Tracearr (Settings). improvearr calls `GET /api/v2/public/streams` with `Authorization: Bearer trr_pub_…`. It matches streams by TVDB/TMDB/IMDB ID, falls back to the normalised title, and for TV also checks season/episode. If Tracearr can't be reached, improvearr does **not** push (it fails closed).

## Running

```bash
cp config.example.yml config.yml   # fill in URLs and API keys
make all                           # builds the UI (web/) and the Go binary
./bin/improvearr -config config.yml
```

Open http://localhost:7979. **Queue** lists held releases with their countdown and why they are waiting, with buttons to push now or reject. **Pushed**, **Rejected** and **All releases** show history. **Config** shows the effective settings without secrets.

Docker: `docker compose -f docker-compose.example.yml up -d --build` (the config goes in `./config/config.yml`).

### Development

```bash
make test                 # go vet + unit/integration tests
go run ./cmd/improvearr   # backend on :7979
cd web && npm run dev     # UI with hot reload on :5173, proxies /api to :7979
                          # put VITE_API_KEY=<key> in web/.env.local
```

## Layout

```
cmd/improvearr/        entrypoint
internal/config/       YAML config, per-instance rule overrides, schedule windows
internal/arr/          Sonarr/Radarr API client + quality profile ranking
internal/engine/       upgrade evaluation, hold/delay, gates, push (most of the logic)
internal/sources/      Prowlarr poller
internal/tracearr/     Tracearr public API client
internal/store/        SQLite (pure Go, no CGO): candidates + upgrade history
internal/api/          REST API, autobrr webhooks, embedded UI
web/                   React + Vite UI (built into internal/web/dist)
```

## Known limitations / roadmap

- [ ] **Import-time playback gating.** Today the Tracearr check runs when the release is *pushed*. The *arr imports (replaces the file) when the download finishes, which may be later. Planned approach: push with a dedicated download client/category that the *arr does not auto-import, watch the queue, and trigger the import via `ManualImport` / `DownloadedEpisodesScan` once nobody is watching.
- [ ] **Custom formats that depend on size or indexer flags.** `/api/v3/parse` sees only the title, so these formats are ignored when improvearr evaluates a release. The *arr still applies them when it re-checks on push.
- [ ] **Upgrade counts** only include upgrades made through improvearr. Seeding counts from Sonarr/Radarr import history is planned.
- [ ] Editing settings from the UI (today: `config.yml`), and notifications (Discord/Apprise).
- [ ] Usenet-specific handling (works via push, but untested), plus more source types (Prowlarr per-indexer RSS, generic Torznab/Newznab).
- [ ] Optional "release age" rule (minimum age since publish, as well as the delay from first seen).

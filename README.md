<p align="left">
  <img alt="improvearr" src="docs/logo-dark-solid-bg.png" width="300px" />
</p>

An *arr-style companion for **Sonarr** and **Radarr** that takes over *upgrades* and makes them more selective.

improvearr watches new releases from **Prowlarr** and **autobrr**. For each one, it asks Sonarr/Radarr whether the release would be an upgrade under your existing **quality profiles and custom formats**, then adds rules of its own.

> [!NOTE]
> **AI-generated code.** improvearr was written with an AI coding assistant. It has tests, but it may still have bugs or behave in ways you don't expect. improvearr can download, import and replace files in your library, so start with `dry_run: true`, keep backups, and review what it does before relying on it.

> [!WARNING]
> **Beta software.** improvearr is in beta, and not every feature has been extensively tested. Reasonable testing, security measures and vulnerability scanning have been done, but there may be rough edges. Please report any bugs or security issues you find.

## Installing

improvearr runs as a single program with a built-in web UI, listening on port `7979`. It keeps its settings in `config.yml` and its state in an SQLite database (`improvearr.db`) next to it. Pick one of these:

- **[Docker Compose](#docker-compose-recommended)** (recommended) or **[docker run](#docker-run)**: images for `linux/amd64`, `linux/arm64` and `linux/arm/v7`.
- **[Release binary](#release-binary)**: Linux (amd64, arm64, armv7), macOS (Intel and Apple Silicon) and Windows (amd64, arm64).
- **[Build from source](#build-from-source-advanced)** (advanced).

Then [set up Sonarr/Radarr and your sources](#setup) and start in [dry run](#dry-run).

### Docker Compose (recommended)

1. Make a folder for improvearr's config and give it to the user the container runs as (`1000`):
   ```bash
   mkdir -p improvearr/config && cd improvearr
   ```
   ```bash
   curl -fsSL -o config/config.yml https://raw.githubusercontent.com/Retalak/improvearr/main/config.example.yml
   ```
   ```bash
   sudo chown -R 1000:1000 ./config
   ```
2. Edit `config/config.yml`: the URLs and API keys of Sonarr/Radarr, your download clients, and Prowlarr/Tracearr if you use them. Leave `dry_run: true` on for now.
3. Save this as `docker-compose.yml` (it's also in the repository as [`docker-compose.example.yml`](docker-compose.example.yml)):
   ```yaml
   services:
     improvearr:
       image: ghcr.io/retalak/improvearr:latest
       container_name: improvearr
       restart: unless-stopped
       ports:
         - "7979:7979"
       environment:
         - TZ=Europe/London
       volumes:
         - ./config:/config
   ```
   Put it on the same Docker network as Sonarr, Radarr and your download clients, so improvearr can reach them by container name (`http://sonarr:8989`).
4. Start it, then open `http://<host>:7979` and set up a login:
   ```bash
   docker compose up -d
   ```

**Image tags**

| Tag | What it is |
|---|---|
| `latest` | The newest stable release. |
| `0.1.0` | That exact release. Pin this to upgrade only when you choose. |
| `0.1` | The newest `0.1.x` release. |
| `edge` | The latest build of the `main` branch. May be unstable. |

**User and permissions.** The image runs as user and group `1000`, not root, and `/config` must be writable by it. If it isn't, improvearr stops at start-up with `permission denied (improvearr runs as user 1000: …)`. A new named volume is owned by `1000` already. To run as another user, set `user: "<uid>:<gid>"` in the compose file and give the folder to that user.

**Logs:** `docker logs improvearr`. The activity log is also in the UI's *Logs* tab and in `config/improvearr.log`.

### docker run

```bash
docker run -d --name improvearr --restart unless-stopped \
  -p 7979:7979 -e TZ=Europe/London \
  -v "$PWD/config:/config" \
  ghcr.io/retalak/improvearr:latest
```

Prepare `./config` as in step 1 above first.

### Release binary

Each [release](https://github.com/Retalak/improvearr/releases) has an archive per system, with the program, this README, the licence and `config.example.yml`. The UI is built in, so nothing else is needed.

**Linux and macOS**

1. Download the archive for your system (`linux_amd64`, `linux_arm64`, `linux_armv7`, `darwin_amd64` for Intel Macs, `darwin_arm64` for Apple Silicon) and unpack it:
   ```bash
   tar -xzf improvearr_0.1.0_linux_amd64.tar.gz
   ```
2. Copy the example config and edit it:
   ```bash
   cp config.example.yml config.yml
   ```
3. Run it from that folder; the database and activity log are created next to `config.yml`:
   ```bash
   ./improvearr -config config.yml
   ```
4. Open http://localhost:7979.

On macOS, a binary downloaded with a browser is blocked by Gatekeeper because it isn't signed by Apple. Allow it once with:

```bash
xattr -d com.apple.quarantine ./improvearr
```

**Windows**

Download `improvearr_0.1.0_windows_amd64.zip` (or `windows_arm64`), unzip it, copy `config.example.yml` to `config.yml` in the same folder and edit it. Then run `improvearr.exe` from that folder in a terminal (PowerShell: `.\improvearr.exe -config config.yml`) and open http://localhost:7979.

**Running as a service (Linux, systemd)**

```bash
sudo useradd --system --home-dir /var/lib/improvearr --create-home --shell /usr/sbin/nologin improvearr
```
```bash
sudo install -m 755 improvearr /usr/local/bin/improvearr
```
```bash
sudo install -o improvearr -g improvearr -m 600 config.example.yml /var/lib/improvearr/config.yml
```

Edit `/var/lib/improvearr/config.yml`, then save this as `/etc/systemd/system/improvearr.service`:

```ini
[Unit]
Description=improvearr
After=network-online.target
Wants=network-online.target

[Service]
User=improvearr
Group=improvearr
WorkingDirectory=/var/lib/improvearr
ExecStart=/usr/local/bin/improvearr -config /var/lib/improvearr/config.yml
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload && sudo systemctl enable --now improvearr
```

Logs: `journalctl -u improvearr -f`.

**Checking a download.** Each release has a `checksums.txt` (`sha256sum -c checksums.txt --ignore-missing`), and every file carries signed build provenance from GitHub Actions: `gh attestation verify <file> --repo Retalak/improvearr`.

### Build from source (advanced)

Needs Go 1.26 and Node.js 22.

```bash
git clone https://github.com/Retalak/improvearr.git && cd improvearr
```
```bash
make all                           # builds the UI (web/) and the Go binary into bin/
```
```bash
cp config.example.yml config.yml   # fill in URLs, API keys, download clients
```
```bash
./bin/improvearr -config config.yml
```

To build the Docker image yourself instead, use `make docker`, or replace `image:` with `build: .` in the compose file and run `docker compose up -d --build`.

### Upgrading

- **Docker:** `docker compose pull && docker compose up -d`. With a pinned tag, change it to the new version first.
- **Binary:** stop improvearr, replace the binary, start it again.

Check the [changelog](CHANGELOG.md) before upgrading. When a new version changes the database's layout, improvearr upgrades the database itself at start-up, and first saves a copy of the old one next to it as `improvearr.db.v<N>.bak`. To go back to the earlier version, stop improvearr and put that copy back in place of `improvearr.db`. An older improvearr refuses to start with a database from a newer one, rather than risk damaging it.

`improvearr --version` prints the version you're running; the web UI shows it at the bottom of the sidebar.

## Rules

| Rule | What it does | Default | Example |
|---|---|---|---|
| `quality_profiles` | Only upgrade items that use one of these quality profiles, matched by name (case-insensitive) or ID. Items without a file are unaffected (see `missing`). `[]` in an instance re-enables every profile. | unset (every profile) | `["HD-1080p", "Ultra-HD", 4]` |
| `max_upgrades` | Upgrade one episode/movie at most *N* times through improvearr. `0` = unlimited. | `0` | `3` |
| `repacks_bypass_max_upgrades` | Let propers/repacks of the existing file's quality through even once `max_upgrades` is reached, and don't count them toward it. | `false` | `true` |
| `delay` | Hold a qualifying upgrade this long, from the first qualifying release for the item, so better releases can replace it. The best release is downloaded when the hold ends. `0` = no hold. | `0` | `6h` |
| `delay_factor` | Scale `delay` by the quality of the existing file. A file in the profile's top enabled quality (or quality group) gets the full `delay`, one in the bottom enabled quality gets `delay` × `delay_factor`, and those in between are spaced evenly, rounded down to the minute. Only enabled (checked) items count; a single ungrouped quality is one step, and a file in a disabled or unknown quality counts as the bottom. With several files (a season pack) the worst one it would replace counts. The delay is set by the first release that starts the hold. Values above `1` give lower qualities *longer* delays. `0.01`–`10`; `1` = off. The Queue tab shows the factor when you hover over the timer. | `1` | `0.5` (with `delay: 3h` and WEB 1080p / 720p / 480p groups: 3h / 2h 15m / 1h 30m) |
| `repacks_skip_delay` | Grab propers/repacks of the existing file's quality right away. The schedule and playback gate still apply. | `false` | `true` |
| `delay_bypass_quality` | Releases at or above this quality (or quality group) in the item's profile skip the delay. Ignored for profiles that don't contain it. `""` turns it off in an instance. | unset (off) | `Bluray-1080p` |
| `delay_bypass_format_score` | Releases with at least this custom format score skip the delay. With `delay_bypass_quality` also set, a release must meet both. `null` turns it off in an instance. | unset (off) | `1000` |
| `fallback_delay` | In import mode, releases beaten by a better one in the same hold stay held as fallbacks. When the release that beat them fails because of the download client (it couldn't be added, disappeared from the client, failed there or hit `download_timeout`), wait this long before a fallback takes over its episodes. If it fails or is rejected at import, or is rejected by hand, a fallback takes over at once. `0` = at once. | `15m` | `1h` |
| `max_hold` | Give up on held releases still blocked (schedule/playback) this long after their delay ended. Time spent waiting for the *arr's own download to finish (see `missing`), or for another release of the same hold, doesn't count. `0` = keep forever. | `0` | `72h` |
| `schedule.gate` | What the time windows restrict: `import`, `download` or `both`. | `import` | `both` |
| `schedule.timezone` | IANA timezone the windows are in. | system local time | `Europe/London` |
| `schedule.windows` | Allowed time windows, each with `start`/`end` (`HH:MM`) and optional `days` (`mon`…`sun`, default every day). A window whose `end` is before its `start` wraps past midnight. No windows = any time. | none (any time) | `[{days: [sat, sun], start: "22:00", end: "06:00"}]` |
| `playback.enabled` | Ask **Tracearr** whether anyone is watching and **don't replace the file (or push) until they stop**. If Tracearr can't be reached, nothing is imported. | `false` | `true` |
| `playback.scope` | What counts as "being watched": `item` (that episode/movie), `series` (any episode of the show) or `any` (anything at all). | `item` | `series` |
| `min_format_score_gain` | Require custom-format-only upgrades to gain at least this many points more than the profile's own minimum increment. | `0` | `100` |
| `pack_min_upgrade_percent` | A Sonarr season pack must be an upgrade for at least this share of its episodes that have a file (or a first download in Sonarr's queue); episodes with no file don't count. The other episodes keep their files: only the upgraded ones are imported. Rounded up, and always at least one episode. Import mode only: in push mode, and for a single file covering several episodes, every episode must be an upgrade. `1`–`100`; `100` = every episode. | `50` | `75` |
| `download_timeout` | Fail and blocklist downloads that haven't finished in this time. `0` = never. | `24h` | `12h` |
| `torrent_timeout_action` | What to do with a torrent that reaches `download_timeout`: `delete` (remove and blocklist it), `delete_if_empty` (remove and blocklist it only if it is stalled at 0%; once anything has downloaded, keep waiting for it to finish) or `none` (keep waiting). Usenet downloads are always removed. | `delete_if_empty` | `delete` |
| `remove_after_import` | Remove torrents from the client after import instead of letting them seed. Usenet jobs are always removed. | `false` | `true` |
| `reject_action` | What **Reject** in the UI does to a download improvearr already started: `keep` (leave it in the download client) or `delete` (remove it and its files). | `keep` | `delete` |
| `missing` | What to do with releases for items that have no file yet: `ignore` (leave them to the *arr's own RSS) or `passthrough` (push them straight to the *arr). With `ignore`, if the *arr is already downloading a first file, releases are judged against that download instead: better ones are held until it has been imported, then re-checked against the new file. | `ignore` | `passthrough` |

Every rule can be set globally under `rules:` and overridden per Sonarr/Radarr instance under that instance's own `rules:`. Durations use Go syntax (`90m`, `6h`, `72h`; there is no `d` unit).

## How it works

How improvearr evaluates, holds, downloads and imports releases, why you can turn *Upgrades Allowed* off in Sonarr/Radarr, and how push mode differs: see [How it works](https://github.com/Retalak/improvearr/wiki/How-it-works) in the wiki.

## Setup

1. **Download client category.** improvearr creates the `improvearr` category in qBittorrent if it's missing. In SABnzbd, create the category yourself. Its folder must be reachable from Sonarr/Radarr's containers, but **don't** set it as the category in any *arr download client.
2. **Path mappings.** If qBittorrent/SABnzbd see the downloads under a different path than Sonarr/Radarr do, add `path_mappings` to the client. A mapping can be limited to one instance.
3. **Quality profiles.** Turn **Upgrades Allowed** off and set *Media Management → Propers and Repacks* to *Do not upgrade automatically* (see [why](https://github.com/Retalak/improvearr/wiki/How-it-works#why-this-lets-you-turn-upgrades-allowed-off)). Leave RSS and autobrr pushes on for initial releases.
4. **Hardlinks.** Turn on *Settings → Media Management → Use Hardlinks instead of Copy* in Sonarr/Radarr, so imported torrents keep seeding without taking extra space.
5. **Sources.** Point improvearr at Prowlarr and/or autobrr (see below). Both are recommended. Keep `missing: ignore` (the default) so the *arr handles items that have no file yet.

### Prowlarr polling

See [Prowlarr polling](https://github.com/Retalak/improvearr/wiki/Prowlarr-polling) in the wiki: what each poll costs your indexers, and how the interval works across restarts.

### autobrr

Pick one of two options:

- **Sonarr/Radarr action (simplest).** Add a Sonarr or Radarr action, set the host to `http://improvearr:7979/compat/<instance-name>`, and use improvearr's API key. improvearr answers the same `/api/v3/system/status` (connection test) and `/api/v3/release/push` calls autobrr would send to the *arr. `<instance-name>` must match the `name` of a `sonarr`/`radarr` entry in improvearr's config; the connection test fails with a 404 otherwise. With a [`url_base`](#reverse-proxy), include it: `http://improvearr:7979/improvearr/compat/<instance-name>`.
- **Webhook action.** Use `POST http://improvearr:7979/api/v1/webhook/autobrr?apikey=<key>` with this payload:
  ```json
  {"release_name":"{{ .TorrentName }}","download_url":"{{ .TorrentUrl }}","magnet":"{{ .MagnetURI }}",
   "indexer":"{{ .Indexer }}","size":"{{ .Size }}","type":"sonarr"}
  ```
  Use `"instance":"<name>"` instead of `"type"` to target a single instance.

Releases sent to improvearr (both autobrr options and `POST /api/v1/releases`) can be up to 64 KiB of JSON. A real release, even one with a long magnet link, is a few KiB. A larger request is refused with `413 Request Entity Too Large`.

### Tracearr

Create a public API key in Tracearr (Settings). improvearr calls `GET /api/v2/public/streams` with `Authorization: Bearer trr_pub_…`. It matches streams by TVDB/TMDB/IMDB ID, falls back to the normalised title, and for TV also checks season/episode.

## Dry run

Start with `dry_run: true` (the example config has it on): improvearr then evaluates and holds releases as usual, but doesn't download, push, import or remove anything on its own. See [Dry run](https://github.com/Retalak/improvearr/wiki/Dry-run) in the wiki for what still happens for real and what to expect when you turn it off.

## Running

See [Installing](#installing) to get improvearr running, then open http://localhost:7979 (or your server's address). These wiki pages cover using it:

- [Running](https://github.com/Retalak/improvearr/wiki/Running): the web UI's tabs
- [API key](https://github.com/Retalak/improvearr/wiki/API-key)
- [UI login](https://github.com/Retalak/improvearr/wiki/UI-login)
- [Allowed host names](https://github.com/Retalak/improvearr/wiki/Allowed-host-names)
- [Keeping secrets out of the config file](https://github.com/Retalak/improvearr/wiki/Keeping-secrets-out-of-the-config-file)
- [Config changes](https://github.com/Retalak/improvearr/wiki/Config-changes), including editing settings in the UI
- [Release history](https://github.com/Retalak/improvearr/wiki/Release-history)
- [Activity log](https://github.com/Retalak/improvearr/wiki/Activity-log)

### Reverse proxy

On its own subdomain (`improvearr.example.com`), improvearr needs no extra settings. To serve it under a sub path such as `https://example.com/improvearr/`, set `url_base` and have the proxy pass the path through unchanged:

```yaml
server:
  url_base: /improvearr   # or IMPROVEARR_URL_BASE=/improvearr
```

Everything then lives under the base: the UI, `/improvearr/api/v1/...` and `/improvearr/compat/<instance>/...`, so update autobrr and other webhook URLs to include it. Requests outside the base get a 404. Changing `url_base` needs a restart.

nginx (note: no trailing slash on `proxy_pass`, so the `/improvearr` prefix is kept):

```nginx
location /improvearr/ {
    proxy_pass http://improvearr:7979;
    proxy_set_header Host $host;
    proxy_http_version 1.1;
    proxy_read_timeout 1h;   # keeps the live Logs stream open
}
```

Caddy:

```caddy
handle /improvearr* {
    reverse_proxy improvearr:7979
}
```

Use `handle`, not `handle_path`, which would strip the prefix. If the proxy does its own authentication, that's fine: improvearr's login uses its own cookie, not the `Authorization` header. The webhook and compat endpoints always need improvearr's API key.

### Development

```bash
make test                 # go vet + unit/integration tests
go run ./cmd/improvearr   # backend on :7979
cd web && npm run dev     # UI with hot reload on :5173, proxies /api to :7979
                          # put VITE_API_KEY=<key> in web/.env.local
```

The *Vulnerability scan* workflow runs `govulncheck` and `npm audit` on every push to `main`, on pull requests, and every Monday. It fails when the Go code calls something with a known vulnerability, or when a package bundled into the UI has one. Findings in build tools such as `vite` are listed without failing it. To run the same checks locally:

```bash
go tool govulncheck ./...
cd web && npm audit --omit=dev
```

#### Database changes

The database's layout has a version number (SQLite's `user_version`), and `internal/store/migrate.go` lists the steps that upgrade it, one per version. To change the layout, append a step there (an `ALTER TABLE`, a new index, ...). Never edit a step that has been released, or the schema in `schemaV1`: existing databases have already run them. Each step runs in a transaction with its version number, and improvearr saves a copy of the database before upgrading one.

#### Releasing

1. Move the *Unreleased* entries in [CHANGELOG.md](CHANGELOG.md) under the new version and date, and merge that to `main`.
2. Tag the merge commit and push the tag:
   ```bash
   git tag -a v0.2.0 -m "improvearr 0.2.0"
   ```
   ```bash
   git push origin v0.2.0
   ```

The *Release* workflow then runs the tests, builds the binaries with [GoReleaser](https://goreleaser.com) (`.goreleaser.yaml`), publishes the GitHub Release with checksums and build provenance, and pushes the Docker image to `ghcr.io/retalak/improvearr` with the version tags. A tag with a suffix, such as `v0.2.0-rc.1`, is published as a pre-release and doesn't move `latest` or `0.2`. Every push to `main` also publishes the `edge` image.

To try the release build locally without publishing anything: `goreleaser release --snapshot --clean` (archives land in `dist/`).

## Layout

```
cmd/improvearr/        entrypoint
internal/config/       YAML config, per-instance rule overrides, schedule windows
internal/reload/       live config reloads, and saving from the Settings page
internal/settings/     config.yml ⇄ Settings page document (keeps comments, masks secrets)
internal/arr/          Sonarr/Radarr API: parse, profiles, files, push, manual import
internal/download/     qBittorrent + SABnzbd clients, torrent info-hash, path mapping
internal/engine/       evaluation, hold/delay, download → import lifecycle, gates
internal/sources/      Prowlarr poller
internal/tracearr/     Tracearr public API client
internal/store/        SQLite (pure Go, no CGO): releases, upgrade history, blocklist
internal/api/          REST API, autobrr endpoints, embedded UI, login and setup pages
internal/auth/         web UI login, stored hashed in the database
web/                   React + Vite UI (built into internal/web/dist)
```

## Known limitations / roadmap

- [ ] **Season packs** are imported as a unit once *no* episode in the pack is being watched. Files that aren't upgrades are skipped, not imported. Importing the other episodes while one is being watched is not supported yet.
- [ ] **Indexer flags** (freeleech, internal, …) aren't passed through yet, so custom formats that rely on them don't match on import.
- [ ] **Sonarr/Radarr's Activity → Queue** doesn't show improvearr's downloads, because the *arrs don't track them. Use improvearr's *Active* tab instead. History shows the import.
- [ ] **Upgrade counts** include only upgrades made through improvearr. Seeding counts from the *arrs' import history is planned.
- [ ] More download clients (Transmission, Deluge, NZBGet), and notifications in the UI.
- [ ] A "release age" rule (minimum time since publish, as well as the delay from first seen).

## License

improvearr is free software under the [GNU General Public License v3.0](LICENSE).

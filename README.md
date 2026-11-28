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

### Import Mode (default, recommended)

improvearr downloads upgrades **itself**, into a download client category Sonarr/Radarr don't watch. When the rules allow, it asks the *arr to import the file with a **manual import**:

<img alt="Release pipeline" src="docs/release-pipeline.png" />

1. **Evaluate.** improvearr calls the *arr's `/api/v3/parse` to get the matched episodes or movie, the detected quality and the custom format score. It compares those with the existing file and the quality profile the way the *arrs do: quality rank (groups count as equal), cutoff, propers/repacks, `minFormatScore`, `cutoffFormatScore` and `minUpgradeFormatScore`. Then it checks the upgrade limit. Like the *arrs, it lets a proper/repack of the existing file's exact quality through even when the cutoff is met or Upgrades Allowed is off, and takes a REPACK only from the existing file's release group (when both groups are known; a PROPER needs no match). Propers/repacks follow the *arr's **Propers and Repacks** setting (Media Management): with *Do not prefer* revisions are ignored, so a proper/repack only qualifies if its custom format score is enough of an upgrade. With *Do not upgrade automatically* in push mode, the *arr refuses to grab a proper/repack of the file's quality, and so does improvearr. Either way the status starts with "repacks not preferred". In import mode *Do not upgrade automatically* still counts them, since the *arr's import takes them. The release is also judged against anything for the same episodes or movie in the *arr's queue: it must beat that download too, and waits for it to land before it is grabbed.
2. **Hold.** A qualifying release is held until the delay ends. The delay starts with the first qualifying release for the item, and later releases join the same hold. Releases that share an episode share a hold too: a season pack joins the hold of any single episode from it that is already waiting (and links the holds of several), and gets only the time left on it. The best one wins: quality rank first, then CF score, then revision, then the release covering more episodes, so a season pack wins a tie with a single episode. With `repacks_skip_delay`, a proper/repack of the existing file's quality is due straight away instead; it doesn't start or join the hold, and releases already waiting for the item stay queued and are re-checked once it's done. A release that meets `delay_bypass_quality` and/or `delay_bypass_format_score` (both, when both are set) ends the hold at once instead, and the best release in it is grabbed on the next tick.
3. **Download.** The winner goes to qBittorrent or SABnzbd in improvearr's own category. If qBittorrent already has the torrent in another category (usually the *arr's own grab of the same release), the release is rejected instead: improvearr never takes over a download it didn't start. When a hold has a season pack and single episodes, each episode goes to the best release that upgrades it, and every release that wins episodes is downloaded side by side; each one imports only the episodes it won. A season pack must still win its `pack_min_upgrade_percent` share of the episodes it upgrades, and a single file for several episodes must win all of them; otherwise their episodes go to the next best release. Releases that win nothing stay held as a fallback: if the release that beat them fails (to start, to download or to import), they are chosen again; once it is imported, they are re-checked and superseded if they are no longer an upgrade. Episodes already downloading in another release stay with it: a release that needs them waits, and is re-checked against the result once it's done. A release waiting on episodes that are all in flight isn't re-checked with Sonarr until they land, and `max_hold` doesn't count the time it waits. After a download client failure, a fallback takes over only `fallback_delay` later. In push mode releases are pushed whole: the release covering the most episodes among those that are the best (or tied) for every episode they cover goes first, along with any like it that share no episode with it. Releases it covers are superseded; the rest wait until Sonarr's download of it has left Sonarr's queue, then are re-checked. The Queue tab shows each hold's likely picks, and a release that will import only some of its episodes is tagged with them.
4. **Import gates.** Once the download finishes, improvearr waits until the schedule allows an import and Tracearr shows nobody watching. If Tracearr can't be reached, improvearr does not import.
5. **Validate.** improvearr asks the *arr for a manual-import preview of the download (`GET /api/v3/manualimport`). That runs the *arr's own import checks (sample, unpacking, not an upgrade, …) and reports the real file's quality and custom format score. improvearr checks the upgrade rules again against the current file. Files that fail are skipped, and temporary problems (e.g. still unpacking) are retried. If no file is left to import, the release is rejected; the torrent stays in the client to seed (usenet jobs are removed).
6. **Import and verify.** improvearr runs a `ManualImport` command, using the release title as the folder name so the scene name and custom formats are recorded correctly. Then it checks that the episode/movie file was actually replaced. Upgrade counts go up only when a file is replaced.
7. **Clean up.** Usenet jobs are removed after import. Torrents keep seeding: `auto` import mode copies them, and the *arr hardlinks when *Use Hardlinks instead of Copy* is on. Set `remove_after_import` to drop them instead. Downloads that don't finish in time (`download_timeout`) are removed and blocklisted; `torrent_timeout_action` can keep timed-out torrents instead. Usenet jobs that fail are removed and blocklisted. A torrent the client reports as errored (`error`/`missingFiles`) is left alone and waited on, so it can recover; only `download_timeout` and `torrent_timeout_action` ever remove it. With `import_mode: move` the *arr moves the files out of the download, so improvearr also removes the torrent from the client (the files stay in the library).

### Why this lets you turn "Upgrades Allowed" off

Sonarr and Radarr check **Upgrades Allowed** only when *they* grab a release (RSS, search, `/release/push`). The import step, manual import included, never looks at it. So with improvearr in import mode you can:

- keep **RSS on** in Sonarr/Radarr, so new episodes and movies are grabbed as normal;
- turn **Upgrades Allowed off** in your quality profiles, so the *arrs never upgrade anything themselves;
- let improvearr handle every upgrade. It still evaluates releases against your profile's qualities, cutoff and custom format scores, as though upgrades were allowed.

There is one exception: the *arrs grab **propers and repacks** of a file's quality even with Upgrades Allowed off, as long as *Settings → Media Management → Propers and Repacks* is *Prefer and Upgrade* (the default). Set it to **Do not upgrade automatically**: the *arr then stops grabbing them, its import still accepts them, and improvearr handles them like other upgrades. With *Do not prefer*, neither the *arr nor improvearr treats them as upgrades.

> Set your cutoff and *Upgrade Until Custom Format Score* **before** turning Upgrades Allowed off. The UI hides those fields while upgrades are off, but keeps the values, and improvearr uses them.

### Push mode

To have the *arr handle downloading instead of improvearr, set `mode: push` and `missing: passthrough` on an instance. Releases are sent to the *arr's `/api/v3/release/push`, and the *arr grabs and imports them itself.

Requirements:
- Keep **Upgrades Allowed** on.
- Leave *Propers and Repacks* on *Prefer and Upgrade* if improvearr should push them: with *Do not upgrade automatically* the *arr refuses pushed propers/repacks. Even then the *arr refuses a PROPER for a file added more than 7 days ago; improvearr doesn't check that, so such pushes show as rejected by the *arr.
- Make improvearr the only source of releases in the *arr to avoid upgrades bypassing improvearr
  - Turn off RSS for every indexer in the *arr. A Prowlarr sync profile with RSS disabled works for this.
  - Stop other apps, such as autobrr, from pushing releases to the *arr.

**Trade-offs:** Import gates (schedule, Tracearr watch check) are only checked when the release is pushed to the *arr. Once the download finishes, the *arr imports it right away.

## Setup

1. **Download client category.** improvearr creates the `improvearr` category in qBittorrent if it's missing. In SABnzbd, create the category yourself. Its folder must be reachable from Sonarr/Radarr's containers, but **don't** set it as the category in any *arr download client.
2. **Path mappings.** If qBittorrent/SABnzbd see the downloads under a different path than Sonarr/Radarr do, add `path_mappings` to the client. A mapping can be limited to one instance.
3. **Quality profiles.** Turn **Upgrades Allowed** off and set *Media Management → Propers and Repacks* to *Do not upgrade automatically* (see above). Leave RSS on.
4. **Hardlinks.** Turn on *Settings → Media Management → Use Hardlinks instead of Copy* in Sonarr/Radarr, so imported torrents keep seeding without taking extra space.
5. **Sources.** Point improvearr at Prowlarr (polling) and/or autobrr (below). Keep `missing: ignore` (the default) so the *arr handles items that have no file yet.

### Prowlarr polling

Each poll asks Prowlarr for the latest releases with an empty query, and Prowlarr sends that request live to every indexer (or only those in `indexer_ids`). This load is on top of the *arrs' own RSS sync. `prowlarr.interval` defaults to `15m`, and improvearr logs a warning if it's below `10m`, since polling that often can get you rate-limited or banned. Check your trackers' rules, as limits are often per-account - meaning it is additive. E.g. if two apps are polling every 30 minutes, you are polling **every 15 minutes on average**. Prowlarr polling in improvearr is global, so adding more *arr instances to it does not create more requests.

The time of the last poll is saved in the database. After a restart, improvearr waits out the rest of the interval instead of polling right away, so restarting doesn't add requests to your indexers.

When Prowlarr is configured it is listed under **Apps** in the web UI's sidebar, with a dot showing whether improvearr can reach it. Hovering over it shows when the last sync ran and what it found, and when the next one is due, e.g.:

```
Last sync: 50m ago - 569 releases, 569 new, 11 queued
Next sync: 5m
```

The connection check only calls Prowlarr's own status endpoint, so it does not query your indexers.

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

Start with `dry_run: true` (the example config has it on). improvearr then does everything except change anything:

- releases are evaluated against your profiles and held as usual;
- the time windows and Tracearr are checked when each hold comes due;
- the best release in each hold is labelled *"dry run: would download via qbittorrent"* (or *"would push to sonarr"*), and the others *"a better release would be chosen"*;
- nothing is downloaded, pushed, imported or removed automatically, and `max_hold` does not expire anything.

Only read-only calls go to Sonarr/Radarr, Prowlarr and Tracearr while dry run is on, **except when you test a release by hand**:

- **Grab now** on a held release really downloads it (or pushes it, in push mode). The download then stops at *"dry run: would import …"* instead of importing.
- **Import now** on a downloaded release really imports it, replacing the existing file.

The UI asks you to confirm both while dry run is on. Releases you force are tagged *manual*, and the cleanup that follows also happens for real: the usenet job is removed after import, and with `reject_action: delete` a manually grabbed download is deleted if you reject it. Instances can override the global setting (`dry_run: false` on one instance lets it go live while the others stay in dry run).

When you turn dry run off (no restart needed, see [Config changes](#config-changes)), holds that are already due move on right away, so many downloads can start at once. Each release is re-checked against your library before it is grabbed. Holds older than `delay` + `max_hold` expire instead of being grabbed. To start clean, reject the held releases in the Queue first.

## Running

See [Installing](#installing) to get improvearr running. Then open http://localhost:7979 (or your server's address). The UI has these tabs:
- **Queue:** held releases and when each is due, with *Grab now* and *Reject* buttons.
- **Active:** downloads and pending imports, with progress and why they are waiting, plus an *Import now* button that skips the schedule and playback check.
- **Upgraded**, **Rejected** and **All releases:** history.

Every release list can be searched (title, media, indexer, source or reason) and filtered by app, protocol and status. On *Rejected* and *All releases*, releases that match nothing in a Sonarr or Radarr library ("release does not match anything in …") are hidden by default; set *Not in library* to *Show* or *Only* to see them.
- **Logs:** the activity log, updated live. You can filter it by category or text.
- **Settings:** every setting in `config.yml`, grouped in tabs: *General*, *Security* (login, API key, listen address), global *Rules*, *Sonarr & Radarr* (connection, mode, per-instance rule overrides), *Download clients* (including path mappings), *Prowlarr* and *Tracearr*. The **?** next to a setting explains it. See [Editing settings in the UI](#editing-settings-in-the-ui).

### API key

autobrr, webhooks and the UI authenticate with improvearr's API key (the `X-Api-Key` header or `?apikey=`). improvearr uses the first valid key it finds:

1. `server.api_key` in the config, or the file named by `server.api_key_file` (see [Keeping secrets out of the config file](#keeping-secrets-out-of-the-config-file)),
2. the `IMPROVEARR_API_KEY` environment variable,
3. the key saved in the database.

If neither the config nor the environment gives a valid key, improvearr generates one on first start-up, saves it in the database and keeps using it after restarts. It's 32 lowercase hex characters, the same format as Sonarr and Radarr keys. The key itself is never written to the log; start-up only notes that one was generated (`no valid server.api_key configured; generated one …`) or that the saved one is in use (`using the API key saved in the database`). Copy it from *Settings → Security* into autobrr.

*Settings → Security* shows where the key comes from, and can reveal or copy it. When it's the key saved in the database, **Regenerate** replaces it with a new one straight away (update autobrr and webhooks afterwards; other open UI tabs need a reload). A key set in `server.api_key`, `server.api_key_file` or `IMPROVEARR_API_KEY` can't be regenerated there: change it where it's set.

A key is not valid if it's shorter than 32 characters or is the placeholder from `config.example.yml`. improvearr ignores it, logs a warning, and falls back to the next source. To use your own key, set `server.api_key`. The saved key stays in the database and is used again if you remove it.

### UI login

The web UI login is kept in improvearr's database, not in `config.yml`. The username and password are stored together as one bcrypt hash, so neither can be read back from the database, not even the username.

**First start.** Until a login is set up, the UI shows a setup page instead of the app. Choose a username and a password of at least 8 characters there and you're signed in. Or click **Continue without a login** below the form, tick the box and confirm. That's only safe if improvearr is protected another way, such as a reverse proxy that asks for its own login, or a network only you can reach: without a login, anyone who can reach improvearr can change its settings and read its API key. While no login is set up, the UI isn't served at all. The API still needs the API key.

**Changing it.** *Settings → Security → Login* changes the username and password, turns the login off, or sets one up again. Changing or turning off the login needs the current username and password. A change takes effect at once and signs every other browser out.

**Forgotten login.** Remove it from the database, then restart improvearr and set up a new one in the UI:

```bash
./bin/improvearr reset-login -config config.yml
docker exec improvearr improvearr reset-login   # in Docker
```

Signing in sets a cookie that lasts 30 days and is scoped to improvearr's path (`url_base`, or `/`); **Sign out** at the bottom of the sidebar ends the session on the server too, so a copy of the cookie stops working. Changing the username, password or API key signs every browser out. After 10 failed sign-ins within 15 minutes from one address, improvearr refuses sign-ins from that address until the oldest failure is 15 minutes old. Behind a reverse proxy every client has the proxy's address. Sending the same wrong credentials again doesn't count as another failure, so a proxy that forwards its own basic auth header doesn't trigger the limit. Forms and API calls that change something are refused when a browser sends them from another site. improvearr doesn't use the browser's basic auth prompt, because browsers send those credentials to every path under the one that asked for them, so with improvearr at the root of a site (`https://example.com/`) they'd also go to other apps on it (`https://example.com/sonarr`). Requests that already carry a basic auth `Authorization` header with the right username and password, such as from a script or a reverse proxy, are still let in.

### Allowed host names

Set `server.allowed_hosts` (or *Settings → Security → Allowed host names*) to the names improvearr is reached by, and it refuses requests for any other name with `421 Misdirected Request`. This blocks DNS rebinding: a web page on another site that points its own name at improvearr's address, so your browser lets it read improvearr. That matters most with the login turned off, as the UI page carries the API key.

```yaml
server:
  allowed_hosts: [improvearr.example.com, improvearr, "*.lan"]
```

- IP addresses and `localhost` always work, so you can't lock yourself out of `http://<ip>:7979`.
- `*.example.com` allows every name below `example.com`.
- List every name in use: the one in your browser, the one your reverse proxy sends (nginx sends the upstream name unless you set `proxy_set_header Host $host`), and the one autobrr and other apps use, often the container name. A refused name is logged once: `request refused: host name not in server.allowed_hosts`.
- The Settings page won't save a list that leaves out the name it was opened by.
- Empty (the default) allows any name. Changes apply without a restart.

If you used an earlier version that asked for basic auth, your browser may keep sending those credentials to other apps until you restart it or clear its saved logins for the site.

### Keeping secrets out of the config file

Every API key and password in the config can be read from a file instead: add `_file` to the setting's name and give the file's path. This works with Docker and Compose secrets, Kubernetes Secret volumes and systemd credentials, and keeps the secrets out of `config.yml`, its `.bak` copy and anything you share it with.

| Setting | Read from a file with |
|---|---|
| `server.api_key` | `api_key_file` |
| `sonarr[].api_key`, `radarr[].api_key` | `api_key_file` |
| `download_clients[].password`, `download_clients[].api_key` | `password_file`, `api_key_file` |
| `prowlarr.api_key`, `tracearr.api_key` | `api_key_file` |

```yaml
sonarr:
  - name: sonarr
    url: http://sonarr:8989
    api_key_file: /run/secrets/sonarr_api_key
```

```yaml
# docker-compose.yml
services:
  improvearr:
    secrets: [sonarr_api_key, radarr_api_key, qbittorrent_password]
secrets:
  sonarr_api_key:
    file: ./secrets/sonarr_api_key
  radarr_api_key:
    file: ./secrets/radarr_api_key
  qbittorrent_password:
    file: ./secrets/qbittorrent_password
```

- The file holds just the value. Whitespace around it, such as the trailing newline most editors add, is ignored.
- A relative path is relative to improvearr's working directory (`/config` in Docker), like `database`.
- A setting and its `_file` can't both be set. A missing, unreadable or empty file is an error, so the config isn't loaded (on a reload, the running settings are kept).
- The files are watched along with `config.yml`. When one changes, such as a rotated secret, improvearr reloads.
- The Settings page shows these secrets as *Read from &lt;path&gt;*. You change them in the file, not in the page, and saving the page leaves the `_file` settings as they are.
- Keep the files readable only by the user improvearr runs as (`chmod 400`). improvearr does this itself for `config.yml` (and its `.bak`), the database and the activity log: it sets them to `0600` when it starts and whenever it writes them.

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

### Config changes

improvearr checks `config.yml` for changes every 5 seconds and applies them without a restart. A change is applied once the file has stayed the same for one check, so a save isn't loaded half-written. You can also reload right away with `SIGHUP` (`kill -HUP <pid>`, or `docker kill -s HUP improvearr`). Use `-config-watch 30s` (or `IMPROVEARR_CONFIG_WATCH=30s`) to check less often, or `-config-watch 0` to reload only on `SIGHUP`. Every reload writes a `config reloaded: …` line to the activity log listing what changed.

#### Editing settings in the UI

The **Settings** page edits `config.yml` and applies the change at once, the same way a reload does (the same checks apply, so a save that would remove an instance with queued releases is refused and nothing is written). Before writing, it checks that the file hasn't been changed by something else since the page loaded it; if it has, reload the page and make the change again.

- Comments, blank lines and key order are kept wherever the setting is still there. Keys improvearr doesn't know about are left alone, and values that come from the environment (`IMPROVEARR_API_KEY`, `IMPROVEARR_URL_BASE`) are not written into the file.
- The previous version of the file is saved as `config.yml.bak` next to it.
- API keys and passwords are never sent to the browser. Saved ones show as *saved*; type a new value to replace one. A saved secret is only sent to the URL it was saved with: if you change an entry's URL, enter its API key or password again. Secrets read from files (`_file` settings) show the file's path and can't be changed in the page.
- **Test connection** (on each Sonarr/Radarr instance, download client, Prowlarr and Tracearr) connects with the settings as they are in the form, before you save, using the saved secret for any you haven't retyped. For Sonarr/Radarr it also checks that the app at that address is the right one. The Prowlarr test only calls Prowlarr's status endpoint, so no indexer is queried.
- The **Quality profiles** rule lists each instance's quality profiles to add with one click (the global rules list every instance's). Names that match no profile are flagged.
- Settings that need a restart are marked *restart*. Once saved, a warning at the top of the page lists them until improvearr is restarted.
- improvearr needs write access to the config file (and, to write it atomically, its directory). If the file is mounted on its own in Docker, it is overwritten in place.

Applied without a restart:
- `rules` (global and per instance), `dry_run`, and each instance's `mode`, `import_mode`, `torrent_client`, `usenet_client` and `download_client_id`. They apply from the next tick. A new `delay` only applies to releases queued after the change; `max_hold` applies to everything in the queue.
- adding, removing or changing Sonarr/Radarr instances and download clients. Clients whose settings didn't change are kept, along with their logins and caches.
- `prowlarr`. The poller restarts but doesn't poll straight away: it waits out the rest of the interval since the last poll, like it does after a restart.
- `tracearr`, `tick_interval` and `activity_log` (a new `file` gets the entries from then on; the old file stays where it is).
- `server.api_key` (and `server.api_key_file`, including the file's content). Open UI tabs need a reload after the API key changes, and autobrr needs the new key. Changing it signs everyone out of the UI.

Need a restart: `database`, `server.listen` and `server.url_base`. If you change them, improvearr logs a warning and keeps using the running values until you restart.

A reload changes nothing if:
- the file doesn't parse or fails validation. The error is logged and the running settings stay as they are.
- it removes or renames an instance that still has queued or in-flight releases, or a download client that still has releases downloading or importing. Applying it would fail those releases and could leave downloads in the client that improvearr no longer tracks. Let them finish or reject them, then save the config again.

If you remove `server.api_key` (or set it to a key that isn't valid) while improvearr runs, the key saved in the database is used, and one is generated and saved if there isn't one yet. See [API key](#api-key).

### Release history

Releases that ended up rejected, superseded, expired or failed are deleted from the database 30 days after they were decided, or 7 days for releases that didn't match anything in the *arr. This check runs once an hour. Releases that are still held or in flight are never removed. A deleted release counts as new if it is seen again (failed releases stay on the blocklist).

Upgrades (imported or pushed releases) are kept for as long as their media is in the library. Once a day, improvearr asks each Sonarr/Radarr instance whether the episodes or movie behind each upgrade still exist. When all of them are gone (because the series or movie was deleted), the upgrade and its `max_upgrades` history are removed. If an instance can't be reached or returns any error other than 404 Not Found, nothing is removed for it that day. Upgrades for an instance that is no longer in the config are kept.

Both jobs write an `INFO` line to the activity log when they remove something.

### Activity log

improvearr writes a timestamped activity log (`activity_log.file`, default `improvearr.log` next to the database). One line per event:

```
2026-11-22 21:39:07 [QUEUED]   sonarr: Show S01E02 — Show.S01E02.1080p.WEB-DL (from autobrr; …; due 2026-11-22 22:39)
2026-11-22 22:39:10 [ACTIVE]   sonarr: Show S01E02 — Show.S01E02.1080p.WEB-DL download started via qbittorrent
2026-11-22 23:02:41 [UPGRADED] sonarr: Show S01E02 — Show.S01E02.1080p.WEB-DL imported into sonarr (1 of 1 items replaced) (was WEBDL-720p (0))
2026-11-22 23:05:00 [RSS]      polled Prowlarr: 100 releases, 12 new, 1 queued
2026-11-22 23:06:12 [ERROR]    qbittorrent: checking download: connection refused
```

The categories are `QUEUED`, `ACTIVE` (download started or finished, import started), `UPGRADED`, `RSS` (one line per Prowlarr poll), `ERROR` and `INFO` (start-up, manual rejects, expiries, dry-run decisions). To keep the file small:
- releases that are evaluated and rejected aren't logged (that's most of what Prowlarr and autobrr send; they're under *Rejected* in the UI);
- "waiting" states (schedule, playback) aren't logged on every tick;
- releases from a Prowlarr poll that fail to evaluate are summed into one error line per instance per poll.

Errors are always logged as they occur, including repeats (except rejected logins, see below). If a download client or an *arr is down, the same error is logged on every check (every `tick_interval`, 30s by default) until it's back.

On every check, improvearr also connects to each Sonarr/Radarr instance, download client and Tracearr, even when nothing is downloading or importing. Failures are logged as `cannot connect to …` (not reachable), `login to … failed` (wrong API key, username or password, or a qBittorrent IP ban), or `… returned an error`. When a service starts working again, an `INFO` line says it's connected again.

If a Sonarr/Radarr instance, download client or Tracearr rejects improvearr's API key, username or password, improvearr stops contacting it. It logs the failure once and doesn't try again until you change that service's settings in the config (a reload is enough, no restart needed) or restart improvearr. That way a wrong password doesn't pile up failed logins, which can get improvearr's IP banned. A qBittorrent IP ban isn't treated this way, because it expires on its own: improvearr keeps trying, and if the password is still wrong once the ban lifts, it stops then. Prowlarr problems show up as `Prowlarr poll failed` on each poll.

The file rotates at midnight to `improvearr.YYYY-MM-DD.log`, and `retain_days` (default 14) of these are kept. The API serves it at `GET /api/v1/logs?lines=N` and as a server-sent event stream at `GET /api/v1/logs/stream`. If you run a reverse proxy, turn off response buffering for the stream; improvearr already sends `X-Accel-Buffering: no` for nginx.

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

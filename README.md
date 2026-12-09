<p align="left">
  <img alt="improvearr" src="docs/logo-dark-solid-bg.png" width="300px" />
</p>

An *arr-style companion for **Sonarr** and **Radarr** that takes over *upgrades* and makes them more selective.

improvearr watches new releases from **Prowlarr** and **autobrr**. For each one, it asks Sonarr/Radarr whether the release would be an upgrade under your existing **quality profiles and custom formats**, then adds rules of its own.

![The improvearr queue: held upgrades waiting for their delay, grouped by shared episode](docs/screenshot-queue.png)

**In addition to native functionality of Sonarr and Radarr, improvearr can:**
- Schedule upgrades for certain time windows.
- Delay and pool potential upgrades, selecting the top pick after the configured delay.
- Dynamically scale the delay based on the existing quality (configure smaller or larger delays for lower quality releases).
- Wait to import until the content is not being watched (via Tracearr).
- Limit the amount of times an episode/movie can be upgraded.
- Bypass configured delays based on quality/CF score.
- After a configured delay, give up on failed downloads (stalled with no peers, not registered, etc.) and try the next top pick.
- And much [more](https://github.com/Retalak/improvearr/wiki/Rules)!

> [!NOTE]
> **AI-generated code.** improvearr was written with an AI coding assistant. It has tests, but it may still have bugs or behave in ways you don't expect. improvearr can download, import and replace files in your library, so start with `dry_run: true`, keep backups, and review what it does before relying on it.

> [!WARNING]
> **Beta software.** improvearr is in beta, and not every feature has been extensively tested. Reasonable testing, security measures and vulnerability scanning have been done, but there may be rough edges. Please report any bugs or security issues you find.

## Installing

improvearr runs as a single program with a built-in web UI, listening on port `7979` by default (configurable). It keeps its settings in `config.yml` and its state in an SQLite database (`improvearr.db`) next to it. Pick one of these:

- **[Docker Compose](#docker-compose-recommended)** (recommended) or **[docker run](#docker-run)**: images for amd64, arm64 and armv7.
- **[Release binary](#release-binary)**: Linux (amd64, arm64, armv7), macOS (Intel and Apple Silicon) and Windows (amd64, arm64).
- **[Build from source](#build-from-source)**.

Then follow the instructions in [setup](#setup). Make sure to start in [dry run](https://github.com/Retalak/improvearr/wiki/Dry-run) while still configuring.

### Docker

**Image tags**

| Tag | What it is |
|---|---|
| `latest` | The newest stable release. |
| `0.1.0` | That exact release. Pin this to upgrade only when you choose. |
| `0.1` | The newest `0.1.x` release. |
| `edge` | The latest build of the `main` branch. May be unstable. |

**User and permissions.** By default, the image runs as user and group `1000`, and `/config` must be writable by it. If it isn't, improvearr stops at start-up with `permission denied (improvearr runs as user 1000: …)`. A new named volume is owned by `1000` already. To run as another user, set `user: "<uid>:<gid>"` in the compose file and give the folder to that user.

**Logs:** `docker logs improvearr`. The activity log is also in the UI's *Logs* tab and in `config/improvearr.log`.

#### Docker Compose (recommended)

1. Make folders, download base config, and give config folder to the user the container runs as (`1000` by default). Downloading the config is optional: without one, improvearr writes a `config.yml` with the default settings (dry run on) on first start, and you add your services in Settings.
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
   Put it on the same Docker network(s) as the arrs (Sonarr, Prowlarr, Tracearr, autobrr, etc.) and your download clients, so improvearr can reach them by container name (`http://sonarr:8989`).
4. Start it, then open `http://<host>:7979` and set up a login:
   ```bash
   docker compose up -d
   ```

#### docker run

Prepare `/config` as in step 1 above first.
```bash
docker run -d --name improvearr --restart unless-stopped \
  -p 7979:7979 -e TZ=Europe/London \
  -v "$PWD/config:/config" \
  ghcr.io/retalak/improvearr:latest
```

### Release binary

Each [release](https://github.com/Retalak/improvearr/releases) has an archive per system, with the program, this README, the licence and `config.example.yml`. The UI is built in, so nothing else is needed.

**Linux and macOS**

1. Download the archive for your system (`linux_amd64`, `linux_arm64`, `linux_armv7`, `darwin_amd64` for Intel Macs, `darwin_arm64` for Apple Silicon) and unpack it:
   ```bash
   tar -xzf improvearr_0.1.0_linux_amd64.tar.gz
   ```
2. Copy the example config and edit it (or skip this: without a `config.yml`, a default one is written on first start and you add your services in Settings):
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

### Upgrading

- **Docker:** `docker compose pull && docker compose up -d`. With a pinned tag, change it to the new version first.
- **Binary:** stop improvearr, replace the binary, start it again.

Check the [changelog](CHANGELOG.md) before upgrading. When a new version changes the database's layout, improvearr upgrades the database itself at start-up, and first saves a copy of the old one next to it as `improvearr.db.v<N>.bak`. To go back to the earlier version, stop improvearr and put that copy back in place of `improvearr.db`. An older improvearr refuses to start with a database from a newer one, rather than risk damaging it.

`improvearr --version` prints the version you're running; the web UI shows it at the bottom of the sidebar.

**Update check.** Every 6 hours improvearr asks GitHub (`api.github.com`; the request carries only improvearr's version, in its User-Agent) whether something newer is out on the channel you installed from: a newer commit on `main` if you run the `:edge` image, a newer release if you run a release (`:latest`, a version tag or a release binary), and a newer release or pre-release if you run a pre-release. The sidebar then shows an *Update available* link; hover or tap the version badge for details. Builds from source aren't checked. To turn it off, set `IMPROVEARR_UPDATE_CHECK=false` (or run with `-update-check=false`).

## Setup

1. **Download client category.** improvearr creates the `improvearr` category in qBittorrent if it's missing. In SABnzbd, create the category yourself. Its folder must be reachable from Sonarr/Radarr's containers, but **don't** set it as the category in any *arr download client.
2. **Path mappings.** If qBittorrent/SABnzbd see the downloads under a different path than Sonarr/Radarr do, add `path_mappings` to `/config/config.yml` under the respective arr client (see comments in `config.example.yml`). A mapping can be limited to one instance.
3. **Quality profiles.** Set desired upgrade settings, then turn **Upgrades Allowed** off and set *Media Management → Propers and Repacks* to *Do not upgrade automatically* (see [why](https://github.com/Retalak/improvearr/wiki/How-it-works#why-this-lets-you-turn-upgrades-allowed-off)). Leave RSS and autobrr pushes to the arrs on so they can still download initial releases.
4. **Hardlinks.** Turn on *Settings → Media Management → Use Hardlinks instead of Copy* in Sonarr/Radarr, so imported torrents keep seeding without taking extra space.
5. **Sources.** Point improvearr at Prowlarr, and/or point autobrr at improvearr (see [below](#autobrr)). Both are recommended. Keep `missing: ignore` (the default) so the *arr handles items that have no file yet.

## Rules

Rules can be configured through the web UI, or through config.yml. Every rule can be set globally under `rules:` and overridden per Sonarr/Radarr instance under that instance's own `rules:`. See [Rules](https://github.com/Retalak/improvearr/wiki/Rules) 

## How it works

See how improvearr evaluates, holds, downloads and imports releases, and why it works: [How it works](https://github.com/Retalak/improvearr/wiki/How-it-works).

## Prowlarr polling

It is important not to overload your trackers by polling Prowlarr too often. You risk getting rate-limited or possibly banned on some trackers if you poll them too often. See [Prowlarr polling](https://github.com/Retalak/improvearr/wiki/Prowlarr-polling).

## autobrr

Pick one of two options:

### Sonarr/Radarr client (recommended)
- Under  Settings > Clients, add a Sonarr and/or Radarr client named improvearr Sonarr or improvearr Radarr, set the host to `http://improvearr:7979/compat/<instance-name>`, and use improvearr's API key. improvearr answers the same `/api/v3/system/status` and `/api/v3/release/push` calls autobrr would send to the *arr. `<instance-name>` must match the `name` of a `sonarr`/`radarr` entry in improvearr's config; the connection test fails with a 404 otherwise. With a [`url_base`](#reverse-proxy), include it: `http://improvearr:7979/improvearr/compat/<instance-name>`.
- Then, either set up a new filter, or use an existing one and add another action to send releases to improvearr for consideration. Set the action as Sonarr (for TV) and Radarr (for movies), and select the client you created above.
### Webhook action
As an alternative to the above, you can just use a Webhook action in your filter:
- Use `POST http://improvearr:7979/api/v1/webhook/autobrr?apikey=<key>` with this payload:
  ```json
  {"release_name":"{{ .TorrentName }}","download_url":"{{ .TorrentUrl }}","magnet":"{{ .MagnetURI }}",
   "indexer":"{{ .Indexer }}","size":"{{ .Size }}","type":"sonarr"}
  ```
  Use `"instance":"<name>"` instead of `"type"` to target a single instance.

## Tracearr

Create a public API key (`trr_pub_...`) in Tracearr (Settings). improvearr calls `GET /api/v2/public/streams` with `Authorization: Bearer trr_pub_…`. It matches streams by TVDB/TMDB/IMDB ID, falls back to the normalised title, and for TV also checks season/episode.

## Dry run

Start with `dry_run: true` (the example config has it on): improvearr then evaluates and holds releases as usual, but doesn't download, push, import or remove anything on its own. See [Dry run](https://github.com/Retalak/improvearr/wiki/Dry-run) in the wiki for more information.

## Reverse proxy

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
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;   # see Real client addresses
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

### Real client addresses

By default improvearr sees every request as coming from the proxy, so failed sign-ins from all clients count together (10 within 15 minutes locks out everyone for a while) and logs show the proxy's address. To fix that, list your proxy in `trusted_proxies` and have it send `X-Forwarded-For` (Caddy does by default; the nginx example above sets it):

```yaml
server:
  trusted_proxies: [172.16.0.0/12]   # IP addresses or CIDR ranges; here, Docker's default bridge networks
```

improvearr then reads `X-Forwarded-For` from the right, skipping trusted proxies, and treats the first other address as the client; without that header it uses `X-Real-IP`. Headers from any other address are ignored. List only your proxies: anything on a listed address can claim to be any client. The setting takes effect without a restart.

## Push mode

improvearr can be run in `mode: push` to push all releases to the arr and allow it to handle downloading/importing. See [How it works - Push mode](https://github.com/Retalak/improvearr/wiki/How-it-works#push-mode)

## Other useful information

- [Running](https://github.com/Retalak/improvearr/wiki/Running)
- [API key](https://github.com/Retalak/improvearr/wiki/API-key)
- [UI login](https://github.com/Retalak/improvearr/wiki/UI-login)
- [Allowed host names](https://github.com/Retalak/improvearr/wiki/Allowed-host-names)
- [Keeping secrets out of the config file](https://github.com/Retalak/improvearr/wiki/Keeping-secrets-out-of-the-config-file)
- [Config changes](https://github.com/Retalak/improvearr/wiki/Config-changes)
- [Release history](https://github.com/Retalak/improvearr/wiki/Release-history)
- [Activity log](https://github.com/Retalak/improvearr/wiki/Activity-log)

## Build from source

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

## Known limitations / roadmap

- [ ] **Season packs** are imported as a unit once *no* episode in the pack is being watched when using Tracearr integration. Files that aren't upgrades are skipped, not imported. Importing the other episodes while one is being watched is not supported yet.
- [ ] **Indexer flags** (freeleech, internal, …) aren't passed through yet, so custom formats that rely on them don't match on import.
- [ ] **Sonarr/Radarr's Activity → Queue** doesn't show improvearr's downloads, because the *arrs don't track them. Use improvearr's *Active* tab instead. Upgraded shows the import.
- [ ] More download clients (Transmission, Deluge, NZBGet), and notifications in the UI.
- [ ] Add Tautulli support for watch checks.
- [ ] A "release age" rule (minimum time since publish, as well as the delay from first seen).

## License

improvearr is free software under the [GNU General Public License v3.0](LICENSE).

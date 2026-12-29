# Changelog

All notable changes to improvearr are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/). While improvearr is below 1.0, a minor version (0.2, 0.3, ...) may include breaking changes; they are listed under **Changed** with what to do.

## [Unreleased]

### Added

- `prowlarr.categories` setting (also in Settings → Prowlarr): the Newznab categories to poll, such as `[2040, 5040]` for HD only. The default is still all movies (2000) and all TV (5000).

## [0.1.5] - 2026-12-29

**This release contains security fixes. All users should update.** Details will be published on the [security advisories page](https://github.com/Retalak/improvearr/security/advisories).

### Changed

- The `password_file` and `api_key_file` settings can only be added or changed by editing `config.yml`. Existing ones keep working, and the Settings page already showed them as read-only. If you change the URL of an entry that uses one, do that in `config.yml` too.
- Updated Alpine, `golang.org/x/crypto` and the UI's build tools.

### Security

- Security fixes in settings, download and sign-in handling.

## [0.1.4] - 2026-12-12

### Added

- Update check: every 6 hours improvearr asks GitHub whether a newer version is out on the channel it was installed from: a newer commit on `main` for the `:edge` image, a newer release for a release (Docker or binary), and a newer release or pre-release for a pre-release. When there is one, the sidebar shows an *Update available* link to the release (or, for edge, the new commits), and the log says so once. Builds from source aren't checked. Turn it off with `IMPROVEARR_UPDATE_CHECK=false` or `-update-check=false`. The result is also at `GET /api/v1/update`.

### Changed

- The queue lists entries by when they're due, soonest at the top, instead of by their newest release. Group outline colors now follow that order from top to bottom, instead of going to the oldest groups first.
- The version at the bottom of the sidebar is now a badge: a green dot when it's up to date, blue when an update is available, and an *edge* or *dev* label for those builds. Hover or tap it for the channel, the install type, when it last checked and how to update.

### Fixed

- The Upgraded and Rejected tabs list releases by when they were imported, pushed or rejected, newest at the top, the time they show. They were listed by when each release was first seen, so one found earlier but imported later could appear below newer upgrades.
- On the Queue page, the *When* tooltip of an expanded group's releases below the first now opens next to the time. Before, it was pushed down by the row's position on the page, often off the screen.

## [0.1.3] - 2026-12-04

### Fixed

- Proton Pass now offers to fill the login and first-run setup pages. It didn't recognise them as login forms, because the form made up nearly the whole page.
- The activity log now reports old matched and unmatched releases separately when it removes them: those decided more than 30 days ago, and unmatched ones decided more than 7 days ago. Before, all were counted as "decided more than 30 days ago".

## [0.1.2] - 2026-12-02

### Added

- `server.trusted_proxies` setting (also in Settings → Security): requests from the listed reverse proxies are taken to come from the client in `X-Forwarded-For` (or `X-Real-IP`), so failed UI sign-ins are limited per client instead of all clients behind the proxy sharing one limit, and log lines show the client's address. Empty by default, which keeps the old behaviour of ignoring those headers.
- When the config file doesn't exist, improvearr writes one with the default settings (and `dry_run: true`) instead of stopping, so a fresh install can be set up entirely from the Settings page. The log names the file it wrote. It is only written into an existing folder, so a mistyped `-config` path still fails with an error.
- `packs_bypass_max_upgrades` rule (default off): when a season pack is downloaded for episodes still under `max_upgrades`, its files for episodes that reached the limit are imported too, as long as each is an upgrade. Those episodes still don't count toward `pack_min_upgrade_percent`, so a pack is never grabbed for them alone. Import mode only.

## [0.1.1] - 2026-12-02

### Changed

- `min_format_score_gain` is now required **on top of** the quality profile's minimum upgrade format score, as the docs and Settings help already said. Before, improvearr took the larger of the two, so the setting did nothing unless it was higher than the profile's increment. If you set it to match or stay under your profile's increment, upgrades now need a bigger score gain than before: lower `min_format_score_gain` (or set it to 0) to keep the old behaviour. Negative values count as 0.
- The Docker image is built on Alpine 3.24 with Go 1.27, and the release binaries with the latest Go 1.27.

### Fixed

- A queue group's countdown now shows its earliest hold, which is when the engine takes the group up, rather than the best release's hold, which can be later once a wait on another release has extended it.

## [0.1.0] - 2026-11-28

The first release. improvearr is beta software: start with `dry_run: true` and keep backups.

### Added

- Upgrade evaluation for **Sonarr** and **Radarr** against your existing quality profiles, cutoffs and custom format scores, using the *arr's own parse and manual-import checks, including propers/repacks and the *arr's queue.
- Release sources: **Prowlarr** polling and **autobrr** (a Sonarr/Radarr-compatible endpoint or a webhook), plus `POST /api/v1/releases`.
- **Import mode** (downloads through improvearr's own qBittorrent or SABnzbd category, then a manual import) and **push mode** (`/api/v3/release/push`).
- Rules, set globally and per instance: `quality_profiles`, `max_upgrades`, `delay` and `delay_factor`, delay bypasses by quality and format score, `fallback_delay`, `max_hold`, time-window `schedule`, **Tracearr** `playback` gate, `min_format_score_gain`, `pack_min_upgrade_percent` for season packs, download timeouts, `remove_after_import`, `reject_action` and `missing`.
- Holds that collect releases for the same episodes or movie and pick the best, with season packs and single episodes sharing holds and fallbacks when a winner fails.
- **Dry run**, globally or per instance.
- Web UI: Queue, Active, Upgraded, Rejected, All releases and Logs tabs, and a Settings page that edits `config.yml` in place with connection tests.
- Live config reloads (file watch or `SIGHUP`), secrets read from files (`*_file` settings), UI login stored hashed in the database, API key management, `server.allowed_hosts` and `url_base` for reverse proxies.
- Activity log with daily rotation, served live in the UI.
- Docker image for `linux/amd64`, `linux/arm64` and `linux/arm/v7` on `ghcr.io/retalak/improvearr`, running as user 1000.
- Release binaries for Linux (amd64, arm64, armv7), macOS (amd64, arm64) and Windows (amd64, arm64), with checksums and signed build provenance.
- `improvearr --version` (and `improvearr version`).
- Versioned database schema: later releases upgrade the database at start-up and save a copy of the old one first (`improvearr.db.v<N>.bak`).

[Unreleased]: https://github.com/Retalak/improvearr/compare/v0.1.5...HEAD
[0.1.5]: https://github.com/Retalak/improvearr/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/Retalak/improvearr/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/Retalak/improvearr/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/Retalak/improvearr/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/Retalak/improvearr/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/Retalak/improvearr/releases/tag/v0.1.0

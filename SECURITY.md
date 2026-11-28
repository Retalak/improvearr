# Security policy

## Supported versions

improvearr is in beta. Security fixes go into the latest release only, so please upgrade before reporting.

| Version | Supported |
|---|---|
| Latest 0.x release | Yes |
| Older releases | No |
| `:edge` / `main` | Fixed in place, best effort |

## Reporting a vulnerability

**Please don't open a public issue for a security problem.** Report it privately through GitHub instead:

1. Go to the [Security tab](https://github.com/Retalak/improvearr/security) of the repository.
2. Click **Report a vulnerability** and fill in the form.

Only the maintainers can see the report. Please include:

- the improvearr version (`improvearr --version`, or the version at the bottom of the web UI's sidebar) and how you run it (Docker image, binary, built from source);
- what an attacker can do, and what they need first (network access, the API key, a signed-in browser, ...);
- steps to reproduce it, or a proof of concept;
- any relevant settings, with API keys, passwords and host names removed.

You should get a reply within a week. Once a fix is released, the advisory is published, crediting you unless you'd rather not be named.

## Scope

In scope: improvearr itself, including its web UI, its API, the `/compat/` endpoints, the Docker image and the release binaries.

Out of scope: vulnerabilities in Sonarr, Radarr, Prowlarr, autobrr, Tracearr, qBittorrent or SABnzbd themselves (report those to their projects), and setups that expose improvearr to the internet with the login turned off.

## Verifying downloads

Release binaries and Docker images carry signed build provenance from GitHub Actions. To check that a file or image was built from this repository:

```bash
gh attestation verify improvearr_0.1.0_linux_amd64.tar.gz --repo Retalak/improvearr
```

```bash
gh attestation verify oci://ghcr.io/retalak/improvearr:0.1.0 --repo Retalak/improvearr
```

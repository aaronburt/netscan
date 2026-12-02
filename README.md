<p align="center"><img src="assets/logo.svg" width="96" alt="NetScan logo"></p>

<h1 align="center">NetScan</h1>

<p align="center"><b>Find out when your internet drops, for how long, and whose fault it was.</b></p>

<p align="center">
  <a href="https://github.com/aaronburt/netscan/releases/latest"><img src="https://img.shields.io/github/v/release/aaronburt/netscan?label=release" alt="Latest release"></a>
  <a href="https://github.com/aaronburt/netscan/actions/workflows/build.yml"><img src="https://github.com/aaronburt/netscan/actions/workflows/build.yml/badge.svg?branch=main" alt="Build status"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/licence-Apache%202.0-blue" alt="Licence: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/platforms-Windows%20%7C%20Linux%20%7C%20Raspberry%20Pi-informational" alt="Platforms: Windows, Linux, Raspberry Pi">
  <a href="https://github.com/aaronburt/netscan/pkgs/container/netscan"><img src="https://img.shields.io/badge/docker-ghcr.io%2Faaronburt%2Fnetscan-2496ED?logo=docker&logoColor=white" alt="Docker image"></a>
</p>

NetScan runs quietly in the background and checks your internet connection several times a second. When the connection drops, even for a couple of seconds, it writes down when it happened, how long it lasted and where it broke: your own Wi-Fi or router, or somewhere out on your provider's network. You get a live dashboard in your browser and a printable report you can send to your internet provider.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dashboard-dark.png">
  <img src="docs/images/dashboard.png" alt="The NetScan dashboard showing a healthy connection, uptime figures and live response times">
</picture>

## Why use it

- **Catch the short drops.** Video calls freeze and games disconnect over drops of a few seconds, which most speed tests never see. NetScan notices drops that short.
- **Know whose problem it is.** It checks your router and the internet side separately. If your router kept answering while the internet went away, the fault is upstream, and the dashboard says so in plain words.
- **Have proof.** Every drop is saved with its time and length, so you can show your provider a week or a month of evidence instead of "it keeps cutting out".
- **Set and forget.** It starts with your computer, sits in the system tray (or runs as a service on Linux), and updates itself.

## Install

Pick the one that matches the machine you want to watch your connection from. Everything is free and downloads from the [latest release](https://github.com/aaronburt/netscan/releases/latest).

### Windows

1. Download **`netscan-installer.exe`** from the [latest release](https://github.com/aaronburt/netscan/releases/latest).
2. Run it. NetScan installs, starts, and adds an icon to your system tray.
3. Open the dashboard at **[http://127.0.0.1:9095](http://127.0.0.1:9095)**, or right-click the tray icon.

To remove it, use **Settings → Apps → Installed apps → NetScan → Uninstall**.

### Linux and Raspberry Pi

Download the file for your computer from the [latest release](https://github.com/aaronburt/netscan/releases/latest): `netscan-linux-amd64.tar.gz` for a normal PC, or `netscan-linux-arm64.tar.gz` for a Raspberry Pi 4 or 5 (64-bit) and other ARM boards. Then:

```sh
tar -xzf netscan-linux-arm64.tar.gz
cd netscan-linux-arm64
sudo ./install.sh
```

NetScan now runs in the background and starts on boot. The dashboard is at [http://127.0.0.1:9095](http://127.0.0.1:9095) on that machine.

### Docker

```sh
docker run -d --name netscan --restart unless-stopped \
  --network host -v netscan-data:/data \
  ghcr.io/aaronburt/netscan:latest
```

Or use the [`docker-compose.yml`](docker-compose.yml) in this repo with `docker compose up -d`. Host networking (`--network host`) matters: without it NetScan would watch Docker's internal network instead of yours.

> **Seeing the dashboard from another computer?** On Linux and Docker the dashboard only listens on the machine itself, because it has no login. From your laptop, run `ssh -L 9095:127.0.0.1:9095 <pi-or-server>` and open [http://127.0.0.1:9095](http://127.0.0.1:9095).

## What you'll see

**The dashboard** shows whether you're online right now, how quickly each part of the connection is answering, and the last 7 days at a glance. Every dark block with a red mark is a drop; click it to see the seconds around it. The table underneath lists each drop with its length and cause.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/history-dark.png">
  <img src="docs/images/history.png" alt="Seven days of connection history as a heatmap, with a table of outages and their causes">
</picture>

**The report** (**Export → Full report (PDF)**) turns the last 24 hours, 7 days or 30 days into a few A4 pages: a summary, when the drops happened, what caused them, response times, and a full log. Print it or save it as a PDF to send to your provider.

<p align="center"><img src="docs/images/report.png" alt="The first three pages of a NetScan connection stability report"></p>

## How it decides you're offline

NetScan checks four things, from closest to furthest away:

| Check | What it asks | Plain meaning |
|---|---|---|
| **Router** (gateway) | Does my router answer? | Is my Wi-Fi or cable to the router OK? |
| **Ping** | Do big public servers answer a ping? | Is the internet reachable at all? |
| **TCP and DNS** | Can I open a connection and look up a website name? | Would apps and browsers work? |
| **HTTP** | Can I load a tiny test web page? | Would a real website load? |

A drop is counted only when **at least two of TCP, DNS and HTTP fail at the same time**. One failed check on its own is treated as a blip, and ping alone never counts, because some networks block it. If the router kept answering during a drop, the problem was on your provider's side.

With the default DNS query name and multiple resolvers available, a failed `www.google.com` lookup is checked against `microsoft.com` on another resolver. Fast and parallel profiles cover both names with their existing probes. If some lookups fail and another succeeds, the DNS tile shows **Degraded**. DNS counts as down when both names fail across different resolvers and there is no fresh successful lookup.

NetScan checks IPv4 and IPv6 separately every five seconds over TCP port 443. It tries Cloudflare first and Google Public DNS if that check fails. A family with no route shows **Unavailable** until NetScan has seen it working or routed on the current network. When one family stops working while the other can still reach the internet, the dashboard shows **Degraded** and records the change under **IP family changes** in the log explorer. Outage alerts are reserved for full outages.

## Everyday use

- **Alerts.** If a drop lasts 5 minutes, NetScan tells you once: a Windows notification, a Linux desktop notification, or a warning in the log on a server. Turn alerts on or off with the **Alerts** button.
- **Planned maintenance.** Use **Maintenance** to mute outage alerts for a set duration or schedule a start and end time. Probes keep running, and History marks outages that overlap maintenance. You can end an active mute early or edit or cancel an upcoming one.
- **Profiles.** *Standard* (the default) is about 3 checks a second. *Aggressive* checks everything, every second, to catch the very shortest drops. *Lax* is gentle on your connection. Switch in the dashboard.
- **Updates.** The dashboard tells you when there's a new version, and **Download & Install** updates it in place. With Docker, run `docker pull` instead.
- **Turning the dashboard off.** Right-click the tray icon and untick **Enable WebUI**. Monitoring carries on.

## More detail

<details>
<summary><b>Linux service details</b></summary>

The installer creates a `netscan` system user, puts the program in `/opt/netscan/netscan` (linked from `/usr/local/bin/netscan`), and installs and starts `netscan.service`. History and settings live in `/var/lib/netscan`. Running `install.sh` from a newer tarball upgrades in place.

```sh
systemctl status netscan
journalctl -u netscan -f
```

Linux builds have no tray icon. The service user owns `/opt/netscan`, so the dashboard's **Download & Install** button can update NetScan: it checks the release checksum, swaps the program and exits so systemd starts the new version. If the program's folder isn't writable, the dashboard points you to the release page instead. From a shell, run `netscan -update` and then `sudo systemctl restart netscan`.

To remove it, run `sudo ./uninstall.sh` from the extracted folder. Your history stays in `/var/lib/netscan`; add `--purge` to delete it and the `netscan` user too.

</details>

<details>
<summary><b>Docker details</b></summary>

The image is built for amd64 and arm64, runs as a non-root user (UID 65532) on a minimal distroless base, and is tagged with each version and `latest` at `ghcr.io/aaronburt/netscan`.

- **Network:** host networking lets NetScan see your real router, ARP table and network interfaces. On a bridge network it would see Docker's own gateway.
- **Updates:** the Updates button is hidden in a container, because the image is the update. Run `docker compose pull && docker compose up -d`, or pull and recreate the container.
- **Data:** history and settings live in the `netscan-data` volume. To use a host folder instead, bind-mount it to `/data` and make it writable: `sudo chown -R 65532:65532 ./data`.
- **Pings:** the router and ping checks need unprivileged ping sockets, because the container has no raw-socket rights. Check with `sysctl net.ipv4.ping_group_range`. If the range doesn't include 65532, allow it:

  ```sh
  echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/99-netscan.conf
  sudo sysctl --system
  ```

  Without that, NetScan logs a warning and leaves the router and ping checks as unknown. Drops are still detected from TCP, DNS and HTTP.

</details>

<details>
<summary><b>Windows installer options</b></summary>

```powershell
.\netscan-installer.exe -silent      # install without any windows
.\netscan-installer.exe -uninstall   # remove NetScan
```

Command-line options for `netscan.exe` itself:

| Option | What it does |
|---|---|
| `-headless` | Run in a console window with no tray icon |
| `-config path\to\config.json` | Use a different settings file |
| `-check-update` | Check GitHub for a newer release |
| `-update` | Download and install the latest release |
| `-reset` | Delete all recorded history and exit |

`updater.exe` in the install folder does the same as `-update` on its own: it downloads the latest release, stops NetScan, replaces it and starts it again.

</details>

<details>
<summary><b>How often it checks</b></summary>

With the Standard profile NetScan sends about 3 checks a second:

| Check | How often |
|---|---|
| Router ping | every second |
| First internet ping host (1.1.1.1) | every second |
| Other ping hosts | one every 5 s, taking turns |
| Provider's first hop ping | every 2 s |
| TCP, DNS | one target every 5 s, taking turns |
| HTTP | one target every 15 s, taking turns |

A failed check is retried straight away against another target of the same kind, and anything suspicious switches to fast mode, which checks every target every half second until things settle. The rates are the `intervals` section of `config.json` (`isp_hop_ms`, `wan_icmp_secondary_ms`, `wan_tcp_ms`, `dns_ms`, `http_ms`). Set them all to `normal_ms` to check everything every tick.

</details>

<details>
<summary><b>Alerts and report settings</b></summary>

Alerts are set in `config.json`:

```json
"notify": { "enabled": true, "min_outage_s": 300, "health_alerts": true, "health_after_s": 300 }
```

`min_outage_s` can't go below 30. `health_alerts` turns the alerts about NetScan's own problems on or off, and `health_after_s` (at least 60) is how long a problem must last before you hear about it. Setting `enabled` to `false` turns alerts off completely, including the log warning. The **Alerts** button in the dashboard and **Settings → Outage alerts** in the tray menu change the same setting.

The report is also served at `http://127.0.0.1:9095/api/export/report.html?period=24h|7d|30d` (add `&download=1` to save it as one HTML file). It uses the same history as the dashboard: one-minute summaries are kept for 30 days and drops for 90. Latency figures for a whole period are estimated from those summaries. Coverage is the share of the period NetScan was running, counted from when it began recording that.

</details>

<details>
<summary><b>Health check and watchdog</b></summary>

`http://127.0.0.1:9095/healthz` says whether NetScan is actually working, not just running. It answers `200` when every check passes and `503` when one fails:

| Check | Fails when |
|---|---|
| `probes` | no check result has arrived for 3 minutes (paused counts as fine) |
| `database` | a simple query against `netscan.db` fails or takes over 3 seconds |
| `writes` | saving to the database failed in the last 5 minutes |
| `dropped_samples` | results were dropped because saving fell behind, in the last 5 minutes |
| `disk` | free space where the database lives is below `retention.min_free_disk_mb` (default 1024 MB) |
| `database_size` | `netscan.db` and its WAL are above `retention.max_db_mb` (default 500 MB) |

`netscan -healthcheck` asks the running copy and exits `0` when healthy and `1` when not, printing what failed.

- **Linux service:** the unit runs as `Type=notify` with `WatchdogSec=300`. NetScan feeds the watchdog only while probes and the database work, so systemd restarts it after about 5 minutes of either failing. Low disk or a big database don't cause restarts, since a restart wouldn't fix them. Re-run `install.sh` to get the new unit; the old one keeps working without the watchdog.
- **Docker:** the image's `HEALTHCHECK` runs `netscan -healthcheck` every minute, so `docker ps` shows `unhealthy` when a check fails. Docker doesn't restart unhealthy containers by itself.
- **Uptime tools:** point Uptime Kuma or similar at `/healthz` and alert on anything but `200`.

While a check fails, the dashboard shows a warning under the status line. If it keeps failing for 5 minutes, NetScan sends a **NetScan needs attention** alert, the same way as drop alerts, and **NetScan is working again** when it clears.

</details>

<details>
<summary><b>Backups</b></summary>

NetScan copies its database to a `backups` folder once a day, and again right before a self-update or a history reset. It keeps the newest 7 copies.

| Install | Backup folder |
|---|---|
| Windows | `%LOCALAPPDATA%\NetScan\backups` |
| Linux service | `/var/lib/netscan/backups` |
| Linux, run by hand | `~/.local/share/netscan/backups` |
| Docker | `/data/backups`, inside the `netscan-data` volume |

Each copy is about the size of `netscan.db`, roughly 25 MB with the Standard profile, so 7 copies take about 175 MB.

If the database is damaged when NetScan starts, it moves it aside as `netscan.db.corrupt-<time>` and restores the newest backup that passes a check. If none works, it starts with an empty database.

Change the folder, the number kept or how often backups run in `config.json`:

```json
"backup": { "enabled": true, "dir": "", "keep": 7, "interval_hours": 24 }
```

An empty `dir` means the default folder. A relative `dir` is taken from the data folder. Pointing it at another drive also protects against the disk failing. `GET /api/backups` lists the backups and `POST /api/backups` makes one now.

To restore by hand, stop NetScan, copy a backup over `netscan.db`, delete `netscan.db-wal` and `netscan.db-shm` if they exist, and start it again.

</details>

## For developers

NetScan is written in Go. The platform-specific code lives in `internal/platform` behind build tags, so the core (checks, scheduler, outage detection, storage, dashboard) builds and tests on any OS.

```sh
go vet ./...
go test -race ./...
```

`internal/soak` simulates a week of checks on a fake clock: scripted drops, ping-only and single-check failures that must not count, a two-hour sleep, a crash and restart, a network change and compaction. It then checks every drop was recorded once with the right timing, every minute has its summary, and compaction kept the drops' raw samples. It takes about 10 seconds and runs in CI as its own job:

```sh
NETSCAN_SOAK=1 go test ./internal/soak -v
```

<details>
<summary><b>Building the Windows binaries</b></summary>

The app icon is `assets/logo.svg`. The Windows resource files (`cmd/*/rsrc_windows_amd64.syso`) embed `assets/logo.ico` and are picked up by `go build`. After changing the logo, run `rsrc -ico assets/logo.ico -arch amd64 -o cmd/netscan/rsrc_windows_amd64.syso` and copy the result to `cmd/installer/`.

```powershell
go build -ldflags "-H=windowsgui" -o dist\netscan.exe ./cmd/netscan
go build -ldflags "-s -w" -o dist\updater.exe ./cmd/updater
go build -ldflags "-s -w -H=windowsgui" -o dist\installer-base.exe ./cmd/installer
Compress-Archive -Path dist\netscan.exe, dist\updater.exe -DestinationPath dist\netscan-windows-amd64.zip -Force
cmd /c copy /b dist\installer-base.exe+dist\netscan-windows-amd64.zip dist\netscan-installer.exe
Remove-Item dist\installer-base.exe
```

</details>

<details>
<summary><b>How releases work</b></summary>

Versions are `MAJOR.MINOR` with no patch number. `0.9.8` was the last three-part release, so the next ones are `0.10`, `0.11`, `0.12` and so on, with no upper limit.

Every merged pull request ships its own release as a minor bump (`0.10` → `0.11`). The PR title doesn't set the version, but it still needs a [Conventional Commit](https://www.conventionalcommits.org/) type prefix such as `fix:` or `docs:`, and `!` breaking-change markers are rejected by the `PR title` check.

On merge, the `Release` workflow tests and builds everything, then creates the tag and GitHub Release with `netscan-windows-amd64.zip`, `netscan-installer.exe`, `netscan.exe`, `updater.exe`, `netscan-linux-amd64.tar.gz`, `netscan-linux-arm64.tar.gz`, `checksums.txt` and `checksums.txt.sig`, and pushes the container image to `ghcr.io/aaronburt/netscan` for amd64 and arm64.

- **Signed releases:** the workflow signs `checksums.txt` with an Ed25519 key and uploads `checksums.txt.sig`. Self-update, `-update` and `updater.exe` check that signature against the public keys built into NetScan (`releaseKeys` in `internal/updater/signing.go`) before trusting the checksums, and refuse an unsigned or altered release. Until a key is built in, updates check the checksum only, as before. To set up or replace the key, run `go run ./cmd/signtool keygen`, save the private key as the repository secret `NETSCAN_SIGNING_KEY` (keep an offline copy), and add the public key to `releaseKeys`. To rotate, add the new public key next to the old one, ship a release, then switch the secret. `go run ./cmd/signtool verify checksums.txt` checks a downloaded release by hand.
- **Major release:** never automatic. Go to **Actions → Release → Run workflow**, pick `main`, and set `bump` to `major` (`0.99` → `1.0`).
- **Rebuilding a release:** if a release run fails, run the same workflow with `rebuild_tag` set to the tag (for example `v0.10`) to rebuild and re-upload its assets.

</details>

## License

NetScan is licensed under the [Apache License, Version 2.0](LICENSE). Copyright 2026 Aaron Burt. Third-party components and their licences are listed in [NOTICE](NOTICE); all of them are permissive (MIT, BSD or Apache 2.0).

## Trademarks

The Apache License covers the code, not the name. It does not grant permission to use the NetScan name or logo (section 6 of the licence).

Forks and derived projects are welcome. If you distribute a modified version, give it a different name and a different logo, and do not present it as the official NetScan or imply that it is made, endorsed or supported by the NetScan project. Saying that your project is "based on NetScan" or "a fork of NetScan" is fine.

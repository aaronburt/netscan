<p align="center"><img src="assets/logo.svg" width="96" alt="NetScan logo"></p>

# NetScan

A lightweight internet stability monitor for Windows and Linux (amd64 and arm64, including the Raspberry Pi) designed to detect micro-drops, isolate connection faults, and log historical network health.

## Features

- **Micro-Drop Detection**: High-frequency probing to catch outages lasting under 10 seconds.
- **Fault Domain Isolation**: Identifies failures at Gateway, WAN, DNS, or HTTP levels.
- **System Tray Integration**: Background monitoring with dynamic status icon.
- **Web Dashboard**: Built-in UI for inspecting latency, outages, and event timelines.
- **Telemetry & Exports**: SQLite-backed history with exportable reports.
- **Self-Updating**: Direct GitHub release checking, background notifications, and one-click in-place updates.

## Build

The app icon lives in `assets/logo.svg`. The Windows resource files (`cmd/*/rsrc_windows_amd64.syso`) embed `assets/logo.ico` and are picked up automatically by `go build`. To regenerate after changing the logo: `rsrc -ico assets/logo.ico -arch amd64 -o cmd/netscan/rsrc_windows_amd64.syso` (and copy to `cmd/installer/`).

```powershell
go build -ldflags "-H=windowsgui" -o dist\netscan.exe ./cmd/netscan
go build -ldflags "-s -w" -o dist\updater.exe ./cmd/updater
go build -ldflags "-s -w -H=windowsgui" -o dist\installer-base.exe ./cmd/installer
Compress-Archive -Path dist\netscan.exe, dist\updater.exe -DestinationPath dist\netscan-windows-amd64.zip -Force
cmd /c copy /b dist\installer-base.exe+dist\netscan-windows-amd64.zip dist\netscan-installer.exe
Remove-Item dist\installer-base.exe
```

## How often it probes

In normal mode NetScan makes about 3 probes a second:

| Probe | Normal mode |
|---|---|
| Gateway ping | every second |
| First WAN ping host (1.1.1.1) | every second |
| Other WAN ping hosts | one every 5 s, alternating |
| ISP hop ping | every 2 s |
| WAN TCP, DNS | one target every 5 s, rotating |
| HTTP | one target every 15 s, rotating |

A failed probe is confirmed straight away against another target in the same layer, and anything suspicious switches to fast mode, which probes every target every 0.5 s until things settle. Those rates are the `intervals` section of `config.json` (`isp_hop_ms`, `wan_icmp_secondary_ms`, `wan_tcp_ms`, `dns_ms`, `http_ms`). Set them all to `normal_ms` to probe every layer every tick.

## Development

NetScan runs on Windows and Linux. OS-specific code lives in `internal/platform` behind build tags, and the core packages (probes, scheduler, detector, store, server) build and test on any OS.

```sh
go vet ./...
go test -race ./...
```

## Installation

Run the self-contained installer:

```powershell
.\dist\netscan-installer.exe
```

Or install silently:

```powershell
.\dist\netscan-installer.exe -silent
```

To uninstall:

```powershell
.\dist\netscan-installer.exe -uninstall
```

Or use Windows Settings -> Installed Apps -> NetScan -> Uninstall.

## Linux

Linux builds are headless: there is no tray icon, and the dashboard is served on the loopback address only ([http://127.0.0.1:9095](http://127.0.0.1:9095)). Download the tarball for your CPU from the [latest release](https://github.com/aaronburt/netscan/releases/latest) (`netscan-linux-amd64.tar.gz`, or `netscan-linux-arm64.tar.gz` for a Raspberry Pi 4 or other 64-bit ARM board), then install it as a systemd service:

```sh
tar -xzf netscan-linux-arm64.tar.gz
cd netscan-linux-arm64
sudo ./install.sh
```

The script creates a `netscan` system user, installs the binary to `/opt/netscan/netscan` (linked from `/usr/local/bin/netscan`) and the unit to `/etc/systemd/system/netscan.service`, then enables and starts the service. History and config live in `/var/lib/netscan`. Running `install.sh` again from a newer tarball upgrades in place.

```sh
systemctl status netscan
journalctl -u netscan -f
```

The service user owns `/opt/netscan`, so the dashboard's **Download & Install** button can update NetScan itself: it verifies the release checksum, swaps the binary, and exits so systemd (`Restart=always`) starts the new version. If the binary's directory isn't writable (for example a binary you placed in `/usr/local/bin` yourself), the dashboard points you to the release page instead. To update from a shell, run `sudo systemctl restart netscan` after `netscan -update`, or re-run `install.sh` from the new tarball.

To remove it, run `sudo ./uninstall.sh` from the extracted tarball. Your history is kept in `/var/lib/netscan`; add `--purge` to delete it and the `netscan` user too.

## Docker

NetScan also ships as a container image for amd64 and arm64, including a Raspberry Pi 4 or other 64-bit ARM board. The image runs headless as a nonroot user on a distroless base. Run Compose on the host you want to monitor:

```sh
docker compose up -d --build                  # build from this checkout
docker compose pull && docker compose up -d   # or run the published image
```

Published images are at `ghcr.io/aaronburt/netscan`, with a version tag and `latest` on every release.

- **Network:** the Compose file uses host networking, so NetScan sees the host's default gateway, ARP table and interfaces. The gateway checks depend on that. On a bridge network it would see Docker's own gateway instead.
- **Dashboard:** it listens on `127.0.0.1:9095` on the host. From another machine, open an SSH tunnel with `ssh -L 9095:127.0.0.1:9095 <host>` and browse to http://127.0.0.1:9095 there. The dashboard has no login, so it stays on loopback.
- **Updates:** the Updates button is hidden in a container, because the image is the update. Run `docker compose pull && docker compose up -d` to move to a new release.
- **Data:** history and config live in the `netscan-data` volume. To keep them in a host folder, bind-mount it and make it writable by UID 65532: `sudo chown -R 65532:65532 ./data`.
- **Pings:** gateway and WAN ping checks need unprivileged ping sockets, since the container has no raw-socket rights. Check the host with `sysctl net.ipv4.ping_group_range`. If the range does not include 65532, allow it:

  ```sh
  echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/99-netscan.conf
  sudo sysctl --system
  ```

  Without that, NetScan logs a warning and leaves the gateway and WAN ping layers unknown. Outage detection still uses TCP, DNS and HTTP.

## Usage

### Standard Mode (System Tray)

```powershell
.\dist\netscan.exe
```

Open the dashboard in your browser:
[http://127.0.0.1:9095](http://127.0.0.1:9095)

### Headless Mode (Console)

```powershell
.\dist\netscan.exe -headless
```

### Custom Configuration

```powershell
.\dist\netscan.exe -config path\to\config.json
```

### Turning the Dashboard Off

Right-click the tray icon and untick **Enable WebUI** to stop serving the dashboard. It takes effect immediately, is remembered across restarts (`"http": {"enabled": false}` in `config.json`), and probing and recording carry on as before. The dashboard-related tray items are greyed out while it is off.

### Outage Alerts

When an outage lasts 5 minutes, NetScan alerts you once for that outage. An outage here is the usual rule: at least two of TCP, DNS and HTTP failing together (ICMP alone never counts). Each alert also writes a `significant outage` warning to the log. Where the desktop alert shows depends on where NetScan runs:

- **Windows**: a toast notification.
- **Linux with a desktop session**: `notify-send`, when it is installed.
- **Linux service or Docker**: no desktop to alert, so the log warning is the alert. Watch it with `journalctl -u netscan` or `docker logs`.

Change it in `config.json`:

```json
"notify": { "enabled": true, "min_outage_s": 300, "health_alerts": true, "health_after_s": 300 }
```

`min_outage_s` cannot go below 30. `health_alerts` turns the alerts about NetScan's own problems on or off, and `health_after_s` (at least 60) is how long a problem must last before you hear about it. Setting `enabled` to `false` turns alerts off completely: no desktop alert and no log warning. You can also flip it without editing the file, with the **Alerts** button in the dashboard header or **Settings → Outage alerts** in the tray menu. The choice is saved to `config.json` and takes effect immediately.

### Health Check

`GET /healthz` reports whether NetScan is actually working, not just running. It answers `200` when every check passes and `503` when one fails:

| Check | Fails when |
| --- | --- |
| `probes` | no probe result has arrived for 3 minutes (a paused monitor counts as healthy) |
| `database` | a simple query against `netscan.db` fails or takes over 3 seconds |
| `writes` | a write to the database failed in the last 5 minutes |
| `dropped_samples` | samples were dropped because the writer fell behind in the last 5 minutes |
| `disk` | free space where the database lives is below `retention.min_free_disk_mb` (default 1024 MB) |
| `database_size` | `netscan.db` and its WAL together are above `retention.max_db_mb` (default 500 MB) |

```json
{"app":"netscan","status":"ok","version":"v0.14","uptime_s":5400,"checks":[{"name":"probes","ok":true,"detail":"last result 1s ago"}, ...]}
```

`netscan -healthcheck` asks the running instance and exits `0` when it is healthy and `1` when it is not, printing the failing checks.

- **systemd:** the service runs as `Type=notify` with `WatchdogSec=300`. NetScan pings the watchdog only while probes and the database work, so systemd restarts it after about 5 minutes of either failing. Low disk or a large database don't trigger a restart, since a restart wouldn't fix them. Re-run `install.sh` to pick up the new unit file. The old unit keeps working without the watchdog.
- **Docker:** the image has a `HEALTHCHECK` that runs `netscan -healthcheck` every minute, so `docker ps` shows the container as `unhealthy` when checks fail. Docker does not restart unhealthy containers by itself.
- **Uptime tools:** point Uptime Kuma or similar at `http://127.0.0.1:9095/healthz` and alert on anything other than `200`.

When the overall status changes, NetScan logs `health check failing` with the failing checks, and `health check passing again` when it recovers. The dashboard shows a warning under the status line while any check fails.

If a check keeps failing for 5 minutes, NetScan also sends a **NetScan needs attention** alert, the same way as outage alerts, and a **NetScan is working again** alert when it clears. See [Outage Alerts](#outage-alerts) for where alerts show and how to turn them off.

### PDF Report

**Export → Full report (PDF)** in the dashboard opens a printable report in a new tab, for the last 24 hours, 7 days or 30 days. It has a summary, a timeline and heatmap of the outages, what caused them, speed and latency charts, the full outage log, which profile was running, and a plain description of how outages are decided. Use the **Print or save as PDF** button (or your browser's print command) and choose **Save as PDF**; the page is laid out as A4 sheets with the page breaks already placed. **Download page** saves the same report as one self-contained HTML file.

The report is also served at `http://127.0.0.1:<port>/api/export/report.html?period=24h|7d|30d` (add `&download=1` to save it). It reads the same database as the dashboard, so it only covers what NetScan recorded: one-minute summaries are kept 30 days and events 90. Latency figures for a whole period are estimated from those summaries. Packet-coverage is shown as "Not recorded" because it is not tracked yet.

### Checking & Installing Updates

Check GitHub for available releases:

```powershell
.\dist\netscan.exe -check-update
```

Download and apply latest update directly:

```powershell
.\dist\netscan.exe -update
```

Or run the standalone updater helper in the `dist\` folder (pulls latest release, stops `netscan.exe`, replaces the binary, and relaunches it):

```powershell
.\dist\updater.exe
```

## Releases

Versions are `MAJOR.MINOR` with no patch number. `0.9.8` was the last three-part release, so the next ones are `0.10`, `0.11`, `0.12` and so on, with no upper limit. Older three-part tags stay as they are.

Every merged PR ships its own release, and each one is a minor bump (`0.10` → `0.11`). The PR title does not set the version. It still needs a [Conventional Commit](https://www.conventionalcommits.org/) type prefix such as `fix:` or `ci:`, and `!` breaking-change markers are rejected.

A `PR title` check enforces the format. On merge, the `Release` workflow tests and builds the Windows binaries, then creates the tag and GitHub Release with `netscan-windows-amd64.zip`, `netscan-installer.exe`, `netscan.exe`, `updater.exe`, `netscan-linux-amd64.tar.gz`, `netscan-linux-arm64.tar.gz` and `checksums.txt`. After the release exists, the same workflow pushes the container image to `ghcr.io/aaronburt/netscan` for amd64 and arm64, tagged with the version and `latest`.

### Major release

Major releases are never automatic. Go to **Actions → Release → Run workflow**, pick `main`, and set `bump` to `major` (`0.99` → `1.0`).

### Rebuilding a release

If a release run fails, run the same workflow with `rebuild_tag` set to the tag (e.g. `v0.10`) to rebuild and re-upload its assets.

## License

NetScan is licensed under the [Apache License, Version 2.0](LICENSE). Copyright 2026 Aaron Burt. Third-party components and their licences are listed in [NOTICE](NOTICE); all of them are permissive (MIT, BSD or Apache 2.0).

## Trademarks

The Apache License covers the code, not the name. It does not grant permission to use the NetScan name or logo (section 6 of the licence).

Forks and derived projects are welcome. If you distribute a modified version, give it a different name and a different logo, and do not present it as the official NetScan or imply that it is made, endorsed or supported by the NetScan project. Saying that your project is "based on NetScan" or "a fork of NetScan" is fine.

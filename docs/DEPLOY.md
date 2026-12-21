# Deployment

Ziel: `ssh -p 2222 play.<domain>`. Der Spielserver lauscht auf Port 2222 (Host und Container).
Es gibt keinen System-sshd für Spieler, keine Shell und keinen ForceCommand.

## 1. Voraussetzungen

- Linux-Host mit Docker (Compose v2). Optional: gVisor (`runsc`).
- DNS: `play.<domain>` zeigt auf den Host.
- Der Admin-sshd des Hosts bleibt auf seinem eigenen Port und möglichst nur über VPN erreichbar (siehe Abschnitt 5).

## 2. Geheimnisse

Der Seed-Salt macht die Tagesdungeons unvorhersagbar. Er ist Pflicht, hat keinen Default und wird nie geloggt.

```sh
echo "DUNGEON_SEED_SALT=$(docker run --rm ghcr.io/simonjenny/daily-dungeon:latest --gen-salt)" > .env
chmod 600 .env
```

Den Salt zusätzlich sicher sichern (Passwortmanager). Wird er ersetzt, ändern sich alle künftigen Dungeons
(bereits gespielte Tage bleiben in der Rangliste, die Grabsteine passen dann aber nicht mehr zur Karte).
Der Host-Key liegt im Volume `dungeon-data` (`/data/host_ed25519`, 0600) und wird beim ersten Start erzeugt.
Auch das Volume sichern, sonst warnen SSH-Clients nach einem Neuaufbau vor einem geänderten Host-Key.

## 3. Start

Das Image baut GitHub Actions (`.github/workflows/image.yml`) und veröffentlicht es als `ghcr.io/simonjenny/daily-dungeon`
(`latest`, `sha-<commit>`, bei Tag `v1.2.3` auch `1.2.3`; amd64 + arm64, mit SBOM und Provenance).
Der Server zieht es nur: `docker compose pull && docker compose up -d`. Auf dem Server liegen nur zwei Dateien: `compose.yml` und `.env`.

**Einmalig:** GitHub → Profil → Packages → `daily-dungeon` → Package settings → Change visibility → **Public**
(neue Pakete sind zuerst privat; die Umstellung geht nur im Web).

```sh
docker compose up -d
docker compose ps        # Status "healthy"
docker compose logs -f   # JSON-Logs
ssh -t -p 2222 play.<domain>                          # Test
```

Mit gVisor (zusätzliche Isolation, der Container spricht nicht direkt mit dem Host-Kernel):

```sh
# /etc/docker/daemon.json: {"runtimes": {"runsc": {"path": "/usr/local/bin/runsc"}}}, danach Docker neu starten
docker compose -f compose.yml -f compose.gvisor.yml up -d
```


## 4. Was das Compose-File absichert

| Massnahme | Wirkung |
|---|---|
| distroless/static, kein Shell, kein Paketmanager | nichts zum Nachladen oder Aufrufen im Image |
| UID 65532, `read_only`, nur `/data` beschreibbar | Eindringling kann keine Binaries ablegen |
| `cap_drop: ALL`, `no-new-privileges` | keine Capabilities, kein Rechtegewinn |
| Docker-Standard-Seccomp | Syscall-Filter aktiv (nie `unconfined`) |
| `mem_limit` 256 MB, `cpus` 1, `pids_limit` 256, `nofile` 2048 | ein Angriff erschöpft nicht den Host |
| Bridge ohne Masquerade | Container kann keine Verbindungen ins Internet aufbauen |
| Healthcheck `server --healthcheck` | kein Shell nötig |

**Egress zusätzlich per Firewall sperren** (Verteidigung in der Tiefe, falls jemand das Netzwerk ändert).
Das Netz hat ein festes Subnetz (`172.29.0.0/16` in `compose.yml`). Die Regel verwirft neue Verbindungen *aus* diesem Netz;
Antworten auf eingehende Spielerverbindungen (ESTABLISHED) bleiben erlaubt. Als systemd-Unit, damit sie nach jedem Reboot
und Docker-Neustart gesetzt wird (`/etc/systemd/system/dungeon-egress.service`):

```ini
[Unit]
Description=Dungeon: ausgehende Verbindungen des Containernetzes sperren
After=docker.service
Requires=docker.service
PartOf=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c "iptables -C DOCKER-USER -s 172.29.0.0/16 -m conntrack --ctstate NEW -j DROP 2>/dev/null || iptables -I DOCKER-USER -s 172.29.0.0/16 -m conntrack --ctstate NEW -j DROP"
ExecStop=/bin/sh -c "iptables -D DOCKER-USER -s 172.29.0.0/16 -m conntrack --ctstate NEW -j DROP 2>/dev/null || true"

[Install]
WantedBy=multi-user.target
```

`systemctl enable --now dungeon-egress`. Test: `docker run --rm --network dungeon_front busybox:stable wget -T 4 -qO- http://1.1.1.1`
muss fehlschlagen, und `iptables -L DOCKER-USER -n -v` zeigt steigende Paketzähler bei DROP.

**Strengeres Seccomp (optional):** Das Docker-Standardprofil ist bewusst nicht ersetzt. Ein eigenes Allowlist-Profil
(`security_opt: seccomp=./seccomp.json`) lässt sich mit `strace -c -f` unter Last erheben. Ein zu enges Profil
bringt den Go-Runtime zum Absturz, daher nur mit Test unter gVisor/Last einführen.

## 5. Admin-Zugang (nur Dokumentation)

Der Host-sshd lauscht **nicht** öffentlich. Empfohlen: Tailscale oder WireGuard, sshd nur dort binden.

```text
# /etc/ssh/sshd_config.d/10-admin.conf   (Beispiel Tailscale)
Port 2200
ListenAddress 100.x.y.z        # Tailscale-IP des Hosts
PasswordAuthentication no
PermitRootLogin no
```

Firewall: öffentlich nur TCP 2222 (Spiel) offen. Der Admin-Port nur auf dem VPN-Interface.

## 6. Konfiguration (Umgebungsvariablen)

Ungültige Werte sind ein Startfehler (Exit 2), nie ein stilles Weiterlaufen.

| Variable | Default | Bedeutung |
|---|---|---|
| `DUNGEON_SEED_SALT` / `DUNGEON_SEED_SALT_FILE` | **Pflicht** | geheimer Salt (mind. 16 Zeichen) |
| `DUNGEON_TZ` | `Europe/Zurich` | Zeitzone für den Tageswechsel |
| `DUNGEON_ADDR` | `:2222` | Listen-Adresse |
| `DUNGEON_HOST_KEY` | `/data/host_ed25519` | ed25519 Host-Key (wird erzeugt, 0600) |
| `DUNGEON_DB` | `/data/dungeon.db` | SQLite-Datei |
| `DUNGEON_MAX_CONNS` / `_MAX_CONNS_PER_IP` | 500 / 5 | gleichzeitige Verbindungen |
| `DUNGEON_HANDSHAKE_RATE` / `_BURST` | 0.5/s / 5 | Handshakes pro IP (IPv6 pro /64) |
| `DUNGEON_STRIKE_LIMIT` / `_WINDOW` | 5 / 10m | Strikes im Fenster bis zur Sperre |
| `DUNGEON_BAN_STEPS` | 15m,6h,24h | Sperrdauer je Rückfall (letzte Stufe gilt weiter). Leer = keine Sperren |
| `DUNGEON_ALLOW_IPS` | leer | Nie sperren: IPs oder CIDRs, kommagetrennt (in `.env`, z.B. die eigene IP) |
| `DUNGEON_MAX_AUTH_TRIES` | 6 | Auth-Versuche pro Verbindung |
| `DUNGEON_HANDSHAKE_TIMEOUT` | 10s | Zeit bis Authentifizierung |
| `DUNGEON_IDLE_TIMEOUT` | 10m | Inaktivität (Warnung 1 Min. vorher im Spiel) |
| `DUNGEON_MAX_SESSION` | 2h | maximale Sitzungsdauer |
| `DUNGEON_INPUT_RATE` / `_BURST` | 100 B/s / 512 | Eingabelimit pro Sitzung |
| `DUNGEON_LOG_LEVEL` | info | debug, info, warn, error |
| `DUNGEON_DEV_REPLAY` | aus | `1` = unbegrenzte Versuche pro Tag (ersetzt den eigenen Tageslauf). **Nur lokal testen, nie in Produktion**; der Server loggt eine Warnung. |
| `DUNGEON_COLORS` | Truecolor | Bei Terminals mit `256color` in `TERM` wird Truecolor verwendet. `256` = nie Truecolor erzwingen (Fallback auf 256 Farben). |

## 7. Betrieb

- **Logs:** JSON auf stdout (`event`, `ip`, `fp`, …). Wichtige Events: `connect`, `disconnect` (mit `duration_ms`), `session_start/end`,
  `request_rejected`, `channel_rejected`, `rate_limit`, `input_flood`, `scanner_disconnect`, `panic`. Spielerinhalte sind vor dem Loggen sanitisiert.
- **Updates:** `docker compose ... up -d` trennt laufende Sitzungen hart (kein Drain). Ein offener Run wird dabei in der Regel
  als "Verbindung getrennt" abgeschlossen; wird der Prozess vorher beendet, bleibt er offen und zählt trotzdem als gespielt (die DB-Zeile existiert seit dem Start).
- **Backup:** Volume `dungeon-data` (SQLite im WAL-Modus: besser `sqlite3 .backup` oder Container kurz stoppen).
- **Schwachstellen:** vor jedem Release `govulncheck ./...`; Basis-Image regelmässig neu bauen (`--pull`).

# Daily Dungeon über SSH

Ein Terminal-RPG, das man per `ssh` spielt. Eigener, gehärteter SSH-Server in Go (kein sshd, keine Shell).
Erstes Spiel: **Daily Dungeon**, ein Dungeon pro Tag, ein Versuch pro SSH-Schlüssel, Permadeath, Rangliste, Grabsteine mit Botschaft.

![Daily Dungeon: Ego-Perspektive mit Heldenporträt, Gegner und Minikarte im Seitenpanel](docs/screenshot.png)

- Dein SSH-Schlüssel (SHA256-Fingerprint) ist deine Identität, es gibt keine Passwörter.
- Ohne Schlüssel kommst du als Gast hinein (unbegrenzte Versuche, keine Rangliste, nichts wird gespeichert).
- Sicherheit und Threat Model: [docs/SECURITY.md](docs/SECURITY.md). Betrieb: [docs/DEPLOY.md](docs/DEPLOY.md).

## Online spielen

```sh
ssh -p 2222 dungeon.b65.ch
```

## Lokal ausprobieren

```sh
export DUNGEON_SEED_SALT=$(go run ./cmd/server --gen-salt)
DUNGEON_ADDR=127.0.0.1:2222 DUNGEON_HOST_KEY=./data/host DUNGEON_DB=./data/dungeon.db go run ./cmd/server
# in einem zweiten Terminal (mindestens 80x24):
ssh -t -p 2222 localhost
```

Steuerung: Pfeile/`hjkl`/`wasd` bewegen, **Leertaste** schlägt in Blickrichtung zu (Gegner, Fässer und Kisten; in einen Gegner laufen greift nicht an), `e` Heiltrank, `.` warten, `q` `q` aufgeben.
Das Spiel startet in der Ego-Perspektive (3D, mit Minikarte oben rechts); `v` wechselt zur Draufsicht: dort gehen ↑/↓ vor und zurück, ←/→ drehen (kostet keinen Zug).
Ab 104 Spalten Terminalbreite erscheint rechts ein Panel mit Helden- und Gegnerporträt und den Werten.
`>` führt eine Ebene tiefer, auf Ebene 5 wartet der Wächter. Ein `†` ist das Grab eines anderen Spielers von heute.

## Entwickeln

```sh
go vet ./... && go test -race ./...
go test -fuzz=FuzzText -fuzztime=30s ./internal/sanitize
staticcheck ./... && govulncheck ./...
```

| Paket | Aufgabe |
|---|---|
| `cmd/server` | Start, Konfiguration, Glue zwischen SSH und Spiel |
| `internal/sshserver` | SSH-Policy, Limits, Logging (kennt kein Spiel) |
| `internal/ratelimit`, `internal/sanitize`, `internal/identity` | Limits, Eingabe-Allowlist, Schlüssel-ID |
| `internal/store` | SQLite: Spieler, Runs, Grabsteine, Ranglisten |
| `internal/game` | Menügerüst (Titel, Name, Hauptmenü, `Module`-Interface) |
| `internal/game/daily` | Daily Dungeon: Generator, Regeln, Oberfläche |

Neues Spiel = Typ mit `Title()` und `New(Player, w, h) tea.Model` (siehe `game.Module`) und Eintrag in `cmd/server/main.go`.

## Lizenz

[MIT](LICENSE)

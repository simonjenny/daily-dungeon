# Daily Dungeon

Terminal-RPG über öffentliches SSH. Überblick und Paketliste: `README.md`. Threat Model: `docs/SECURITY.md`. Betrieb: `docs/DEPLOY.md`.

## Befehle

```sh
go vet ./... && go test -race -count=1 ./...
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
go test -fuzz=FuzzText -fuzztime=30s ./internal/sanitize
```

Lokal starten: siehe README, Abschnitt «Lokal ausprobieren».

## Regeln

1. Der Server ist öffentlich erreichbar. Vor Änderungen an `internal/sshserver`, `internal/sanitize`, `internal/identity` oder `internal/ratelimit` zuerst `docs/SECURITY.md` lesen und bei Bedarf im selben Commit nachführen.
2. Es gibt keine Shell und keinen Exec-Pfad. Andere SSH-Requests als `pty-req`, `window-change` und `shell` bleiben abgelehnt.
3. Text von Spielern läuft beim Eingang und beim Rendern durch `internal/sanitize`.
4. Ein Versuch pro Tag und Schlüssel wird in der Datenbank erzwungen, nicht nur im Spielcode.
5. `internal/sshserver` kennt kein Spiel. Neue Spiele implementieren `game.Module` und werden in `cmd/server/main.go` eingetragen.
6. Keine Geheimnisse in Code, Logs oder Commits (Host-Key, `DUNGEON_SEED_SALT`).
7. Der Prod-Server baut nichts, er zieht das Image, das GitHub Actions veröffentlicht.

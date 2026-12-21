# Projekt: RPG über SSH (öffentlicher Server, maximal gehärtet)

## Ziel
Baue ein Terminal-RPG, das man ohne Installation spielt:

    ssh play.<domain>

Man bekommt sofort eine TUI mit dem Spiel. Dahinter gibt es keine Shell, keinen Systemuser und kein OpenSSH, sondern nur das Spiel. Der Server ist öffentlich im Internet erreichbar, deshalb hat Sicherheit oberste Priorität vor Features.

## Grundprinzip der Architektur
- **Kein System-`sshd`, kein `ForceCommand`, keine Login-Shell.** Der SSH-Server ist ein eigenes Go-Binary auf Basis von `golang.org/x/crypto/ssh`, verwendet über **charmbracelet/wish**.
- Das Spiel läuft als wish-Middleware mit **Bubble Tea** (TUI) und **Lip Gloss** (Styling).
- Die Angriffsfläche soll im Wesentlichen aus `x/crypto/ssh` und unserer eigenen Input-Verarbeitung bestehen, mehr nicht.
- Persistenz: zuerst SQLite (z. B. `modernc.org/sqlite`, CGO-frei, damit das Binary statisch bleibt), später optional Postgres. Für alle Queries ausschliesslich Prepared Statements.
- Go in der aktuellen stabilen Version, statisch gelinkt (`CGO_ENABLED=0`).

## Identität / Accounts
- **Der SSH-Public-Key ist der Account.** Der SHA256-Fingerprint des Keys ist die Spieler-ID. Es gibt keine Passwörter und keine Registrierung, der Key ist das Savegame.
- Spieler ohne Key spielen als Gast über `keyboard-interactive`, das jeden Login akzeptiert. Gast-Spielstände sind temporär und landen nicht im Leaderboard.
- Beim ersten Login mit einem neuen Key wird ein Spielername abgefragt. Dieser wird validiert und sanitisiert (siehe unten), mit einer Längenbegrenzung von z. B. 3–16 Zeichen.
- Password-Auth ist komplett deaktiviert.

## Sicherheits-Härtung (Pflicht, nicht optional)

### SSH-Protokoll-Ebene
- Nur `session`-Channels annehmen. Alle anderen Channel-Typen ablehnen: `direct-tcpip`, `forwarded-tcpip`, `x11`, `auth-agent@openssh.com` usw.
- Innerhalb der Session nur diese Requests erlauben: `pty-req`, `window-change`, `shell`.
- Explizit ablehnen und loggen: `exec`, `subsystem` (inkl. sftp), `env`, `tcpip-forward`, `cancel-tcpip-forward`, `x11-req`, `auth-agent-req@openssh.com`, `signal` und alles Unbekannte.
- Ohne PTY wird die Verbindung mit einer freundlichen Meldung beendet („Bitte mit `ssh -t` verbinden“).
- Keine Forwarding-Handler in wish registrieren. Verifizieren, dass `exec` (z. B. `ssh host 'ls'`) sauber abgewiesen wird.
- Nur moderne Algorithmen:
  - KEX: `curve25519-sha256`, `curve25519-sha256@libssh.org` (optional zusätzlich `sntrup761x25519-sha512@openssh.com`, falls die Library es unterstützt)
  - Ciphers: `chacha20-poly1305@openssh.com`, `aes256-gcm@openssh.com`, `aes128-gcm@openssh.com`
  - MACs: nur ETM-Varianten oder AEAD
  - Host-Key: ed25519
  - Client-Pubkeys: ed25519, ecdsa, rsa-sha2-256/512 (kein ssh-rsa mit SHA1)
- Der Host-Key wird einmal erzeugt und persistent gespeichert, als Volume oder Secret, damit Deploys keine MITM-Warnung auslösen. Pfad konfigurierbar, Dateirechte 0600.
- Server-Banner/Version neutral halten, keine Versionsdetails preisgeben.

### Timeouts & Limits
- Handshake-Timeout: ca. 10 s
- Idle-Timeout ohne Input: z. B. 10 min, mit Vorwarnung im Spiel
- Maximale Session-Dauer: z. B. 2 h, konfigurierbar
- Maximale gleichzeitige Verbindungen global (z. B. 500) und pro IP (z. B. 5)
- Rate-Limit auf **neue Handshakes** pro IP als Token-Bucket, weil die Handshake-Kryptografie der teure Teil ist. Bei Überschreitung die TCP-Verbindung sofort schliessen, noch vor dem Handshake.
- Maximale Anzahl Auth-Versuche pro Verbindung niedrig halten (z. B. 6).
- Input-Rate pro Session drosseln (z. B. max. 100 Bytes/s im Mittel, mit kleinem Burst). Wenn das Limit dauerhaft überschritten wird, die Session trennen.
- Maximale Länge von Eingabepuffern begrenzen.
- `window-change`/`pty-req`-Grössen clampen: Breite 20–300, Höhe 10–100. Werte ausserhalb werden geklemmt, nie direkt übernommen.
- Context-Cancellation sauber durchreichen, damit beim Disconnect alle Goroutines enden. Mit einem Test auf Goroutine-Leaks absichern (z. B. `go.uber.org/goleak`).
- Pro Session nur begrenzt Speicher allozieren, keine unbegrenzt wachsenden Strukturen (Chat-History, Log-Buffer usw. als Ring-Buffer).

### Terminal-Injection / Output-Sanitizing (kritisch)
- **Jeder Text, der von Spielern stammt** (Namen, Chat, Grabstein-Nachrichten, alles), wird vor dem Speichern UND vor dem Rendern bei anderen Spielern sanitisiert.
- Vorgehen per Allowlist: nur druckbare Unicode-Zeichen erlauben. Entfernen:
  - C0-Steuerzeichen (0x00–0x1F) inkl. ESC (0x1B), ausser explizit erlaubtem Zeilenumbruch, wo sinnvoll
  - DEL (0x7F) und C1-Steuerzeichen (0x80–0x9F)
  - damit alle CSI-, OSC- und DCS-Sequenzen. Ziel: kein OSC 52 (Clipboard setzen), kein OSC 8 (Hyperlink-Phishing), keine Titel-Manipulation, kein Cursor-Hijacking.
  - Bidi-Steuerzeichen (U+202A–U+202E, U+2066–U+2069) und Zero-Width-Zeichen, soweit sie zum Spoofing taugen
- Unicode normalisieren (NFC). Die Anzeigebreite mit einer Library wie `go-runewidth` oder `uniseg` berechnen, damit breite Zeichen und Emojis das Layout nicht sprengen.
- Den Sanitizer als eigenes Paket bauen, mit umfangreichen Unit-Tests und Fuzz-Tests (`go test -fuzz`).

### Laufzeitumgebung / Deployment
- Multi-Stage-Dockerfile mit Endimage `gcr.io/distroless/static` oder `scratch` (ohne Shell, Paketmanager und Busybox).
- Läuft als non-root (z. B. UID 65532).
- Root-FS read-only, beschreibbar ist nur das Daten-Volume (DB + Host-Key).
- `cap_drop: ALL`; die Capability `NET_BIND_SERVICE` nur dann, wenn direkt auf Port 22 gebunden wird. Alternativ im Container auf 2222 lauschen und Port 22 → 2222 mappen. Diese Variante bevorzugen.
- `security_opt: no-new-privileges:true` und ein Seccomp-Profil (Default oder strenger).
- Optionale Container-Runtime **gVisor** (`runsc`): docker-compose-Variante und Doku dafür bereitstellen.
- Netzwerk: **kein Egress**. Der Container braucht kein Internet. Bei externem Postgres nur diese eine Verbindung zulassen, z. B. über ein internes Docker-Netzwerk.
- Limits für Memory, CPU und pids im Compose-File setzen.
- Healthcheck ohne Shell: Das Binary bringt einen eigenen `--healthcheck`-Modus mit.
- Spiel-SSH auf Port 22 eines eigenen VPS bzw. einer eigenen IP. **Die Admin-SSH des Hosts liegt auf einem anderen Port und ist nur über Tailscale/WireGuard erreichbar.** Dazu kurze Doku, kein Code nötig.

### Logging & Monitoring
- Strukturiertes Logging (`log/slog`, JSON) mit: Zeit, IP, Key-Fingerprint, Event-Typ.
- Loggen: Connect, Disconnect (mit Dauer), Auth-Methode, **abgelehnte Channel-Typen und Requests** (Scanner-Signal), Rate-Limit-Treffer, Input-Flood-Disconnects.
- Keine Spieler-Inhalte ungefiltert ins Log schreiben, auch dort sanitisieren, damit niemand Log-Injection betreiben kann.
- Optional ein Prometheus-Metrics-Endpoint, der nur auf localhost oder dem internen Netz lauscht, nie öffentlich.

## Das erste Spiel: „Daily Dungeon“
Damit fangen wir an: kleiner Umfang, hoher Wiederspielwert.

- Ein prozedural generierter Dungeon **pro Tag**. Der Seed wird aus dem Datum abgeleitet (Zeitzone Europe/Zurich, konfigurierbar), alle Spieler bekommen denselben Dungeon.
- **Ein Versuch pro Tag pro Key** (Wordle-Mechanik). Gäste dürfen beliebig oft, kommen aber nicht ins Leaderboard.
- Roguelike-Grundmechanik: rundenbasiert, Grid-Map, Bewegung mit Pfeiltasten/WASD/hjkl, Gegner, Items, Treppen nach unten, Tod ist endgültig.
- **Leaderboard** pro Tag und All-Time, nach Key-Fingerprint bzw. Spielername.
- **Geister-Mechanik (asynchroner Multiplayer):** Stirbt ein Spieler, bleibt an der Todesstelle ein Grabstein mit Name und einer kurzen Nachricht (max. 60 Zeichen, sanitisiert). Spätere Spieler desselben Tages sehen diese Grabsteine im Dungeon und können sie lesen.
- Nach dem Run: Zusammenfassung plus „teilbares“ Ergebnis als Text (z. B. Emoji-Grid wie bei Wordle), bereits sanitisiert.
- Screens: Title/Intro → Namenswahl (nur beim ersten Mal) → Spiel → Game Over/Ergebnis → Leaderboard.
- Die Darstellung muss auch in 80×24 funktionieren. Bei zu kleinem Terminal kommt eine Meldung „Terminal vergrössern“ statt kaputtem Layout.
- Farben über Lip Gloss mit sinnvollem Fallback für Terminals ohne Truecolor.

## Spätere Ideen (noch NICHT umsetzen, nur Architektur offen halten)
- **Mini-MUD:** Echtzeit-Räume, in denen man andere Spieler sieht, mit Shared State und Tick-Loop.
- **Meta-Spiel „Fake-Unix“:** Das Spiel spielt in einem simulierten Unix-System mit `ls`, `cd` und `cat` auf einem komplett virtuellen Dateisystem, also Shell-Ästhetik ohne echte Shell.
- Weitere Spiele als auswählbare Module im Hauptmenü.
→ Deshalb die Spiellogik von der SSH-/Session-Schicht trennen. Ein Spiel ist ein Bubble-Tea-Model, das über ein kleines Interface eingehängt wird.

## Vorgeschlagene Projektstruktur
```
cmd/server/          main.go, Config, Flags (--healthcheck)
internal/sshserver/  wish-Setup, Channel-/Request-Policy, Algorithmen, Limits
internal/ratelimit/  Token-Bucket pro IP, Connection-Counter, Input-Throttling
internal/sanitize/   Sanitizer + Tests + Fuzz-Tests
internal/identity/   Fingerprint → Spieler, Gast-Handling
internal/store/      DB-Zugriff, Migrationen, Prepared Statements
internal/game/       Interface für Spiele, Hauptmenü
internal/game/daily/ Daily Dungeon (Generator, Logik, View)
deploy/              Dockerfile, docker-compose.yml (runc + gVisor-Variante), seccomp.json
docs/                SECURITY.md (Threat Model), DEPLOY.md
```

## Konfiguration
Über Env-Variablen bzw. Flags: Listen-Adresse/Port, Pfad Host-Key, DB-Pfad/DSN, alle Limits (Verbindungen global/pro IP, Handshake-Rate, Timeouts, Input-Rate, max. Session-Dauer), Zeitzone für den Daily-Seed, Log-Level. Sichere Defaults verwenden.

## Tests / Abnahmekriterien
- Unit-Tests für Sanitizer (inkl. Fuzzing), Rate-Limiter, Dungeon-Generator (deterministisch: gleicher Seed → gleicher Dungeon) und Window-Size-Clamping.
- Integrationstests mit einem Go-SSH-Client gegen den laufenden Server. Diese Fälle müssen abgewiesen werden bzw. funktionieren:
  - `exec` → abgelehnt
  - `subsystem sftp` → abgelehnt
  - Port-Forwarding lokal und remote → abgelehnt
  - Agent-Forwarding → abgelehnt
  - `env` → abgelehnt
  - ohne PTY → freundliche Meldung + Disconnect
  - Password-Auth → nicht angeboten
  - Spielername mit `\x1b]52;c;...\x07` oder `\x1b[2J` → kommt sanitisiert in DB und Ausgabe an
  - `window-change` mit 65535×65535 → geklemmt, kein Crash, kein Speicheranstieg
  - Input-Flood → Session wird getrennt
  - zu viele Verbindungen von einer IP → abgewiesen
- Goroutine-Leak-Test nach Disconnect.
- `go vet`, `staticcheck` und `govulncheck` laufen sauber durch.
- Manuell testbar mit `ssh -p 2222 localhost` gegen den lokal laufenden Container.

## Vorgehen
1. Erst einen kurzen Plan und das Threat Model (`docs/SECURITY.md`) vorlegen und auf mein OK warten.
2. Dann in dieser Reihenfolge: SSH-Server mit gehärteter Policy + Limits + Logging → Sanitizer → Identity/Store → Hauptmenü-Gerüst → Daily Dungeon → Leaderboard → Grabsteine → Dockerfile/Compose/gVisor → Doku.
3. Nach jedem Schritt Tests laufen lassen. Keine Sicherheitsmassnahme „für später“ weglassen.
4. Abhängigkeiten minimal halten. Jede neue Dependency kurz begründen.

# Threat Model: RPG über SSH

Status: freigegeben, erste testbare Version umgesetzt (SSH-Server, Sanitizer, Identity/Store, Daily Dungeon, Rangliste, Grabsteine, Deploy-Dateien). Nicht umgesetzt/ungetestet: Docker-Build (auf der Entwicklungsmaschine nicht verfügbar). Zusätzlich umgesetzt: Post-Quantum-KEX (mlkem768x25519), Panic-Recovery pro Sitzung, höchstens eine Sitzung pro Schlüssel.

## 1. Schutzziele

1. Kein Angreifer erlangt Codeausführung, Dateizugriff oder Netzwerkzugriff auf dem Host (kein Shell-Escape).
2. Spielerinhalte können keine Terminals anderer Spieler manipulieren (Terminal-Injection).
3. Der Dienst bleibt unter Last und bei Scans verfügbar (DoS-Resistenz, begrenzte Ressourcen).
4. Spielstände und Identitäten (Key = Account) können nicht übernommen oder verfälscht werden.
5. Logs sind vertrauenswürdig (keine Log-Injection) und enthalten keine Geheimnisse.

## 2. Angreifer

| Angreifer | Fähigkeiten |
|---|---|
| Anonymer Scanner/Bot | Verbindet massenhaft, probiert Auth, `exec`, Forwarding |
| Böswilliger Spieler | Gültiger Login (Gast oder Key), sendet präparierte Namen/Grabsteine/Input |
| Ressourcen-Angreifer | Viele Verbindungen, Handshake-Flut, Slowloris, Input-Flood, riesige Fenstergrössen |
| Netzwerk-Angreifer (MITM) | Aktiv im Pfad, nutzt Host-Key-Wechsel oder schwache Algorithmen |
| Angreifer mit Code-Exec im Prozess | Hypothetisch, Schadensbegrenzung durch Container/gVisor |

Nicht im Scope: Kompromittierung des Hosts über andere Dienste, physischer Zugriff, Schwachstellen des Hosters.

## 3. Angriffsfläche und Gegenmassnahmen

### 3.1 SSH-Protokoll

| Bedrohung | Massnahme | Test |
|---|---|---|
| Shell/Befehlsausführung via `exec`, `subsystem`, `env` | Es existiert keine Shell und kein Exec-Pfad. Requests ausser `pty-req`, `window-change`, `shell` werden abgelehnt und geloggt | Integrationstest je Request |
| Port-Forwarding / Pivoting (`direct-tcpip`, `tcpip-forward`) | Nur Channel-Typ `session`. Global Requests werden abgelehnt. Kein Egress im Container | Integrationstest lokal/remote |
| Agent-/X11-Forwarding | `auth-agent-req@openssh.com`, `x11-req` abgelehnt | Integrationstest |
| Schwache Krypto / Downgrade | Algorithmen-Allowlist (siehe 3.1.1), kein `ssh-rsa`/SHA1, kein Passwort | Test: Client mit Legacy-Algorithmen scheitert |
| MITM durch Host-Key-Wechsel | ed25519 Host-Key persistent (0600, Volume/Secret), Fingerprint in Doku veröffentlichen | Test: Neustart behält Key |
| Banner-/Versions-Leak | Neutraler Server-Version-String | Test |
| Pre-Auth-DoS (Handshake-Kosten) | Token-Bucket pro IP vor dem Handshake, globales und per-IP-Connection-Limit, Handshake-Timeout 10 s, max. 6 Auth-Versuche | Integrationstest |
| Scanner und Wiederholungstäter | Strikes pro IP (IPv6 pro /64): fehlgeschlagener Handshake, `exec`/`subsystem`, fremde Channel-Typen, globale Requests, Rate-Limit-Verstoss, Request-Flut. 5 Strikes in 10 min führen zu einer Sperre von 15 min, dann 6 h, dann 24 h (Rückfall-Gedächtnis 24 h nach Ende der Sperre). Gesperrte IPs werden direkt nach `accept` ohne Banner getrennt. `env` und Agent-Forwarding zählen nicht (OpenSSH sendet sie von sich aus). Loopback und `DUNGEON_ALLOW_IPS` sind ausgenommen. Sperren leben im Speicher, die Tabelle bleibt begrenzt. Hinter NAT teilen sich Nutzer eine Sperre | Unit-Tests (Eskalation, Fenster, Ausnahmen, Tabellengrenze), Integrationstest (Scanner gesperrt, Spieler nie) |
| Slowloris / hängende Sessions | Handshake-, Idle- (10 min) und Maximaldauer-Timeout (2 h) | Test mit verkürzten Timeouts |

#### 3.1.1 Algorithmen

- KEX: `curve25519-sha256`, `curve25519-sha256@libssh.org`. `sntrup761x25519-sha512@openssh.com` wird von `x/crypto/ssh` nicht unterstützt. Falls gewünscht, wäre `mlkem768x25519-sha256` die Alternative, sofern die gepinnte Version es bietet (wird beim Bau geprüft, nicht vorab versprochen).
- Ciphers: `chacha20-poly1305@openssh.com`, `aes256-gcm@openssh.com`, `aes128-gcm@openssh.com`
- MACs: nur ETM bzw. AEAD
- Host-Key: ed25519. Client-Keys: ed25519, ecdsa, rsa-sha2-256/512

### 3.2 Authentifizierung und Identität

- Public-Key-Auth akzeptiert jeden syntaktisch gültigen Key. Es gibt nichts zu erraten, die Identität ist der SHA256-Fingerprint. Kein Passwort-Auth.
- Gäste via `keyboard-interactive` ohne Prompts. Gast-ID ist zufällig pro Session, nie persistiert, nie im Leaderboard.
- Risiko: Ein Angreifer kann beliebig viele Keys erzeugen (Sybil). Folge: Leaderboard-Spam und DB-Wachstum. Gegenmassnahmen: Rate-Limit pro IP auf neue Spieler-Anlagen, harte Obergrenze für Spielerzeilen pro Tag, Namensvalidierung. Restrisiko: akzeptiert, siehe Abschnitt 5.
- Ein Versuch pro Tag pro Key wird in der DB per `UNIQUE(player_id, day)` erzwungen, nicht nur im Spielcode (Race zwischen zwei parallelen Sessions desselben Keys).
- Parallele Sessions desselben Keys: eine aktive Session pro Fingerprint, die zweite wird abgelehnt.

### 3.3 Terminal-Injection (kritisch)

- Alle spielerbezogenen Strings (Name, Grabstein, Ergebnistext) laufen durch `internal/sanitize` beim Eingang (vor DB) und erneut beim Rendern (Defense in Depth, falls die DB manipuliert oder alt ist).
- Allowlist: nur druckbare Unicode-Zeichen (`unicode.IsPrint`, ohne Kategorie Cc, Cf, Co, Cs, Zl, Zp). Das entfernt C0, DEL, C1, Bidi-Controls, Zero-Width. NFC-Normalisierung vorab. Längenlimit nach Anzeigebreite (`uniseg`/`runewidth`), nicht nach Bytes.
- Wichtig: Entfernt wird das Steuerzeichen, nicht die ganze Sequenz. Aus `\x1b]52;c;AAAA\x07` wird der harmlose Text `]52;c;AAAA`. Das ist beabsichtigt und wird getestet.
- Kombinierende Zeichen (Zalgo): Anzahl aufeinanderfolgender Combining Marks begrenzen.
- Ausgabe entsteht ausschliesslich durch unser Rendering mit Lip Gloss. Rohe Spielerstrings gelangen nie ungefiltert in ein `Write`.
- Eingabe: Bubble Tea parst Tastatur. Der Namens-Input akzeptiert nur Runen, keine Escape-Sequenzen, und begrenzt die Länge. Bracketed Paste wird nicht ungefiltert übernommen.
- Terminal-Antworten (Clients können Sequenzen wie Cursorposition als Input senden): Parser muss mit beliebigem Input robust sein, Fuzz-Test auf dem Input-Pfad.

### 3.4 Ressourcen-Erschöpfung

| Vektor | Limit |
|---|---|
| Verbindungen | global 500, pro IP 5 |
| Neue Handshakes | Token-Bucket pro IP, Drop vor Handshake |
| Input-Flood | Ø 100 B/s, kleiner Burst, bei Dauerverletzung Disconnect |
| Fenstergrösse | clamp Breite 20–300, Höhe 10–100 |
| Speicher pro Session | feste Puffer, Ring-Buffer, keine unbegrenzten Slices/Maps pro Session |
| Per-IP-Tabelle | Einträge mit TTL und Obergrenze, sonst wächst die Tabelle bei IP-Rotation (insbesondere IPv6: Aggregation auf /64) |
| Goroutines | Context pro Session, `goleak`-Test |
| Container | Memory-, CPU-, pids-Limits |

Hinter einem Proxy/NAT sieht der Server nur die Proxy-IP. Wir binden direkt an die öffentliche IP, kein PROXY-Protocol, damit die Quell-IP nicht fälschbar ist.

### 3.5 Persistenz

- SQLite via `modernc.org/sqlite`, ausschliesslich Prepared Statements, keine String-Konkatenation in SQL.
- DB-Datei und Host-Key auf demselben Volume mit 0600, Verzeichnis 0700.
- Schreibzugriffe über eine einzige Writer-Goroutine bzw. kurze Transaktionen, damit ein Spieler den Store nicht blockieren kann. Timeouts auf Queries.
- Grabsteine: max. 60 Zeichen, sanitisiert, pro Run höchstens einer.
- Daily-Seed aus dem Datum plus einem serverseitigen Secret-Salt (`DUNGEON_SEED_SALT`, beschlossen, Pflichtwert ohne Default, nie loggen), sonst kann jeder den Dungeon vorausberechnen.

### 3.6 Laufzeitumgebung

- Statisches Binary (`CGO_ENABLED=0`), Endimage distroless/static oder scratch, UID 65532.
- Read-only Root-FS, nur Daten-Volume beschreibbar, `cap_drop: ALL`, `no-new-privileges`, Seccomp.
- Listen im Container auf 2222, Mapping 22 → 2222.
- Kein Egress (internes Netzwerk ohne Gateway). Selbst bei Prozess-Kompromittierung kein Reverse-Shell-Kanal.
- Optional gVisor (`runsc`) als zusätzliche Kernel-Isolation.
- Host-Admin-SSH auf anderem Port, nur via Tailscale/WireGuard, Public-Key-only.
- Kein Prometheus-Endpoint öffentlich, nur localhost/internes Netz.

### 3.7 Logging

- `slog` JSON: Zeit, IP, Fingerprint, Event. Alle Spielerstrings werden vor dem Loggen sanitisiert und mit `%q`-artiger Kodierung ausgegeben, Länge begrenzt.
- Log-Volumen selbst ist ein DoS-Vektor (Scanner-Flut). Gegenmassnahme: Rate-Limit für wiederholte gleiche Events pro IP, Logrotation im Compose.
- Keine Keys, Passwörter oder rohen Inputs im Log.

## 4. Vertrauensgrenzen

```
Internet ──► [TCP-Gate: Limits, Rate-Limit] ──► [x/crypto/ssh + wish: Handshake, Auth, Channel-Policy]
         ──► [Session: PTY-Clamp, Input-Throttle] ──► [Bubble Tea Spiel] ──► [Sanitizer] ──► [Store]
```

Jede Grenze behandelt die Eingabe von aussen als feindlich. Der Sanitizer sitzt an der Grenze zur DB und an der Grenze zum Renderer.

## 5. Bekannte Restrisiken

1. **Abhängigkeiten**: `wish` und dessen SSH-Fork (`charmbracelet/ssh`, basiert auf gliderlabs) liegen in unserem Pfad. Die Annahme „nur `x/crypto/ssh`“ gilt nur teilweise. Mitigation: Handler explizit überschreiben (nicht auf Defaults vertrauen), Versionen pinnen, `govulncheck` in CI.
2. **Sybil/Key-Spam**: Neue Keys sind gratis. Limitiert, aber nicht verhindert.
3. **Schwachstelle in `x/crypto/ssh` oder Go-Runtime** vor Auth: Mitigation nur durch Container/gVisor und fehlenden Egress.
4. **Leaderboard-Betrug** (Client ist vertrauenswürdig, da Spiellogik serverseitig läuft): geringes Risiko, da der Client nur Tasten sendet.
5. **Verlust des Private Keys = Verlust des Accounts**. Kein Recovery by Design.

## 6. Abnahme

Die Tests aus dem Auftrag (exec/sftp/Forwarding/Agent/env abgewiesen, ohne PTY → Meldung, kein Passwort, Injection-Namen sanitisiert, 65535×65535 geklemmt, Input-Flood trennt, IP-Limit, goleak) sind die Abnahmekriterien dieses Dokuments. Zusätzlich `go vet`, `staticcheck`, `govulncheck`.

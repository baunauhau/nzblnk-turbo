# FAQ – häufige Fragen

[English version](FAQ.en.md)

Die Konfigurationsdatei liegt unter Linux in `~/.config/nzblnk-turbo/nzblnk-turbo.conf`,
unter macOS in `~/Library/Application Support/nzblnk-turbo/nzblnk-turbo.conf`, unter
Windows in `%AppData%\nzblnk-turbo\nzblnk-turbo.conf`. Ein Texteditor genügt; Änderungen
gelten ab dem nächsten Link.

## Konfiguration: Beispiele

### Ein Server (Standard)

```ini
[sources]
order = "nzbindex, binsearch, directsearch"

[directsearch]
host = "news.example.com"
port = 563
ssl = true
username = "meinname"
password = "geheim"
connections = 20
```

Zuerst werden die Suchmaschinen gefragt, dann sucht das Programm selbst auf dem Server.
`connections` sollte nicht höher sein, als dein Tarif erlaubt (lieber ein paar weniger,
wenn nebenher SABnzbd lädt).

### Ein zweiter Server als Ausweichserver (z. B. ein Block-Account)

```ini
[sources]
order = "nzbindex, binsearch, directsearch, directsearch.block"

[directsearch]
host = "news.example.com"
username = "meinname"
password = "geheim"
connections = 20

[directsearch.block]
host = "news.anderer-anbieter.example"
username = "blockname"
password = "blockgeheim"
connections = 10
```

Der Block-Server wird nur gefragt, wenn vorher nichts Vollständiges gefunden wurde. Das
spart das Volumen des Block-Accounts: eine Suche liest nur Betreffzeilen, aber jede
Suche zählt.

### Drei Server

```ini
[sources]
order = "nzbindex, binsearch, directsearch, directsearch.eu, directsearch.block"

[directsearch]
host = "news.example.com"
username = "meinname"
password = "geheim"

[directsearch.eu]
host = "news-eu.example.org"
username = "zweitname"
password = "zweitgeheim"
connections = 30

[directsearch.block]
host = "block.example.net"
username = "blockname"
password = "blockgeheim"
connections = 8
hours = 24
```

### Nur die Direktsuche, ohne Suchmaschinen

```ini
[sources]
order = "directsearch, directsearch.block"
```

## Mehrere Server

**Wie lege ich einen weiteren Server an?** Eine neue Sektion `[directsearch.<name>]`.
Den Namen nach dem Punkt wählst du selbst (Buchstaben, Ziffern, `-` und `_`), zum Beispiel
`block`, `eu`, `backup`. Er erscheint in den Meldungen: „Searching Direct search (block) …“.
Beliebig viele Server sind möglich.

**Was muss in der Sektion stehen?** `host`, und meist `username` und `password`. Alles
andere übernimmt sie aus `[directsearch]`: `port`, `ssl`, `connections`, `hours`,
`forward_hours`, `date_cache`, `header_index`, `header_index_max_mb`. Was der Server anders
braucht, schreibst du in seine Sektion. Benutzername und Passwort werden bewusst *nicht*
übernommen: sie gehören zum jeweiligen Anbieter.

**In welcher Reihenfolge wird gesucht?** In der von `order` unter `[sources]`. Jeder
weitere Server muss dort stehen. So entscheidest du selbst, welcher Server zuerst gefragt
wird und welcher nur im Notfall. Fehlt `order` ganz, gilt: Suchmaschinen, `directsearch`,
dann die weiteren Server in der Reihenfolge der Datei.

**Mein zweiter Server wird nicht benutzt. Warum?**
- Er steht nicht in `order`. Dann zeigt das Programm beim Start: „[directsearch.block] is
  not in [sources] order: not used“.
- Ein Server davor hat den Post schon vollständig gefunden. Weitere Server werden nur
  gefragt, wenn noch nichts Vollständiges da ist.
- Ein Tippfehler im Namen: `order` nennt `directsearch.blok`, die Sektion heißt
  `[directsearch.block]`. Das Programm meldet dann „there is no section …“ und startet
  nicht.

**Wie teste ich einen weiteren Server?** Weil er normalerweise nur drankommt, wenn vorher
nichts Vollständiges gefunden wurde, lässt er sich allein ausprobieren:

```bash
nzblnk-turbo --sources directsearch.block --dry-run -s "<header>" -g alt.binaries.test -d 01.12.2026
```

`--sources` ersetzt die Reihenfolge für diesen einen Lauf, `--dry-run` sucht nur und
speichert bzw. schickt die NZB nicht. Fehlen dem Server Teile, steht das im Ergebnis
(z. B. „18/18 files, 5743/6130 segments“): Er hat den Post dann nicht vollständig.

**Werden die Server gleichzeitig abgefragt?** Nein, nacheinander. Jeder bekommt seine
eigenen Verbindungen (`connections`), sodass kein Tarif überschritten wird.

**Warum ist der zweite Server oft in Sekunden fertig?** Hat eine Quelle davor einen Teil
des Posts gefunden (ein anderer Server, oder NZBIndex bzw. Binsearch mit einer
unvollständigen NZB), weiß das Programm, wann die Dateien gepostet wurden. Der nächste
Server liest dann nur um diese Zeit herum (6 Stunden davor und danach) statt das ganze
Zeitfenster um das Datum des Links. Steht im Link kein Datum, wird es so ebenfalls
bekannt, und die Datumsabfrage entfällt. Findet auch das nichts Vollständiges, bietet das
Programm wie gewohnt an, das doppelt so große Fenster zu durchsuchen.

**Was wird am Ende gespeichert?** Die beste NZB aller Quellen: vollständig vor
unvollständig, dann die mit den wenigsten fehlenden Teilen. Die Teile verschiedener Server
werden (noch) nicht zu einer NZB zusammengefügt.

**Was passiert mit Datums-Cache und Header-Index?** Beide gelten pro Server (nach
`host`), denn die Artikelnummern sind bei jedem Anbieter anders. Zwei Accounts beim selben
Anbieter mit demselben `host` teilen sie sich, das ist richtig so.

**Der Server meldet zu viele Verbindungen.** Am Ende steht dann zum Beispiel: „The server
of [directsearch.block] allowed only 8 of the 10 configured connections“. Setze
`connections` in genau dieser Sektion auf die genannte Zahl.

## Debug-Log und Datenschutz

**Wie bekomme ich ein Debug-Log?** Starte mit `--debug`, oder setze `debug = true` unter
`[general]`. Der Pfad des Logs steht im Fenster. Mehr in [INSTALL.md](INSTALL.md#something-does-not-work).

**Stehen meine Zugangsdaten im Log?** Nein. Ersetzt durch `***` werden die Benutzernamen
und Passwörter aller Server, der API-Key und die Basic-Auth-Daten von SABnzbd, das
Entpack-Passwort des Links und ein eigener Titel des Links, auch in URL-kodierter, in
Anführungszeichen gesetzter oder HTML-Schreibweise. Header, Gruppen, Datum und Servername
bleiben, damit man mit dem Log einen Fehler nachvollziehen kann. Werte mit weniger als 3
Zeichen werden nicht ersetzt, weil sie sonst normalen Text zerstören würden.

## Suche

**Was bedeuten `hours` und `forward_hours`?** So viele Stunden vor bzw. nach dem Datum
des Links liest die Direktsuche (Standard je 72). Gesucht wird vom Datum nach außen, ein
Post nahe am Datum ist also schnell gefunden, auch bei einem großen Fenster.

**Der Link hat kein Datum.** Das Programm fragt 5 Sekunden lang nach einem Datum. Kommt
keins, sucht es die letzten 72 Stunden. Hat eine Quelle davor einen Teil des Posts
gefunden, wird dessen Datum genommen und nicht gefragt.

**Warnung „the link has 2 different headers (h=)“.** Der Link enthält mehrere Header.
Gesucht wird nur der erste. Siehe [links.md](links.md).

## Installation

**Wie werde ich nzblnk-turbo wieder los?** `nzblnk-turbo --uninstall` stellt den
früheren Handler wieder her (oder entfernt den eigenen Eintrag, wenn es keinen gab) und
löscht das Programm. `--unregister` macht dasselbe für den Handler, behält aber das
Programm. Konfiguration, Cache und Logs bleiben. Mehr in [INSTALL.md](INSTALL.md#uninstall).

# FAQ – häufige Fragen

[English version](FAQ.en.md)

- [Was macht nzblnk-turbo anders?](#was-macht-nzblnk-turbo-anders)
- [Einrichten](#einrichten)
- [Wie läuft eine Suche ab?](#wie-läuft-eine-suche-ab)
- [Meldungen und was sie bedeuten](#meldungen-und-was-sie-bedeuten)
- [Konfiguration: Beispiele](#konfiguration-beispiele)
- [Mehrere Server](#mehrere-server)
- [Debug-Log und Datenschutz](#debug-log-und-datenschutz)

## Was macht nzblnk-turbo anders?

Es findet wie nzb-monkey-go die NZB zu einem NZBLNK-Link, sucht auf dem Usenet-Server
aber viel gezielter:

- **Nur die Betreffzeilen, komprimiert.** nzb-monkey-go lädt für jeden Artikel im
  Zeitfenster die komplette Übersicht (Overview), nzblnk-turbo nur den Betreff: etwa
  170- bis 630-mal weniger Daten.
- **Vom Datum des Links nach außen** statt das Zeitfenster von vorn bis hinten.
- **Schluss, sobald der Post vollständig ist**, auch über mehrere Gruppen hinweg.
- **Große Fenster zuerst grob abtasten** („Schiffe versenken“): große Posts werden so
  früh getroffen.
- **Hängende Anfragen übernimmt eine andere Verbindung.**
- **Es merkt sich**, wo in einer Gruppe welcher Tag beginnt (Datums-Cache) und wo
  Postnamen schon gesehen wurden (Header-Index). Die nächste Suche in derselben Gruppe
  ist deshalb noch schneller.
- **Es prüft die NZB** auf Vollständigkeit und nimmt die beste aller Quellen, auf Wunsch
  von mehreren Servern.

Ergebnis: 8- bis 43-mal schneller als nzb-monkey-go, mit gefüllten Caches 29- bis 82-mal
(Messungen in der [README](../README.md#how-fast)).

Bewusst weggelassen: die Ziele Synology Download Station und „Programm ausführen“ (es
gibt Ordner, SABnzbd und NZBGet) und die Quelle NZBKing. Wer das braucht, nimmt den
[Fork von nzb-monkey-go](https://github.com/baunauhau/nzb-monkey-go) mit derselben
schnellen Suche.

## Einrichten

**Installieren.** Das Archiv bzw. Disk-Image für dein System von der
[Release-Seite](https://github.com/baunauhau/nzblnk-turbo/releases/latest) holen, dann:
- **Linux:** entpacken, `./nzblnk-turbo --install`.
- **Windows:** in einen Ordner deiner Wahl entpacken (z. B. `Dokumente\nzblnk-turbo`),
  dort `nzblnk-turbo.exe` doppelklicken. Warnt Windows vor einem unbekannten
  Herausgeber: „Weitere Informationen“, dann „Trotzdem ausführen“.
- **macOS:** Disk-Image öffnen und die App **vor dem ersten Start** nach „Programme“
  ziehen, dann dort öffnen. Beim ersten Mal blockiert macOS sie: Systemeinstellungen,
  Datenschutz & Sicherheit, „Dennoch öffnen“. Die Frage, ob die App Terminal steuern
  darf, mit Ja beantworten.

Einzelheiten: [INSTALL.md](INSTALL.md).

**Was passiert bei der Installation?** nzblnk-turbo wird das Programm für
`nzblnk:`-Links. Der bisherige Handler, etwa nzb-monkey-go, wird gemerkt. War
nzb-monkey-go eingerichtet, übernimmt nzblnk-turbo dessen Server, SABnzbd und Ordner;
sonst schreibt es eine Vorlage mit Kommentaren. Wo die Konfiguration liegt, steht am Ende
der Installation.

**Windows: Wohin legt es seine Dateien?** Wie nzb-monkey-go: in den Ordner, in den du es
entpackt hast, sonst nirgends. Die Konfiguration liegt neben dem Programm, die Caches in
`cache`, die Logs in `logs`; der Doppelklick registriert das Programm an dieser Stelle
für `nzblnk:`-Links. Außerhalb des Ordners gibt es nur den Link-Handler und die Einträge
im Startmenü und unter „Installierte Apps“ (alles nur für deinen Benutzer). Zum
Verschieben den Ordner verschieben und dort `nzblnk-turbo.exe` einmal doppelklicken.

**Wo liegt die Konfiguration?** Unter Linux in `~/.config/nzblnk-turbo/nzblnk-turbo.conf`,
unter macOS in `~/Library/Application Support/nzblnk-turbo/nzblnk-turbo.conf`, unter
Windows in `nzblnk-turbo.conf` neben dem Programm. Ein Texteditor genügt; Änderungen
gelten ab dem nächsten Link.

**Wie öffne ich Konfiguration und Logs?** Ohne die Ordner zu suchen:
- **Linux:** im Anwendungsmenü „nzblnk-turbo config“ und „nzblnk-turbo logs“ (legt
  `--install` an; „nzblnk-turbo uninstall“ steht auch dort).
- **macOS:** die App in „Programme“ öffnen (Doppelklick): ein kleines Menü bietet
  „Open config“, „Open logs“, „Set up again“ und „Uninstall“.
- **Windows:** im Startmenü, Ordner „nzblnk-turbo“: „nzblnk-turbo config“, „nzblnk-turbo
  logs“, „nzblnk-turbo uninstall“.
- **Überall:** `nzblnk-turbo --open-config` (schreibt vorher eine Konfiguration, wenn es
  keine gibt), `--open-logs`, und `--paths` zeigt, wo Programm, Konfiguration, Caches und
  Logs liegen und was nzblnk-Links öffnet.

**Was muss ich eintragen?** Mindestens:
- unter `[directsearch]` Server, Benutzername, Passwort und `connections`, nicht mehr,
  als dein Tarif erlaubt;
- unter `[general]` das Ziel: `target = folder` (die NZB in den Ordner aus
  `[folder] path`), `target = sabnzbd` (dann unter `[sabnzbd]` Host, Port und
  `api_key`) oder `target = nzbget` (dann unter `[nzbget]` Host, Port, `username` und
  `password`, siehe das [Beispiel](#nzbget-als-ziel)).

**Wie probiere ich es aus, ohne etwas herunterzuladen?** Einen Link im Browser mit
Rechtsklick kopieren und so starten:

```bash
nzblnk-turbo --dry-run "nzblnk:?t=...&h=...&g=...&d=..."
```

Das sucht wie beim Klick, speichert bzw. schickt die NZB aber nicht. Das Programm liegt
unter Linux in `~/.local/bin`, unter Windows in dem Ordner, in den du es entpackt hast,
unter macOS in `/Applications/nzblnk-turbo.app/Contents/Resources/`. Danach einen Link im
Browser anklicken; der Browser fragt einmal, ob er nzblnk-turbo öffnen darf.

**Welche Version läuft?** Die erste Zeile jeder Suche nennt sie, z. B. „nzblnk-turbo v1.1.2“.

**macOS: Links öffnen eine alte Version.** macOS merkt sich jede Kopie der App, die es
einmal gesehen hat: im Papierkorb, auf einem eingehängten Disk-Image, in Downloads.
Welche die Links bekommt, entscheidet macOS. Hilfe: alte Kopien löschen, den Papierkorb
leeren, Disk-Images auswerfen, dann die App in „Programme“ einmal öffnen. `--install`
und `--uninstall` sagen, wenn eine andere Kopie die Links bekommt.

**Wie bekomme ich eine neue Version?** Genauso installieren wie die erste.
Konfiguration, Caches und Logs bleiben. Unter Windows die neue `nzblnk-turbo.exe` in
deinem Ordner gegen die alte tauschen und doppelklicken; woanders entpackt übernimmt sie
die Konfiguration, beginnt aber mit leeren Caches.

**Wie werde ich nzblnk-turbo wieder los?** `nzblnk-turbo --uninstall` (unter Windows:
„nzblnk-turbo uninstall“ im Startmenü oder unter „Installierte Apps“) stellt den
früheren Handler wieder her (oder entfernt den eigenen Eintrag, wenn es keinen gab) und
löscht das Programm. Unter Windows entfernt es stattdessen die Einträge im Startmenü und
unter „Installierte Apps“; den Ordner löschst du selbst. `--unregister` macht dasselbe für den Handler, behält aber das
Programm. Konfiguration, Caches und Logs bleiben. Mehr in [INSTALL.md](INSTALL.md#uninstall).

## Wie läuft eine Suche ab?

1. **Link lesen:** Header (`h=`), Gruppen (`g=`), Datum (`d=`), Titel (`t=`) und Passwort
   (`p=`). Fehlt das Datum, fragt das Programm 5 Sekunden lang danach (`DD.MM.YYYY`,
   `YYYY-MM-DD`, `today`, `yesterday`, `3d`, `12h`). Ohne Eingabe sucht es die letzten
   72 Stunden.
2. **Die Quellen der Reihe nach** (`[sources] order`). NZBIndex und Binsearch antworten
   in unter einer Sekunde, wenn sie den Post kennen, Easynews (mit Zugang) in wenigen
   Sekunden. Ist eine NZB vollständig, ist die
   Suche fertig.
3. **Sonst die Direktsuche auf dem Server:**
   - Das Datum wird in eine Artikelnummer umgerechnet: einige Sekunden, mit Datums-Cache
     fast sofort.
   - Kennt der Header-Index den Postnamen, wird zuerst dort geschaut.
   - Die Gruppen werden nacheinander gelesen, die kleinste zuerst: Crossposts sind
     dieselben Artikel, und in der kleinsten Gruppe ist ein Post am schnellsten komplett.
   - Gelesen wird vom Datum nach außen; ein großes Fenster wird zuerst grob abgetastet.
   - Sind alle Teile aller Dateien gefunden, ist Schluss, auch für die übrigen Gruppen.
4. **Weitere Server**, falls eingerichtet, nur solange noch nichts Vollständiges da ist
   (siehe [Mehrere Server](#mehrere-server)).
5. **Fenster verdoppeln?** War im Zeitfenster nichts Vollständiges, fragt das Programm
   einmal, ob es ein doppelt so großes Fenster durchsuchen soll. Enter oder 5 Sekunden
   Warten heißt Ja, `n` heißt Nein. Gelesen werden dann nur die neuen Ränder.
6. **Prüfen und abliefern:** Es gewinnt die beste NZB, vollständig vor unvollständig,
   dann die mit den wenigsten fehlenden Teilen. Fehlt mehr, als `[check]` erlaubt
   (Standard: 1 % der Segmente oder 1 Datei), wird nichts abgeliefert. Sonst geht die NZB
   in den Ordner (Dateiname = Titel, mit `{{Passwort}}` dahinter, wenn
   `password_in_name = true`), an SABnzbd oder an NZBGet.

**Was bedeuten `hours` und `forward_hours`?** So viele Stunden vor bzw. nach dem Datum
des Links liest die Direktsuche (Standard je 72). Weil sie vom Datum nach außen liest,
ist ein Post nahe am Datum auch in einem großen Fenster schnell gefunden. Ein größeres
Fenster kostet nur dann Zeit, wenn der Post fehlt oder das Datum im Link falsch ist.

**Warum dauert eine Suche manchmal viel länger, obwohl das Datum stimmt?** Meist, weil
die grobe Stichprobe den Post verfehlt hat. In einem großen Fenster liest das Programm
zuerst ein paar Zeilen an Punkten, die über das ganze Fenster verteilt sind
(„Schiffe versenken“). Die Punkte liegen etwa 5 Minuten Datenverkehr der Gruppe
auseinander: Ein Post, dessen Upload länger gedauert hat, wird in der ersten Runde
getroffen, egal wo er liegt.

- **Wann die Stichprobe danebengeht:** Ein schneller hochgeladener Post (mehrere GB in
  ein, zwei Minuten) ist schmaler als der Abstand der Punkte und kann durchrutschen. Sehr
  kleine Posts (wenige Dateien) treffen Stichproben fast nie. Dann folgt ein feineres
  Raster, und die ganze Zeit liest das Programm vom Datum aus nach außen: Der Post wird
  gefunden und ist am Ende vollständig, nur später.
- **Was es verschlimmert:** ein Link nur mit Tag, ohne Uhrzeit (gelesen wird ab der
  Tagesmitte, ein Post am Abend liegt Stunden entfernt, in einer vollen Gruppe Millionen
  Artikel), eine volle Gruppe und wenige Verbindungen.
- **Wann alles gelesen wird:** nur, wenn der Post gar nicht im Fenster liegt oder nicht
  vollständig ist (falsches Datum, Teile gelöscht). Dann liest das Programm das ganze
  Fenster und bietet an, es zu verdoppeln.

Beispiel: ein Post mit 8.790 Teilen, in 89 Sekunden hochgeladen, Link nur mit Tag,
abends gepostet, 27,7 Millionen Artikel im Fenster. Das grobe Raster hat ihn verfehlt,
das feinere nach 74 Sekunden getroffen, die Suche dauerte mit 25 Verbindungen 91 s. Ein
zweites Mal gesucht: 5 s, denn dann weiß der Header-Index, wo der Post liegt.

**Wie lange bleibt das Fenster offen?** Nach Erfolg `success_wait` Sekunden (Standard 3),
nach einem Fehler `error_wait` (Standard 10), beides unter `[general]`.

**Was zeigt die Live-Anzeige?** Im Terminal zeigt das Programm oben, was gerade läuft,
und darunter die Meldungen wie bisher. Am Ende bleiben das letzte Bild und alle Meldungen
stehen.

- **Quellen:** `✓` gefunden, `▸` läuft, `✗` nichts gefunden, mit Ergebnis und Dauer.
  Bei der Direktsuche stehen die Verbindungen in Benutzung und Artikel pro Sekunde.
- **Datumssuche** (`Dates`), eine Linie pro Gruppe: `○` ist eine Abfrage unterwegs, ein
  fettes gelbes `┃` eine der Grenzen, zwischen denen das Datum liegt, ein graues `│`
  eine Abfrage, die zu weit weg war. Darunter ist der Bereich zwischen den Grenzen
  vergrößert, links und rechts mit dem Datum der Grenze und dem Abstand zum gesuchten.
- **Suche** (`Search`): das ganze Fenster über die volle Breite. `╷` ist eine
  Stichprobe, `━` gelesen, `·` noch nicht gelesen, grünes `█` ein Teil des Posts, grünes
  `▌` eine Stichprobe, die den Post getroffen hat. `▲` zeigt, wo das Lesen beginnt.
- **Post:** ein Kästchen je Datei: grünes `■` vollständig, gelbes `◧` teilweise, `□`
  noch nicht gefunden. Die Kästchen zeigen die Dateien des Posts, nicht ihre Lage in der
  Gruppe.

Ohne Live-Anzeige (nur die Meldungen, Zeile für Zeile): `--plain`. Sie fehlt auch, wenn
die Ausgabe nicht in ein Terminal geht, und unter Windows außerhalb von Windows Terminal.

## Meldungen und was sie bedeuten

| Meldung | Bedeutung | Was tun? |
|---|---|---|
| `NZBIndex: nothing found` | Die Suchmaschine kennt den Post nicht. Ganz normal. | Nichts, die Direktsuche übernimmt. |
| `No date in the link. Approximate posting date? …` | Der Link hat kein `d=`. | Datum eingeben oder 5 Sekunden warten. |
| `No date: searching back from now` | Kein Datum eingegeben: es werden die letzten 72 Stunden gelesen. | Bei einem älteren Post: neu starten und ein Datum eingeben. |
| `Header index: post confirmed in … inside the time window` | Der Postname war schon bekannt, die Stelle stimmt. Sehr schnell. | – |
| `Header index: post confirmed in … outside the time window` | Der Post liegt außerhalb des Fensters um das Link-Datum: das Datum im Link stimmt vermutlich nicht. Gesucht wird an der bekannten Stelle. | – |
| `Header index: the post is not at the remembered position … searching normally` | Die Erinnerung passt nicht mehr, etwa weil der Post entfernt wurde. | – |
| `Search order: … next (… articles)` | Welche Gruppe als nächste gelesen wird und wie groß ihr Fenster ist. | – |
| `Searching alt.binaries.x: articles A to B (N), starting at C` | Das Fenster dieser Gruppe in Artikelnummern; C entspricht dem Datum des Links. | – |
| `Complete post found in …: skipping the remaining groups` | Fertig, die übrigen Gruppen werden nicht mehr gelesen. | – |
| `Post found incomplete earlier: searching … only from … to …` | Eine Gruppe davor hatte Teile des Posts; die nächste wird nur um deren Zeit gelesen. | – |
| `Direct search: 18/18 files, 5743/6130 segments (6.31 % missing)` | Gefunden, aber auf diesem Server fehlen Teile. | Einen weiteren Server einrichten, oder das Fenster vergrößern lassen. |
| `No complete post in the time window. Search again with a twice as wide window?` | Im Fenster war nichts Vollständiges. | Enter oder warten = Ja, `n` = Nein. |
| `… were read before: only the rest` | Beim Vergrößern wird nur Neues gelesen. | – |
| `Reading only around the files found before` | Ein weiterer Server liest nur um die schon gefundenen Dateien herum. | – |
| `The NZB is probably incomplete` | Es fehlen Teile, aber weniger, als `[check]` erlaubt; Par2 repariert das meist. | – |
| `only incomplete NZBs found: best from … with x/y files` | Es fehlt mehr, als `[check]` erlaubt: es wird nichts abgeliefert. | Einen weiteren Server versuchen, oder die Grenzen in `[check]` lockern. |
| `no NZB found` | Keine Quelle hat etwas gefunden. | Header, Gruppen und Datum im Link prüfen; sonst das Debug-Log schicken. |
| `The server of [directsearch] allowed only 8 of the 10 configured connections` | Der Server hat Verbindungen abgelehnt. | Läuft nebenher SABnzbd, ist das normal; sonst `connections` auf die genannte Zahl setzen. |
| `nntp: authentication failed` | Benutzername oder Passwort stimmt nicht. | `[directsearch]` prüfen. |
| `NZBGet: 401 Unauthorized: check username and password in [nzbget]` | NZBGet hat die Anmeldung abgelehnt. | `username` und `password` unter `[nzbget]` prüfen (NZBGet, Settings, Security). |
| `Easynews: 401 Unauthorized: check username and password in [easynews]` | Easynews hat die Anmeldung abgelehnt. | Die Anmeldung der Easynews-Websuche unter `[easynews]` eintragen. |
| `unknown group …` / `nntp: no such group` | Auf dem Server gibt es diese Gruppe nicht: Tippfehler im Link, oder der Anbieter führt sie nicht. | – |
| `the link names no groups` | Die Direktsuche braucht `g=` im Link. | – |
| `the link has 2 different headers (h=)` | Der Link enthält mehrere Header; gesucht wird der erste. | Siehe [links.md](links.md). |
| `[directsearch.x] is not in [sources] order: not used` | Ein weiterer Server ist eingetragen, steht aber nicht in `order`. | In `[sources] order` aufnehmen. |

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

### Easynews als Quelle

```ini
[sources]
order = "nzbindex, binsearch, easynews, directsearch"

[easynews]
username = "name"
password = "geheim"
```

Easynews durchsucht seinen eigenen Index und baut die NZB selbst; dafür braucht es den
Zugang der Easynews-Websuche (manche Usenet-Anbieter geben ihn zum Tarif dazu). Findet es
mehrere Posts, nimmt das Programm einen aus den Gruppen des Links, vollständige vor
unvollständigen, dann den zeitlich nächsten am Datum des Links (ohne Datum den neuesten,
mit `oldest_result = true` den ältesten). Fehlen Easynews Dateien des Posts, sucht das
Programm bei der nächsten Quelle weiter. `subject_search_only = true` sucht nur im
Betreff statt in den Stichworten. Aus nzb-monkey-go übernommen: `[EASYNEWS]`. Testergebnisse
und was das Programm bei Easynews anders macht als nzb-monkey-go:
[docs/easynews.md](easynews.md) (englisch).

### Kategorien

```ini
[categories]
TV = "s\d{1,2}e\d{1,3}|\bs\d{2}\b|season|staffel"
Movies = "\b(19|20)\d{2}\b.*\b(480p|720p|1080p|2160p|uhd|bluray|web-?dl|webrip|dvdrip|remux)\b"
Music = "\b(flac|mp3|aac|320kbps|discography|diskografie|album|vinyl)\b"
Books = "\b(epub|mobi|azw3|ebook|audiobook|hörbuch|hoerbuch)\b"
Software = "\b(x64|x86|win(dows)?|macos|linux|iso|portable)\b"
```

Eine neue Konfiguration enthält genau diese Vorschläge, auskommentiert (`#` davor): `#`
entfernen und die Namen so schreiben, wie SABnzbd bzw. NZBGet sie schreiben. Wer von einer
älteren Version kommt, kopiert sie von hier. Serien stehen vor Filmen, weil beide `1080p`
und Ähnliches tragen.

Die Kategorie geht mit der NZB an SABnzbd oder NZBGet (dort entscheidet sie über Ordner
und Nachbearbeitung); das Ordner-Ziel legt die NZB mit `category_folder = true` unter
`[folder]` in einen Unterordner dieses Namens. Die Muster sind reguläre Ausdrücke, geprüft
gegen den Titel des Links, Groß- und Kleinschreibung egal; das erste passende gewinnt, der
Name wird so geschrieben, wie das Ziel ihn kennt. Passt keins, gilt `category` aus
`[sabnzbd]` bzw. `[nzbget]`. Für einen einzelnen Aufruf: `--category Movies`. Das Fenster
nennt die gewählte Kategorie und warum.

**Kategorie von Hand wählen:** mit `choose_category = true` unter `[general]` zeigt das
Fenster bei jedem Link die Kategorien, die in SABnzbd bzw. NZBGet angelegt sind (beim
Ordner-Ziel: seine Unterordner und die Namen aus `[categories]`). Die Kategorie aus
`[categories]` ist vorgewählt (`<-`). Man tippt die Nummer oder den Namen, `0` heißt keine
(dann gilt die Kategorie des Ziels). Enter oder keine Eingabe innerhalb von
`choose_category_seconds` (Standard 20, `0` = ohne Zeitlimit) nimmt die vorgewählte, die
Suche hängt also nie. `--category` überspringt die Frage. Ist das Ziel nicht erreichbar,
meldet das Programm das und nimmt die automatische Kategorie.

Aus nzb-monkey-go übernommen: `[CATEGORIZER]` und `categorize = auto` bzw. `manual`
(`manual` wird zu `choose_category = true`, ohne Zeitlimit wie dort).

### NZBGet als Ziel

```ini
[general]
target = nzbget

[nzbget]
host = "localhost"
port = 6789
# ein Benutzer, der nur hinzufügen darf: AddUsername / AddPassword in NZBGet (Settings, Security)
username = "adder"
password = "dein-add-passwort"
category = ""
add_paused = false
# -100 sehr niedrig, -50 niedrig, 0 normal, 50 hoch, 100 sehr hoch, 900 erzwingen
priority = 0

[directsearch]
host = "news.example.com"
username = "du"
password = "geheim"
connections = 20
```

Das Entpack-Passwort des Links bekommt NZBGet mit, wie SABnzbd. Dieselbe NZB zweimal,
während die erste noch wartet: NZBGet behält nur die erste.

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
und Passwörter aller Server, der API-Key und die Basic-Auth-Daten von SABnzbd, Benutzer und Passwort von NZBGet und Easynews, das
Entpack-Passwort des Links und ein eigener Titel des Links, auch in URL-kodierter, in
Anführungszeichen gesetzter oder HTML-Schreibweise. Header, Gruppen, Datum und Servername
bleiben, damit man mit dem Log einen Fehler nachvollziehen kann. Werte mit weniger als 3
Zeichen werden nicht ersetzt, weil sie sonst normalen Text zerstören würden.

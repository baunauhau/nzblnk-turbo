# FAQ – häufige Fragen

[English version](FAQ.en.md)

- [Was macht nzblnk-turbo anders?](#was-macht-nzblnk-turbo-anders)
- [Einrichten](#einrichten)
- [Wie läuft eine Suche ab?](#wie-läuft-eine-suche-ab)
- [Meldungen und was sie bedeuten](#meldungen-und-was-sie-bedeuten)
- [Konfiguration: Beispiele](#konfiguration-beispiele)
- [Alle Einstellungen](#alle-einstellungen)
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
  und wann Postnamen schon gesehen wurden (lokaler Index). Die nächste Suche in derselben Gruppe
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
  `--install` an; „nzblnk-turbo open GUI“, „nzblnk-turbo update“ und „nzblnk-turbo
  uninstall“ stehen auch dort).
- **macOS:** die App in „Programme“ öffnen (Doppelklick): ein kleines Menü bietet
  „Open GUI“, „Open config“, „Open logs“, „Check for updates“, „Set up again“ und
  „Uninstall“.
- **Windows:** im Startmenü, Ordner „nzblnk-turbo“: „nzblnk-turbo config“, „nzblnk-turbo
  logs“, „nzblnk-turbo open GUI“, „nzblnk-turbo update“, „nzblnk-turbo uninstall“.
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

**Viele Links auf einmal?** In eine Textdatei schreiben, als reine Liste oder als
kopierten Forenbeitrag (BBCode oder HTML stören nicht), und die Datei statt eines Links
angeben:

```bash
nzblnk-turbo links.txt
nzblnk-turbo --file links.list     # eine Datei mit anderer Endung
```

Jeder nzblnk-Link der Datei wird nacheinander gesucht, jeder einmal, mit den übrigen
Optionen der Kommandozeile (z. B. `--dry-run`). Schlägt ein Link fehl, geht es mit dem
nächsten weiter; am Ende steht, wie viele gefunden wurden. Unter Windows kannst du die
.txt-Datei auch auf nzblnk-turbo.exe oder eine Verknüpfung dazu ziehen. Unter macOS geht
es im Terminal; eine Datei auf die App ziehen geht noch nicht.

**macOS: Links öffnen eine alte Version.** macOS merkt sich jede Kopie der App, die es
einmal gesehen hat: im Papierkorb, auf einem eingehängten Disk-Image, in Downloads.
Welche die Links bekommt, entscheidet macOS. Hilfe: alte Kopien löschen, den Papierkorb
leeren, Disk-Images auswerfen, dann die App in „Programme“ einmal öffnen. `--install`
und `--uninstall` sagen, wenn eine andere Kopie die Links bekommt.

**macOS: Eine andere App öffnet nzblnk-Links.** Behandelt ein anderes Programm (ein
Downloader, ein eigener Build) ebenfalls nzblnk-Links, nennt die Einrichtung („Set up
again“ im Menü der App) es und fragt, ob nzblnk-turbo sie stattdessen öffnen soll; die
andere App bleibt installiert.

**Wie bekomme ich eine neue Version?** Unter Linux und Windows mit dem Menüeintrag
„nzblnk-turbo update“ (oder `nzblnk-turbo --update`): Er fragt GitHub nach dem neuesten
Release, lädt das Archiv für dein System, prüft es gegen `SHA256SUMS` und ersetzt das
Programm an seinem Platz. Ein laufender Index behält die alte Version bis zum nächsten
Start. Auf dem Mac (ab 1.14.0): die App doppelklicken, „Check for updates“; sie lädt die
neue App, prüft sie gegen `SHA256SUMS` und ihre Signatur und tauscht sie in „Programme“
aus. Darf der Ordner nicht beschrieben werden (kein Admin), öffnet sich die Release-Seite.
Ältere Versionen öffnen auf dem Mac nur die Release-Seite. Oder von Hand: genauso installieren
wie die erste. Konfiguration, Caches und Logs bleiben. Unter Windows die neue `nzblnk-turbo.exe` in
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
   (`p=`). Fehlt das Datum, fragt das Programm 60 Sekunden lang danach
   (`date_prompt_seconds`; die erste Taste hält die Uhr an): `DD.MM.YYYY`, `YYYY-MM-DD`,
   `today`, `yesterday`, `3d`, `12h`. Ein unlesbares Datum wird erneut erfragt, das
   übernommene angezeigt. Ohne Eingabe sucht es die letzten 72 Stunden.
2. **Die Quellen der Reihe nach** (`[sources] order`). NZBIndex und Binsearch antworten
   in unter einer Sekunde, wenn sie den Post kennen, NZBKing und Easynews (mit Zugang) in wenigen
   Sekunden. Ist eine NZB vollständig, ist die
   Suche fertig.
3. **Sonst die Direktsuche auf dem Server:**
   - Das Datum wird in eine Artikelnummer umgerechnet: einige Sekunden, mit Datums-Cache
     fast sofort.
   - Kennt der lokale Index den Postnamen, werden zuerst die Stunden um diese Zeit gelesen.
   - Die Gruppen werden nacheinander gelesen, die kleinste zuerst: Crossposts sind
     dieselben Artikel, und in der kleinsten Gruppe ist ein Post am schnellsten komplett.
   - Gelesen wird vom Datum nach außen; ein großes Fenster wird zuerst grob abgetastet.
     Hat der Link nur einen Tag als Datum, liest die Suche gleichzeitig ab 16 Uhr und ab
     6 Uhr dieses Tages nach außen und bis 4 Stunden nach dem Tag (Posts kommen vor dem
     Forenbeitrag, meist nachmittags und abends, manche früh morgens).
   - Sind alle Teile aller Dateien gefunden, ist Schluss, auch für die übrigen Gruppen.
4. **Weitere Server**, falls eingerichtet, nur solange noch nichts Vollständiges da ist
   (siehe [Mehrere Server](#mehrere-server)).
5. **Fenster verdoppeln:** Wurde im Zeitfenster nichts gefunden, sucht das Programm ohne
   Rückfrage ein doppelt so großes Fenster ab (nur die neuen Ränder). Ist auch dort nichts,
   fragt es, ob es ein viermal so großes absuchen soll: Enter heißt Ja, `n` oder 10 Sekunden
   Warten heißt Nein. Ein unvollständig gefundener Post wird nicht breiter gesucht; seine
   übrigen Gruppen werden nur eine Stunde vor und nach ihm gelesen.
6. **Prüfen und abliefern:** Es gewinnt die beste NZB, vollständig vor unvollständig,
   dann die mit den wenigsten fehlenden Teilen. Haben mehrere Quellen je einen Teil
   desselben Posts gefunden, setzt das Programm sie zu einer NZB zusammen (siehe
   [Teile zusammensetzen](#teile-zusammensetzen)); ist sie damit vollständig, ist Schluss. Fehlt mehr, als `[check]` erlaubt
   (Standard: 1 % der Segmente oder 1 Datei), wird nichts abgeliefert. Sonst geht die NZB
   in den Ordner (Dateiname = Titel, mit `{{Passwort}}` dahinter, wenn
   `password_in_name = true`), an SABnzbd oder an NZBGet.

**Was bedeuten `hours` und `forward_hours`?** So viele Stunden vor bzw. nach dem Datum
des Links liest die Direktsuche (Standard 30 und 12; bei einem Link mit nur einem Tag liest
sie höchstens 4 Stunden über den Tag hinaus). Weil sie vom Datum nach außen liest,
ist ein Post nahe am Datum auch in einem großen Fenster schnell gefunden. Ein größeres
Fenster kostet nur dann Zeit, wenn der Post fehlt oder das Datum im Link falsch ist.
Gemessen an 59 Links mit einem Tag als Datum: kein Post lag nach dem Tag (der Forenbeitrag
kommt nach dem Upload), 9 lagen am Vortag, einer davon 25,5 Stunden davor.

**Warum dauert eine Suche manchmal viel länger, obwohl das Datum stimmt?** Meist, weil
die grobe Stichprobe den Post verfehlt hat. In einem großen Fenster liest das Programm
zuerst ein paar Zeilen an Punkten, die über das ganze Fenster verteilt sind
(„Schiffe versenken“). Die Punkte liegen etwa 2,5 Minuten Datenverkehr der Gruppe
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
zweites Mal gesucht: 5 s, denn dann weiß der lokale Index, wann der Post kam.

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
| `No date in the link. Approximate posting date? …` | Der Link hat kein `d=`. | Datum eingeben oder warten (`date_prompt_seconds`, 60). |
| `No date: searching back from now` | Kein Datum eingegeben: es werden die letzten 72 Stunden gelesen. | Bei einem älteren Post: neu starten und ein Datum eingeben. |
| `Local index: seen … in …` | Der Postname wurde schon gesehen (von einer früheren Suche): die Direktsuche liest zuerst die Stunden um diese Zeit. Bei mehreren Posts unter dem Namen den nächsten am Link-Datum. | – |
| `Local index: … none near the link's date` | Der Name ist bekannt, aber von anderen Tagen (ein Repost): gesucht wird im Fenster des Links. | – |
| `Not where the local index saw it: reading …` | Der Post war nicht zur bekannten Zeit da: das normale Fenster des Links wird zusätzlich gelesen, ohne das schon Gelesene. | – |
| `Search order: … next (… articles)` | Welche Gruppe als nächste gelesen wird und wie groß ihr Fenster ist. | – |
| `Searching alt.binaries.x: articles A to B (N), starting at C` | Das Fenster dieser Gruppe in Artikelnummern; C entspricht dem Datum des Links. | – |
| `Complete post found in …: skipping the remaining groups` | Fertig, die übrigen Gruppen werden nicht mehr gelesen. | – |
| `Post found incomplete earlier: searching … only from … to …` | Eine Gruppe davor hatte Teile des Posts; die nächste wird nur um deren Zeit gelesen. | – |
| `Direct search: 18/18 files, 5743/6130 segments (6.31 % missing)` | Gefunden, aber auf diesem Server fehlen Teile. | Einen weiteren Server einrichten, oder das Fenster vergrößern lassen. |
| `Nothing found in the time window: searching one twice as wide` | Im Fenster wurde nichts gefunden; es wird ohne Rückfrage ein doppelt so breites gesucht. Ein unvollständig gefundener Post wird nicht breiter gesucht (seine anderen Gruppen werden nur ±1 h um ihn gelesen). | – |
| `Still nothing found. Search a window 4 times as wide?` | Auch im doppelt so breiten Fenster nichts. | Enter = Ja, `n` oder 10 s warten = Nein (dann Datum, Gruppen und Header des Links prüfen). |
| `… were read before: only the rest` | Beim Vergrößern wird nur Neues gelesen. | – |
| `Reading only around the files found before` | Ein weiterer Server liest nur um die schon gefundenen Dateien herum. | – |
| `The NZB is probably incomplete` | Es fehlen Teile, aber weniger, als `[check]` erlaubt; Par2 repariert das meist. | – |
| `only incomplete NZBs found: best from … with x/y files` | Es fehlt mehr, als `[check]` erlaubt: es wird nichts abgeliefert. | Einen weiteren Server versuchen, oder die Grenzen in `[check]` lockern. |
| `no NZB found` | Keine Quelle hat etwas gefunden. | Header, Gruppen und Datum im Link prüfen; sonst das Debug-Log schicken. |
| `The server of [directsearch] allowed only 8 of the 10 configured connections` | Der Server hat Verbindungen abgelehnt. Lädt nebenher ein Programm, das nzblnk-turbo nicht kennt, ist das normal; sonst `connections` auf die genannte Zahl setzen. SABnzbd und NZBGet pausiert es selbst, wenn es sie kennt ([mehr](#sabnzbd-oder-nzbget-lädt-nebenher-vom-selben-anbieter)). |
| `nntp: authentication failed` | Benutzername oder Passwort stimmt nicht. | `[directsearch]` prüfen. |
| `NZBGet: 401 Unauthorized: check username and password in [nzbget]` | NZBGet hat die Anmeldung abgelehnt. | `username` und `password` unter `[nzbget]` prüfen (NZBGet, Settings, Security). |
| `NZBKing refused the sign-in: check username and password in [nzbking]` | NZBKing hat die Anmeldung abgelehnt. | Den (kostenlosen) NZBKing-Account unter `[nzbking]` eintragen. |
| `Easynews: 401 Unauthorized: check username and password in [easynews]` | Easynews hat die Anmeldung abgelehnt. | Die Anmeldung der Easynews-Websuche unter `[easynews]` eintragen. |
| `unknown group …` / `nntp: no such group` | Auf dem Server gibt es diese Gruppe nicht: Tippfehler im Link, oder der Anbieter führt sie nicht. | – |
| `the link names no groups` | Die Direktsuche braucht `g=` im Link, oder einen Index, der den Header kennt: dann sucht sie in dessen Gruppen. | – |
| `the link has 2 different headers (h=)` | Der Link enthält mehrere Header; gesucht wird der erste. | Siehe [links.md](links.md). |
| `[directsearch.x] is not in [sources] order: not used` | Ein weiterer Server ist eingetragen, steht aber nicht in `order`. | In `[sources] order` aufnehmen. |

## Konfiguration: Beispiele

**Welches Beispiel passt?** Die Beispiele zeigen nur die Zeilen, auf die es ankommt; alles
andere bleibt, wie es in deiner Konfiguration steht. Eine Sektion wie `[sabnzbd]` gibt es
nur einmal: Zeilen aus einem Beispiel kommen in die vorhandene Sektion.

| Ich möchte … | Beispiel |
|---|---|
| einfach anfangen, ein Usenet-Server | [Ein Server](#ein-server-standard) |
| die NZB an SABnzbd auf diesem Rechner schicken | [SABnzbd auf demselben Rechner](#sabnzbd-auf-demselben-rechner) |
| SABnzbd auf dem NAS, mit HTTPS oder hinter einem Reverse-Proxy | [SABnzbd auf dem NAS](#sabnzbd-auf-dem-nas-oder-hinter-einem-reverse-proxy) |
| die NZB an NZBGet schicken | [NZBGet als Ziel](#nzbget-als-ziel) |
| die NZB in einen Ordner legen, den SABnzbd/NZBGet überwacht | [Überwachungsordner](#ordner-als-überwachungsordner) |
| Kategorien automatisch nach dem Titel | [Kategorien](#kategorien) |
| die Kategorie bei jedem Link selbst wählen | [Kategorie von Hand](#kategorie-bei-jedem-link-von-hand-wählen) |
| einen Block-Account oder zweiten Anbieter dazunehmen | [Ein zweiter Server](#ein-zweiter-server-als-ausweichserver-z-b-ein-block-account), [Drei Server](#drei-server) |
| NZBKing nutzen | [NZBKing als Quelle](#nzbking-als-quelle) |
| Easynews nutzen | [Easynews als Quelle](#easynews-als-quelle) |
| wenige Verbindungen oder eine langsame Leitung | [Kleiner Tarif](#kleiner-tarif-oder-langsame-leitung) |
| oft alte Posts oder Links ohne Datum | [Alte Posts](#alte-posts-und-links-ohne-datum) |
| strenger oder großzügiger prüfen, was „vollständig“ ist | [Prüfung](#strengere-oder-großzügigere-prüfung) |
| Teile aus mehreren Quellen zusammensetzen oder nicht | [Teile zusammensetzen](#teile-zusammensetzen) |
| Plattenplatz der Caches begrenzen | [Caches](#caches-begrenzen-oder-abschalten) |
| das Fenster länger offen, immer ein Debug-Log | [Fenster und Log](#fenster-länger-offen-immer-ein-debug-log) |

Alle Einstellungen mit Standardwerten: [Alle Einstellungen](#alle-einstellungen).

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
wenn nebenher ein anderes Programm lädt; SABnzbd und NZBGet pausiert es selbst, siehe
[unten](#sabnzbd-oder-nzbget-lädt-nebenher-vom-selben-anbieter)).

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

### NZBKing als Quelle

```ini
[sources]
order = "nzbindex, binsearch, nzbking, directsearch"

[nzbking]
username = "name"
password = "geheim"
```

NZBKing (nzbking.com) durchsucht seinen eigenen Index über viele Jahre. Suchen kann jeder,
die NZBs gibt es nur mit einem kostenlosen Account: auf der Seite registrieren und hier
eintragen. Das Programm meldet sich nur an, wenn es einen Post herunterladen will. Findet
es mehrere Posts unter dem Header, nimmt es einen aus den Gruppen des Links, vollständige
vor unvollständigen, dann den nächsten am Datum des Links (ohne Datum den neuesten). Es
liest höchstens 8 Ergebnisseiten zu 25 Posts. Kennt NZBKing einen Post nur teilweise,
ergänzen ihn die folgenden Quellen, wie bei den anderen.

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

### SABnzbd auf demselben Rechner

```ini
[general]
target = sabnzbd

[sabnzbd]
host = "localhost"
port = 8080
api_key = "0123456789abcdef0123456789abcdef"
category = ""
add_paused = false
```

Den API-Key findest du in SABnzbd unter Config, General, Security („API Key“). `category`
leer lassen heißt: SABnzbd nimmt seine Standard-Kategorie, sofern `[categories]` nichts
anderes wählt. Mit `add_paused = true` landet die NZB pausiert in der Warteschlange. Das
Entpack-Passwort des Links geht automatisch mit.

### SABnzbd auf dem NAS oder hinter einem Reverse-Proxy

```ini
[general]
target = sabnzbd

[sabnzbd]
host = "nas.fritz.box"
port = 9090
ssl = true
# eigenes (selbst signiertes) Zertifikat des NAS
skip_check = true
api_key = "0123456789abcdef0123456789abcdef"
# erreichbar unter https://nas.fritz.box:9090/sabnzbd/
basepath = "sabnzbd"
# nur wenn der Proxy zusätzlich nach Benutzer und Passwort fragt
basicauth_username = "proxyuser"
basicauth_password = "proxypass"
```

`ssl = true`, wenn die Adresse mit `https://` beginnt. `skip_check = true` nur bei einem
selbst signierten Zertifikat im eigenen Netz. `basepath` ist der Teil der Adresse nach dem
Port, ohne Schrägstriche. Die Meldung „connection refused“ heißt meist: falscher Port, oder
SABnzbd lässt nur Zugriffe vom selben Rechner zu (in SABnzbd: Config, General, „External
internet access“).

### Ordner als Überwachungsordner

```ini
[general]
target = folder

[folder]
# Linux/macOS: "/home/name/Downloads/nzb"   Windows: "D:\Usenet\watch"
path = "/home/name/Downloads/nzb"
category_folder = true
password_in_name = true
```

Die NZB heißt wie der Titel des Links. SABnzbd und NZBGet können einen Ordner überwachen
und jede neue NZB selbst holen (SABnzbd: Config, Folders, „Watched Folder“; NZBGet:
Settings, Paths, `NzbDir`). Mit `password_in_name = true` hängt das Programm das
Entpack-Passwort als `{{Passwort}}` an den Dateinamen, so lesen es beide Programme. Mit
`category_folder = true` kommt die NZB in einen Unterordner der Kategorie
(`…/nzb/TV/Titel.nzb`); SABnzbd ordnet Unterordner des überwachten Ordners der
gleichnamigen Kategorie zu. Unter Windows den Pfad in Anführungszeichen, Backslashes
einfach so schreiben.

### SABnzbd oder NZBGet lädt nebenher vom selben Anbieter

Lädt der Downloader gerade vom selben Anbieter wie die Direktsuche, teilen sich beide die
Verbindungen des Tarifs. Damit die Suche trotzdem schnell ist und dem Downloader keine
Verbindungen wegnimmt, pausiert nzblnk-turbo seine Downloads, solange es selbst liest:

- **Vor der Direktsuche** fragt es den Downloader, ob er lädt und wie viele Verbindungen
  er beim selben Anbieter hat (gleicher Host oder gleiche Domain, z. B. `news.example.com`
  und `eu.example.com`). Lädt er, pausiert es ihn mit Zeitgeber: Nach 5 Minuten setzt er
  von selbst fort, auch wenn nzblnk-turbo abstürzt. SABnzbd schließt seine Verbindungen
  dann sofort, NZBGet nach wenigen Sekunden.
- **Nach der Suche** setzt es ihn sofort fort, aber nur seine eigene Pause. Hast du
  inzwischen von Hand pausiert oder fortgesetzt, bleibt das so. Eine Pause von Hand
  erkennt es daran, dass sie keinen Zeitgeber hat.
- **Die Suchmaschinen** vorher pausieren nichts: Nur die Direktsuche liest vom Server.
- **Der lokale Index** pausiert den Downloader nie, denn seine Läufe dauern Stunden. Er
  nimmt nur die Verbindungen, die der Downloader frei lässt.

Mit `pause_downloader = false` unter `[general]` pausiert es nicht, sondern nimmt nur den
Rest: Hat der Downloader 45 von 50 Verbindungen, sucht nzblnk-turbo mit 5.

Beim Ziel `target = sabnzbd` oder `nzbget` ist nichts weiter einzustellen. Beim
Überwachungsordner (`target = folder`) braucht es den Zugang zum Downloader trotzdem:

```ini
[sabnzbd]
host = "localhost"
port = 8080
# der volle API-Key (Config, General, Security), nicht der NZB-Key
api_key = "0123456789abcdef0123456789abcdef"
```

bzw. für NZBGet `[nzbget]` mit `host`, `port`, `username` und `password`. Die NZB geht
weiter in den Ordner.

### Kategorie bei jedem Link von Hand wählen

```ini
[general]
choose_category = true
choose_category_seconds = 20

[categories]
TV = "s\d{1,2}e\d{1,3}|\bs\d{2}\b|season|staffel"
Movies = "\b(19|20)\d{2}\b.*\b(480p|720p|1080p|2160p|uhd|bluray|web-?dl|webrip|dvdrip|remux)\b"
```

Das Fenster zeigt dann vor der Suche die Kategorien deines SABnzbd bzw. NZBGet, die
passende aus `[categories]` ist vorgewählt:

```
   Category?
      1  movies  <-
      2  tv
      3  audio
      0  none (SABnzbd takes software)
   Number [Enter or 20 s = movies]:
```

Nummer oder Namen tippen, `0` für keine; Enter oder 20 Sekunden ohne Eingabe nimmt die
vorgewählte. `[categories]` ist dafür nicht nötig, ohne ist einfach nichts vorgewählt.

### Kleiner Tarif oder langsame Leitung

```ini
[directsearch]
host = "news.example.com"
username = "meinname"
password = "geheim"
connections = 8
hours = 48
forward_hours = 48
```

Weniger Verbindungen machen die Direktsuche langsamer, aber nicht unzuverlässiger. Ein
kleineres Zeitfenster spart Zeit nur, wenn der Post *nicht* gefunden wird; liegt das Datum
im Link richtig, ist der Post auch in einem großen Fenster schnell da. Lädt nebenher
ein anderes Programm, lass ihm ein paar Verbindungen übrig (SABnzbd und NZBGet werden für
die Suche pausiert): Meldet der Server „zu viele Verbindungen“,
wartet das Programm und sucht mit den verfügbaren weiter.

### Alte Posts und Links ohne Datum

```ini
[directsearch]
host = "news.example.com"
username = "meinname"
password = "geheim"
hours = 96
forward_hours = 96
date_cache = true
header_index = true
```

Alte Posts findet die Direktsuche genauso schnell, wenn der Link ein Datum hat; Datums-Cache
und lokaler Index machen die zweite Suche in derselben Gruppe noch schneller. Fehlt das
Datum, fragt das Programm 60 Sekunden lang danach (`24.12.2019`, `2019-12-24`, `3d`); ohne
Eingabe sucht es die letzten 72 Stunden. Ein ungefähres Datum lohnt sich fast immer: ohne
Datum ein Jahre altes Archiv zu durchsuchen dauert sehr lange. Findet NZBIndex, Binsearch
oder Easynews einen Teil des Posts, kennt das Programm danach dessen Datum und liest nur
noch dort.

### Strengere oder großzügigere Prüfung

```ini
[check]
max_missing_segments_percent = 0
max_missing_files = 0
```

Standard ist 1 % fehlende Segmente oder 1 fehlende Datei: Das reicht, wenn genug
par2-Dateien dabei sind. Mit `0` und `0` gilt nur eine NZB ohne jede Lücke als vollständig;
dann sucht das Programm öfter weiter (weitere Quellen, weitere Server). Großzügiger, etwa
`5` und `3`, liefert eher eine NZB ab, die dann womöglich nicht reparierbar ist.

### Teile zusammensetzen

```ini
[check]
merge = true
```

Kennt etwa NZBIndex 120 von 125 Dateien und Easynews die übrigen, setzt das Programm beide
zu einer NZB zusammen (Standard). Es nimmt dabei nur, was sicher passt:

- **dieselben Artikel** (gleiche Message-ID): Lücken einer Datei werden aufgefüllt;
- **ganze Dateien desselben Posts**, die der einen Quelle fehlen;
- eine Datei aus **einem anderen Upload** (andere Message-IDs) nur ganz, wenn sie dort
  vollständiger ist; Teile zweier Uploads werden nie gemischt, weil sie nicht dieselben
  Bytes abdecken müssen.

Gar nichts zusammengesetzt wird, wenn die Funde nicht zu einem Post gehören: andere
Dateizahl, andere Teilezahl einer Datei, eine andere Datei unter derselben Nummer. Das
Fenster zeigt dann nur die bessere NZB, das Log nennt den Grund. In der NZB steht, aus
welchen Quellen sie stammt („Found by NZBIndex + Easynews“). `merge = false` schaltet es ab.

### Caches begrenzen oder abschalten

```ini
[directsearch]
host = "news.example.com"
username = "meinname"
password = "geheim"
date_cache = true
header_index = true
```

Der Datums-Cache ist winzig (unter 1 KB je Gruppe) und sollte an bleiben. Der lokale Index
merkt sich zu den Postnamen, die eine Suche gelesen hat, Gruppe und Minute: 10 Byte je
Name, nach vielen Suchen ein paar MB (Ordner `tiles` im Cache-Ordner; ein älterer
Header-Index im Ordner `headers` wird einmal übernommen und kann danach gelöscht werden).
`header_index = false` nimmt keine Namen mehr auf; die Suche wird dadurch nicht falsch, nur
bei Wiederholungen langsamer. Die Caches liegen
im Cache-Ordner (`--paths` zeigt ihn) und dürfen jederzeit gelöscht werden.

### Der lokale Index im Browser

Der Menüeintrag **nzblnk-turbo open GUI** (Mac: **Open GUI**; bis 1.15 „nzblnk-turbo
index“; oder `nzblnk-turbo --index`) öffnet **nzblnk GUI**,
eine Seite im Browser mit drei Reitern: Local Index, Jobs und Settings. **Settings** zeigt,
was in der Konfiguration steht (Server, Suche, Dateien; nie Logins oder Passwörter), das
vom Index gemessene Tempo je Server, Hinweise, wo sich eine Einstellung lohnt (etwa
`index_chunk` für einen Server, der alte Monate langsam liefert), Knöpfe zum Öffnen der
Konfiguration und der Logs, und eine Prüfung auf Updates. Geändert wird in der Datei; der
laufende Index übernimmt es beim nächsten Start.

Der Reiter Local Index zeigt den lokalen Index: eine Zeile je Gruppe, die größten zuerst, mit ihren Artikeln
und dem Platz, den er jetzt braucht und mit allen Tagen etwa bräuchte. Jeder Monat ist
eine Spalte aus drei kleinen Quadraten (Tage 1–10, 11–20, 21–Ende): grün, wo die Tage
gelesen sind (gedämpft: nur einige der Tage, oder nur Namen aus deinen Suchen). Grau heißt:
Artikel auf dem Server bekannt (da könnten Daten sein), schwarz: nichts bekannt, oder
gelesen und nichts da. Ein Klick auf ein Jahr in einer Zeile zeigt darunter seine zwölf Monate
nebeneinander, jeden Tag als Quadrat, mit den Knöpfen, die mehr vom Newsserver lesen
(einen Tag, einen Monat, ein Jahr oder alles). Der Reiter **Jobs** listet die Aufträge:
sie laufen nacheinander, lassen sich nach vorn schieben und anhalten (auch alle auf
einmal: **pause all jobs**, das bleibt auch nach einem Neustart so), und Erledigtes
bleibt; darüber die gelesenen Header pro Sekunde der letzten 10 Minuten. **✕ forget**
nimmt einen Tag oder einen Monat wieder aus dem Index, als wäre er nie gelesen worden
(etwa einen versehentlich gelesenen Tag); die Namen aus deinen Suchen bleiben. „add a
group“ bietet die 50 größten Gruppen deines Servers an. Die Warteschlange übersteht einen Neustart des Index: Wartende und
angehaltene Aufträge kommen so zurück, ein laufender wartet wieder und liest die übrigen
Tage. Während ein Link gesucht wird, lässt der Index der Suche alle
Verbindungen bis auf 2. Die Seite gibt es nur auf diesem Rechner. Schließt man das Fenster
des Index, endet er; startet man ihn aus dem Menü, während er läuft, öffnet sich nur die
Seite.

Ein Klick setzt die Auswahl, ein zweiter nimmt sie wieder weg; ein Jahr über den Zeilen
wählt es in allen Gruppen. Knöpfe mit 📥 lesen Postnamen, Knöpfe mit 📅 nur Datumspunkte: „map months“
sucht, wo die Monate beginnen (Artikelzahlen), „map days“ legt für jeden Tag alle 3 Stunden
einen Punkt an (bei einer Gruppe „map all its days“: alle Jahre, ein Job je Jahr). Damit findet die Direktsuche ihr Zeitfenster schneller (im Mittel etwa 2
statt 4 Sekunden je Gruppe); ein Monat kostet nur einige Sekunden.

**▶ now** in der Pipeline startet einen wartenden Job sofort (der laufende pausiert).

**Welche Namen behalten werden:** Ein Betreff ergibt bis zu zwei Namen, den Dateinamen
ohne Endung und den Titel davor (ohne Zähler wie `[01/14]`); jeder Name steht pro Tag
einmal im Index, mit der Minute seines ersten Artikels. Behalten wird ein Name, der
mindestens zweimal vorkommt oder im ersten Teil einer Datei steht (`yEnc (1/68)`, auch
`(1/1)`: E-Books und andere kleine Dateien, Dateien, deren übrige Teile in anderen Gruppen
liegen). Verworfen werden Betreffs ohne Zähler, die nur einmal vorkommen, und die übrigen
Teile von Posts, die jedem Artikel einen neuen Zufallsnamen geben. Abgeschnitten werden
bekannte Endungen (`.part01.rar`, `.vol01+02.par2`, `.vol01-03.par2`, `.7z.001`, `.mkv`, …)
und, wenn keine davon da ist, eine letzte Endung aus 1 bis 8 Buchstaben oder Ziffern
(`.lfNljNLV`, `.720p`): So teilen die Dateien eines Posts weniger Namen. Die Suche schneidet
den Link-Header genauso und findet auch Namen, die ältere Versionen gespeichert haben.

**Prüfen:** **🔎 check** (für einen Tag, einen Monat, ein Jahr oder die ganze Gruppe) liest
drei Stichproben von je 3.000 Zeilen pro gelesenem Tag (etwa 0,6 MB) und vergleicht ihre
Namen mit dem Index. Fehlen bei einem Tag mehr als 1 % (mindestens 3), wird er neu gelesen
und ersetzt. So kommen Tage auf den neuen Stand, die eine ältere Version gelesen hat (bis
1.11.5 fehlten Dateien aus einem einzigen Artikel, etwa E-Books), oder deren Lesen schiefging.

Datums-Jobs laufen neben dem Lesen auf einem Sechstel der Verbindungen (2 bis 8), ohne
Lesen auf demselben Server auf allen. Dauer, Download und Platz auf der Platte stehen im
Tooltip der Knöpfe (Maus darüber halten). Die Direktsuche liest Stunden, die
der Index ganz gelesen hat und in denen er den Namen nicht kennt, erst zuletzt.

**Auf einem zweiten Server lesen:** `index = true` in einem Abschnitt
`[directsearch.<name>]` lässt diesen Server mit seinen eigenen `connections` ebenfalls für
den Index lesen: Jobs laufen dann auf beiden gleichzeitig (ein Monat auf einem Server, der
nächste Job auf dem anderen), so viel schneller, wie der Anbieter Verbindungen erlaubt.
`index_budget_mb = 2000` hört nach so vielen MB pro Lauf des Index auf (für einen Tarif
mit Volumen; der Job geht auf dem ersten Server weiter). Datumspunkte gehören zu den
Artikeln eines Servers: „📅 dates on“ oben wählt, auf welchem Server ein Datums-Job läuft.
`index_from = 2023-09` gibt diesem Server die Monate ab September 2023 (und keine
früheren): für einen Anbieter, dessen Gruppenübersicht nur so weit zurückreicht, der sie
aber schneller liefert. Liest er gerade einen anderen Auftrag oder ist sein Budget
aufgebraucht, nimmt ein freier Server den nächsten, statt zu warten. Ein Leseauftrag hängt
an keinem Server: Der Server steht erst dabei, wenn er läuft.

**Größe der Anfragen:** Der Index fragt einen Server nach 20.000 Artikeln pro Anfrage.
Manche Anbieter holen alte Monate aus langsamem Speicher und beantworten viel kleinere
Anfragen schneller: `index_chunk = 5000` im Abschnitt dieses Servers (auch im ersten) ließ
einen solchen Server im Test etwa 1,8-mal so schnell lesen. Ein Server, der ohnehin schnell
antwortet, gewinnt nichts, und unter etwa 5.000 kann er langsamer werden. Das Log des
Index zeigt die Größe bei jedem Job.

```ini
[directsearch.zweiter]
host = "news.anderer-anbieter.example"
username = "…"
password = "…"
connections = 40
index = true
index_budget_mb = 2000
index_from = 2023-09
```

### Fenster länger offen, immer ein Debug-Log

```ini
[general]
success_wait = 10
error_wait = 60
debug = true
```

`success_wait` und `error_wait` sind die Sekunden, die das Fenster nach Erfolg bzw. Fehler
offen bleibt (`0` = sofort zu). Mit `debug = true` schreibt jede Suche ein Debug-Log in den
Log-Ordner, ohne Passwörter; praktisch, um eine lange Suche später nachzuvollziehen. Der
Index schreibt dann ebenfalls eins (`index-….log`): Start, Ende und Fortschritt jedes
Auftrags und abgelehnte Verbindungen. Lehnt der Server Verbindungen ab (etwa weil er die
eines eben beendeten Index noch zählt), steht beim Auftrag „server allows only N
connections now“; er läuft mit weniger weiter und versucht es wieder.

## Alle Einstellungen

Schlüssel, Standardwert und Bedeutung. Fehlt ein Schlüssel in der Datei, gilt der
Standardwert. Texte in Anführungszeichen, Zahlen und `true`/`false` ohne.

**`[general]`**

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `target` | `folder` | wohin die NZB geht: `folder`, `sabnzbd` oder `nzbget` |
| `success_wait` | `3` | Sekunden, die das Fenster nach Erfolg offen bleibt |
| `error_wait` | `10` | … nach einem Fehler |
| `debug` | `false` | jede Suche schreibt ein Debug-Log (ohne Passwörter) |
| `choose_category` | `false` | bei jedem Link die Kategorien des Ziels zur Wahl anbieten |
| `choose_category_seconds` | `20` | so lange wartet die Wahl, dann gilt die vorgewählte (`0` = ohne Limit) |
| `date_prompt_seconds` | `60` | so lange wartet die Frage nach dem Datum, wenn der Link keins hat (`0` = nicht fragen); Tippen hält die Uhr an |
| `found_log` | `false` | jede Anfrage lokal protokollieren (siehe [Debug-Log und Datenschutz](#debug-log-und-datenschutz)) |
| `pause_downloader` | `true` | SABnzbd/NZBGet pausieren, solange die Direktsuche vom selben Anbieter liest ([mehr](#sabnzbd-oder-nzbget-lädt-nebenher-vom-selben-anbieter)); `false`: nur die freien Verbindungen nehmen |

**`[folder]`** (für `target = folder`)

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `path` | `~/Downloads/nzb` | Ordner für die NZB; wird angelegt, wenn er fehlt |
| `category_folder` | `false` | Unterordner je Kategorie |
| `password_in_name` | `true` | Entpack-Passwort als `{{Passwort}}` an den Dateinamen |

**`[sabnzbd]`** (für `target = sabnzbd`)

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `host`, `port` | `localhost`, `8080` | Adresse von SABnzbd |
| `ssl` | `false` | `https://` statt `http://` |
| `skip_check` | `false` | Zertifikat nicht prüfen (selbst signiert) |
| `api_key` | – | API-Key aus SABnzbd (Config, General) |
| `basicauth_username`, `basicauth_password` | – | nur hinter einem Proxy mit Anmeldung |
| `basepath` | – | Pfad nach dem Port, z. B. `sabnzbd` |
| `category` | – | Kategorie, wenn `[categories]` keine wählt (leer = die von SABnzbd) |
| `add_paused` | `false` | pausiert hinzufügen |

**`[nzbget]`** (für `target = nzbget`)

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `host`, `port` | `localhost`, `6789` | Adresse von NZBGet |
| `ssl`, `skip_check` | `false` | wie bei SABnzbd |
| `username`, `password` | – | `ControlUsername`/`ControlPassword`, oder besser `AddUsername`/`AddPassword` |
| `basepath` | – | Pfad nach dem Port |
| `category` | – | Kategorie, wenn `[categories]` keine wählt |
| `add_paused` | `false` | pausiert hinzufügen |
| `priority` | `0` | -100 sehr niedrig … 100 sehr hoch, 900 erzwingen |

**`[easynews]`** (für die Quelle `easynews`)

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `username`, `password` | – | Zugang der Easynews-Websuche |
| `subject_search_only` | `false` | nur im Betreff suchen statt in den Stichworten |
| `oldest_result` | `false` | mehrere Posts, kein Datum: den ältesten statt den neuesten |

**`[nzbking]`** (für die Quelle `nzbking`)

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `username`, `password` | – | dein kostenloser Account bei nzbking.com |

**`[categories]`**: je Zeile `Name = "Muster"`, siehe [Kategorien](#kategorien).

**`[check]`**

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `max_missing_segments_percent` | `1` | so viel Prozent der Segmente dürfen fehlen |
| `max_missing_files` | `1` | so viele Dateien dürfen fehlen |
| `enough_missing_segments_percent` | `0.5` | hat ein Post alle Dateien, fehlen ihm weniger Prozent der Segmente und reparieren seine PAR2-Dateien sie, endet die Suche sofort, statt die übrigen Gruppen nach den letzten Segmenten zu lesen (`0` = weitersuchen) |
| `merge` | `true` | Teile eines Posts aus mehreren Quellen zusammensetzen |

**`[sources]`**

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `order` | `nzbindex, binsearch, directsearch` | Quellen in dieser Reihenfolge; dazu `nzbking`, `easynews` und weitere Server als `directsearch.<name>` |

**`[directsearch]`** und **`[directsearch.<name>]`** (Usenet-Server)

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `host`, `port` | –, `563` | Server deines Anbieters |
| `ssl` | `true` | verschlüsselt (Port meist 563); `false` meist mit Port 119 |
| `username`, `password` | – | Zugang beim Anbieter (wird für weitere Server *nicht* übernommen) |
| `connections` | `20` | höchstens so viele Verbindungen; nicht mehr, als der Tarif erlaubt |
| `hours`, `forward_hours` | `30`, `12` | Stunden vor bzw. nach dem Datum des Links (der alte Standard 72 und 72 wird einmal auf 30 und 12 umgestellt; andere Werte bleiben) |
| `date_cache` | `true` | merkt sich, wo in einer Gruppe welcher Tag beginnt |
| `header_index` | `true` | nimmt die Postnamen, die eine Suche liest, in den lokalen Index auf |
| `parallel_groups` | `true` | durchsucht die Gruppen eines Links gleichzeitig, die Verbindungen werden geteilt (`false` = eine nach der anderen) |
| `index` | `true` in `[directsearch]`, sonst `false` | dieser Server liest für den lokalen Index. Der erste Server mit `index = true` legt außerdem die Monate fest und holt die Gruppenliste |
| `index_budget_mb` | `0` | höchstens so viele MB liest dieser Server pro Lauf des Index (`0` = ohne Grenze) |
| `index_from` | – | Monat `JJJJ-MM`: der Index liest die Monate ab diesem auf diesem Server, frühere nie |
| `index_until` | – | Monat `JJJJ-MM`: der Index liest die Monate bis zu diesem auf diesem Server, spätere nie (ein anderer Server liest sie) |
| `index_chunk` | `20000` | Artikel, nach denen der Index diesen Server pro Anfrage fragt; kleiner (`5000`) kann bei einem Server, der alte Monate langsam liefert, viel schneller sein. |
| `index_compress` | `true` | der Index liest die Header dieses Servers komprimiert; `false` liest sie unkomprimiert: etwa 6,5-mal so viele Daten, aber nur die halbe CPU pro Header. Lohnt sich nur bei sehr breiter Leitung nah am Server (Rechenzentrum), wenn die Kerne die Grenze sind |
| `index_renew_minutes` | `0` | der Index schließt eine Verbindung zu diesem Server nach etwa so vielen Minuten und öffnet eine neue (`0` = nie). Manche Server liefern auf einer Verbindung immer langsamer, je länger sie läuft; mit `3` war ein solcher Server in einem Test fast doppelt so schnell |
| `dates_as` | – | Host, dessen Datumspunkte dieser Server nutzt (zwei Hostnamen eines Anbieters mit denselben Artikelnummern). Nur so teilen zwei Server ihre Datumspunkte: was der Index selbst als gleich gezählt erkennt (an den Artikelbereichen und Datumspunkten), notiert er nur in `dates/same-numbering.txt` und zeigt es unter Einstellungen |

Alle Schlüssel gelten in jeder Sektion gleich. Ein weiterer Server übernimmt aus
`[directsearch]` nur die Verbindung und die Suche (`port`, `ssl`, `connections`, `hours`,
`forward_hours`, `date_cache`, `header_index`, `parallel_groups`), nie `host`, Zugang, die `index…`-Schlüssel
und `dates_as`; siehe [Mehrere Server](#mehrere-server).

## Mehrere Server

**Wie lege ich einen weiteren Server an?** Eine neue Sektion `[directsearch.<name>]`.
Den Namen nach dem Punkt wählst du selbst (Buchstaben, Ziffern, `-` und `_`), zum Beispiel
`block`, `eu`, `backup`. Er erscheint in den Meldungen: „Searching Direct search (block) …“.
Beliebig viele Server sind möglich.

**Was muss in der Sektion stehen?** `host`, und meist `username` und `password`. Alles
andere übernimmt sie aus `[directsearch]`: `port`, `ssl`, `connections`, `hours`,
`forward_hours`, `date_cache`, `header_index`, `parallel_groups`. Was der Server anders
braucht, schreibst du in seine Sektion. Benutzername und Passwort werden bewusst *nicht*
übernommen: sie gehören zum jeweiligen Anbieter, ebenso die Schlüssel `index…` und `dates_as`.

**Welcher Server liest für den Index?** Jeder mit `index = true`, bei `[directsearch]` ist
das ohne Angabe so. Die Reihenfolge der Suche ist davon unabhängig: `[directsearch]` kann
als erster gesucht werden und trotzdem nur alte Monate (`index_until`) oder gar nicht
(`index = false`) für den Index lesen. Beispiel: ein Anbieter mit langer Vorhaltezeit liest
bis `index_until = 2023-08`, ein schneller zweiter ab `index_from = 2023-09`.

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

**Ich habe mehrere Links auf einmal angeklickt.** Jeder öffnet ein eigenes Fenster. Die
anderen Quellen laufen in allen zugleich, die Direktsuchen auf einem Server aber der Reihe
nach: ein Fenster meldet "Waiting: another nzblnk-turbo window searches this server (1
ahead)" und beginnt, wenn das vorige fertig ist. So hat jede Suche alle Verbindungen, und
der Server weist keine ab.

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

**Was passiert mit Datums-Cache und lokalem Index?** Der Datums-Cache gilt pro Server (nach
`host`), denn die Artikelnummern sind bei jedem Anbieter anders; zwei Accounts beim selben
Anbieter mit demselben `host` teilen ihn, das ist richtig so. Der lokale Index kennt
Zeiten, keine Artikelnummern: er gilt für jeden Server.

**Der Server meldet zu viele Verbindungen.** Am Ende steht dann zum Beispiel: „The server
of [directsearch.block] allowed only 8 of the 10 configured connections“. Setze
`connections` in genau dieser Sektion auf die genannte Zahl.

## Debug-Log und Datenschutz

**Wie bekomme ich ein Debug-Log?** Starte mit `--debug`, oder setze `debug = true` unter
`[general]`. Der Pfad des Logs steht im Fenster. Mehr in [INSTALL.md](INSTALL.md#something-does-not-work).

**Stehen meine Zugangsdaten im Log?** Nein. Ersetzt durch `***` werden die Benutzernamen
und Passwörter aller Server, der API-Key und die Basic-Auth-Daten von SABnzbd, Benutzer und Passwort von NZBGet, NZBKing und Easynews, das
Entpack-Passwort des Links und ein eigener Titel des Links, auch in URL-kodierter, in
Anführungszeichen gesetzter oder HTML-Schreibweise. Header, Gruppen, Datum und Servername
bleiben, damit man mit dem Log einen Fehler nachvollziehen kann. Werte mit weniger als 3
Zeichen werden nicht ersetzt, weil sie sonst normalen Text zerstören würden.

**Was steht in `stats` im Cache-Ordner?** Zwei Dateien, die nur auf deinem Rechner bleiben:

- `widths.tsv` (immer): je gefundenem Post und Gruppe eine Zeile mit Zeit, Segmenten,
  Größe, Dauer des Uploads und wie viele Artikel der Gruppe er überspannt, ohne Namen.
  Daraus soll die Suche lernen, wie breit Posts in einer Gruppe üblicherweise sind. Sie wird
  bei 4 MB auf die neuere Hälfte gekürzt.
- `found.jsonl` (nur mit `found_log = true` unter `[general]`, Standard aus): je Anfrage
  Header, Gruppen und Datum des Links, was gefunden wurde (Dateien, Segmente, GB, Zeit und
  Gruppen des Posts), jede gefragte Quelle mit Dauer und Ergebnis und die Gesamtdauer, auch
  wenn nichts gefunden wurde. Damit lässt sich später auswerten, welche Gruppen und Jahre
  lange dauern. Kein Titel, kein Passwort.

Beide dürfen jederzeit gelöscht werden.

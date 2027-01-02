# FAQ

[Deutsche Version](FAQ.md)

- [What does nzblnk-turbo do differently?](#what-does-nzblnk-turbo-do-differently)
- [Setting it up](#setting-it-up)
- [How does a search work?](#how-does-a-search-work)
- [Messages and what they mean](#messages-and-what-they-mean)
- [Configuration examples](#configuration-examples)
- [All settings](#all-settings)
- [Several servers](#several-servers)
- [Debug log and privacy](#debug-log-and-privacy)

## What does nzblnk-turbo do differently?

Like nzb-monkey-go, it finds the NZB for an NZBLNK link, but it searches the Usenet
server much more selectively:

- **Only the subjects, compressed.** For every article in the time window, nzb-monkey-go
  loads the full overview, nzblnk-turbo only the subject: about 170 to 630 times less
  data.
- **Outward from the date of the link** instead of the time window from start to end.
- **It stops as soon as the post is complete**, across several groups too.
- **Large windows are sampled coarsely first** ("battleship"), so large posts are hit
  early.
- **A stalled request is taken over by another connection.**
- **It remembers** where each day starts in a group (date cache) and where and when post
  names were seen (local index), so the next search in the same group is faster still.
- **It checks the NZB** for completeness and takes the best of all sources, from several
  servers if you like.

Result: 8 to 43 times faster than nzb-monkey-go, 29 to 82 times with filled caches
(measurements in the [README](../README.md#how-fast)).

Left out on purpose: the targets Synology Download Station and "execute a program"
(there are a folder, SABnzbd and NZBGet) and the source NZBKing. If you need them, use the
[fork of nzb-monkey-go](https://github.com/baunauhau/nzb-monkey-go) with the same fast
search.

## Setting it up

**Installing.** Get the archive or disk image for your system from the
[release page](https://github.com/baunauhau/nzblnk-turbo/releases/latest), then:
- **Linux:** unpack, `./nzblnk-turbo --install`.
- **Windows:** unzip into a folder of your choice (for example `Documents\nzblnk-turbo`),
  double-click `nzblnk-turbo.exe` there. If Windows warns about an unknown publisher:
  "More info", then "Run anyway".
- **macOS:** open the disk image and drag the app to Applications **before opening it**,
  then open it there. The first time, macOS blocks it: System Settings, Privacy &
  Security, "Open Anyway". When asked whether the app may control Terminal, allow it.

Details: [INSTALL.md](INSTALL.md).

**What does the install do?** nzblnk-turbo becomes the program for `nzblnk:` links. The
earlier handler, such as nzb-monkey-go, is remembered. If nzb-monkey-go was set up,
nzblnk-turbo takes over its server, SABnzbd and folder; otherwise it writes a template
with comments. Where the configuration is, is shown at the end of the install.

**Windows: where does it put its files?** Like nzb-monkey-go: in the folder you unzipped
it to, nowhere else. The configuration lies next to the program, the caches in `cache`,
the logs in `logs`; the double click registers the program in that place for `nzblnk:`
links. Outside the folder there are only the link handler and the entries in the Start
menu and under Installed apps (all for your user). To move it, move the folder and
double-click `nzblnk-turbo.exe` there once.

**Where is the configuration?** `~/.config/nzblnk-turbo/nzblnk-turbo.conf` on Linux,
`~/Library/Application Support/nzblnk-turbo/nzblnk-turbo.conf` on macOS and
`nzblnk-turbo.conf` next to the program on Windows. Any text editor will do; changes
apply from the next link on.

**How do I open the configuration and the logs?** Without looking for the folders:
- **Linux:** application menu, "nzblnk-turbo config" and "nzblnk-turbo logs" (made by
  `--install`; "nzblnk-turbo open GUI", "nzblnk-turbo update" and "nzblnk-turbo uninstall"
  are there too).
- **macOS:** open the app in Applications (double-click): a small menu offers "Open
  the index", "Open config", "Open logs", "Check for updates", "Set up again" and
  "Uninstall".
- **Windows:** Start menu, folder "nzblnk-turbo": "nzblnk-turbo config", "nzblnk-turbo
  logs", "nzblnk-turbo open GUI", "nzblnk-turbo update", "nzblnk-turbo uninstall".
- **Everywhere:** `nzblnk-turbo --open-config` (writes a configuration first if there is
  none), `--open-logs`, and `--paths` to show where the program, configuration, caches
  and logs are and what opens nzblnk links.

**What do I have to fill in?** At least:
- under `[directsearch]` the server, user name, password and `connections`, no more than
  your plan allows;
- under `[general]` the target: `target = folder` (the NZB goes to the folder in
  `[folder] path`), `target = sabnzbd` (then host, port and `api_key` under
  `[sabnzbd]`) or `target = nzbget` (then host, port, `username` and `password` under
  `[nzbget]`, see the [example](#nzbget-as-the-target)).

**How do I try it without downloading anything?** Copy a link in the browser with a right
click and run:

```bash
nzblnk-turbo --dry-run "nzblnk:?t=...&h=...&g=...&d=..."
```

That searches as a click would, but neither saves nor sends the NZB. The program is in
`~/.local/bin` on Linux, in the folder you unzipped it to on Windows and in
`/Applications/nzblnk-turbo.app/Contents/Resources/` on macOS. Then click a link in the
browser; the browser asks once whether it may open nzblnk-turbo.

**Which version is running?** The first line of every search names it, for example
"nzblnk-turbo v1.1.2".

**Many links at once?** Put them in a text file, a plain list or a forum post copied as it
is (BBCode or HTML do no harm), and give the file instead of a link:

```bash
nzblnk-turbo links.txt
nzblnk-turbo --file links.list     # a file with another ending
```

Every nzblnk link in the file is searched in turn, each once, with the other options of
the command line (for example `--dry-run`). A link that fails does not stop the rest; at
the end it says how many were found. On Windows you can also drop the .txt file on
nzblnk-turbo.exe or on a shortcut to it. On macOS it works in the Terminal; dropping a
file on the app does not yet.

**macOS: links open an old version.** macOS remembers every copy of the app it has seen:
in the Trash, on a mounted disk image, in Downloads. Which one gets the links is up to
macOS. To fix it: delete old copies, empty the Trash, eject disk images, then open the app
in Applications once. `--install` and `--uninstall` say when another copy gets the links.

**macOS: another app opens nzblnk links.** If another program (a downloader, an own build)
also handles nzblnk links, setting up ("Set up again" in the app's menu) names it and asks
whether nzblnk-turbo should open them instead; the other app stays installed.

**How do I get a new version?** On Linux and Windows with the menu entry "nzblnk-turbo
update" (or `nzblnk-turbo --update`): it asks GitHub for the newest release, downloads the
archive for your system, checks it against `SHA256SUMS` and replaces the program where it
is. A running index keeps the old version until it is started again. On a Mac (from 1.14.0
on): double-click the app, "Check for updates"; it downloads the new app, checks it
against `SHA256SUMS` and its signature and puts it in place in Applications. If the folder
may not be written (no admin), the release page opens. Earlier versions only open the
release page on a Mac. Or by hand: install it the same way as the first one. Configuration,
caches and logs stay. On Windows, put the new `nzblnk-turbo.exe` into your folder in
place of the old one and double-click it; unzipped elsewhere, it takes over the
configuration, but starts with empty caches.

**How do I get rid of nzblnk-turbo?** `nzblnk-turbo --uninstall` (on Windows:
"nzblnk-turbo uninstall" in the Start menu or under Installed apps) restores the earlier
handler (or removes its own entry if there was none) and deletes the program. On Windows
it removes the Start menu and Installed apps entries instead; the folder stays for you
to delete.
`--unregister` does the same for the handler but keeps the program. Configuration, caches
and logs stay. More in [INSTALL.md](INSTALL.md#uninstall).

## How does a search work?

1. **Reading the link:** header (`h=`), groups (`g=`), date (`d=`), title (`t=`) and
   password (`p=`). Without a date, the program asks for one for 60 seconds
   (`date_prompt_seconds`; the first key stops the clock): `DD.MM.YYYY`, `YYYY-MM-DD`,
   `today`, `yesterday`, `3d`, `12h`. A date it cannot read is asked for again, the one taken
   is shown. Without an answer it searches the last 72 hours.
2. **The sources in turn** (`[sources] order`). NZBIndex and Binsearch answer in under a
   second when they know the post, NZBKing and Easynews (with a login) in a few seconds. A complete NZB ends the search.
3. **Otherwise the direct search on the server:**
   - The date is turned into an article number: a few seconds, almost at once with the
     date cache.
   - If the local index knows the post name, the hours around that time are read first.
   - The groups are read one after the other, the smallest first: crossposts are the same
     articles, and in the smallest group a post is complete soonest.
   - Reading goes outward from the date; a large window is sampled coarsely first. When the
     link gives a day only, the search reads outward from 16:00 and from 6:00 that day at
     once, and up to 4 hours after the day (posts come before the forum post, mostly in the
     afternoon and evening, some early in the morning).
   - Once every part of every file is found, it stops, also for the remaining groups.
4. **Further servers**, if set up, only while nothing complete has been found (see
   [Several servers](#several-servers)).
5. **Doubling the window:** if nothing was found in the time window, the program searches
   one twice as large without asking (only the new edges). If that holds nothing either, it
   asks whether to search one 4 times as large: Enter means yes, `n` or waiting 10 seconds
   means no. A post found incomplete is not searched wider; its other groups are read only
   one hour before and after it.
6. **Checking and delivering:** the best NZB wins, complete before incomplete, then the
   one with the fewest missing parts. When several sources each found part of the same
   post, the program puts them together into one NZB (see
   [Putting parts together](#putting-parts-together)); if that is complete, it stops. If more is missing than `[check]` allows (default:
   1 % of the segments or 1 file), nothing is delivered. Otherwise the NZB goes to the
   folder (file name = title, followed by `{{password}}` with `password_in_name = true`),
   to SABnzbd or to NZBGet.

**What do `hours` and `forward_hours` mean?** The direct search reads this many hours
before and after the date of the link (30 and 12 by default; for a link with a day only it
reads at most 4 hours past that day). As it reads outward from the
date, a post near its date is found fast even in a large window. A larger window only
costs time when the post is missing or the date in the link is wrong. Measured on 59 links
with a day as their date: no post was after that day (the forum post comes after the upload),
9 were on the day before, one of them 25.5 hours before.

**Why does a search sometimes take much longer, although the date is right?** Mostly
because the coarse sampling missed the post. In a large window the program first reads a
few lines at points spread over the whole window ("battleship"). The points lie about
2.5 minutes of the group's traffic apart, so a post that took longer than that to upload is
hit in the first round, wherever it lies.

- **When sampling misses:** a post uploaded faster than that (several GB in a minute or
  two) is narrower than the gap between the points and can fall through. Very small posts
  (a few files) are almost never hit by samples. A finer grid follows, and all the while
  the program reads outward from the date: the post is found and complete in the end,
  only later.
- **What makes it worse:** a link with the day only, without a time (reading starts in
  the middle of the day, a post in the evening lies hours away, in a busy group millions
  of articles), a busy group, and few connections.
- **When everything is read:** only when the post is not in the window at all, or not
  complete (wrong date, parts removed). Then the program reads the whole window and
  offers to double it.

Example: a post of 8,790 parts uploaded in 89 seconds, link with the day only, posted in
the evening, 27.7 million articles in the window. The coarse grid missed it, the finer
grid hit it after 74 seconds, the search took 91 s with 25 connections. Searched again it
took 5 s: the local index then knows when the post was made.

**What does the live board show?** In a terminal the program shows what is running at
the top and the messages below, as before. At the end the last picture and all messages
stay.

- **Sources:** `✓` found, `▸` running, `✗` nothing found, with result and time. For the
  direct search: the connections in use and articles per second.
- **Date lookup** (`Dates`), one line per group: `○` is a probe on its way, a bold
  yellow `┃` one of the two bounds the date lies between, a grey `│` a probe that was too
  far off. Below, the range between the bounds is zoomed, with each bound's date and its
  distance to the date looked for on the left and the right.
- **Search** (`Search`): the whole window over the full width. `╷` is a sample, `━` read,
  `·` not read yet, a green `█` part of the post, a green `▌` a sample that hit the post.
  `▲` marks where reading starts.
- **Post:** one box per file: green `■` complete, yellow `◧` partly, `□` not found yet.
  The boxes show the files of the post, not where they lie in the group.

Without the board (only the messages, line by line): `--plain`. It is also left out when
the output is not a terminal, and on Windows outside Windows Terminal.

**How long does the window stay open?** `success_wait` seconds after success (default 3),
`error_wait` after an error (default 10), both under `[general]`.

## Messages and what they mean

| Message | Meaning | What to do |
|---|---|---|
| `NZBIndex: nothing found` | The search engine does not know the post. Quite normal. | Nothing, the direct search takes over. |
| `No date in the link. Approximate posting date? …` | The link has no `d=`. | Enter a date, or wait (`date_prompt_seconds`, 60). |
| `No date: searching back from now` | No date entered: the last 72 hours are read. | For an older post: start again and enter a date. |
| `Local index: seen … in …` | The post name was seen before (by an earlier search): the direct search reads the hours around that time first. With several posts under the name, the one nearest the link's date. | – |
| `Local index: … none near the link's date` | The name is known, but from other days (a re-post): the link's window is searched. | – |
| `Not where the local index saw it: reading …` | The post was not at the known time: the link's normal window is read as well, without what was read already. | – |
| `Search order: … next (… articles)` | Which group is read next, and the size of its window. | – |
| `Searching alt.binaries.x: articles A to B (N), starting at C` | The window of this group in article numbers; C is the date of the link. | – |
| `Complete post found in …: skipping the remaining groups` | Done; the other groups are not read. | – |
| `Post found incomplete earlier: searching … only from … to …` | A group before had parts of the post; the next one is read only around their time. | – |
| `Direct search: 18/18 files, 5743/6130 segments (6.31 % missing)` | Found, but this server lacks parts. | Add a further server, or let the window be widened. |
| `Nothing found in the time window: searching one twice as wide` | Nothing found in the window; a twice as wide one is searched without asking. A post found incomplete is not searched wider (its other groups are read only ±1 h around it). | – |
| `Still nothing found. Search a window 4 times as wide?` | Nothing in the twice as wide window either. | Enter = yes, `n` or 10 s = no (then check the link's date, groups and header). |
| `… were read before: only the rest` | When widening, only what is new is read. | – |
| `Reading only around the files found before` | A further server reads only around the files already found. | – |
| `The NZB is probably incomplete` | Parts are missing, but fewer than `[check]` allows; par2 usually repairs that. | – |
| `only incomplete NZBs found: best from … with x/y files` | More is missing than `[check]` allows: nothing is delivered. | Try a further server, or relax the limits in `[check]`. |
| `no NZB found` | No source found anything. | Check header, groups and date of the link; otherwise send the debug log. |
| `The server of [directsearch] allowed only 8 of the 10 configured connections` | The server refused connections. | Normal while a program nzblnk-turbo does not know downloads; otherwise set `connections` to the number given. SABnzbd and NZBGet it pauses itself when it knows them ([more](#sabnzbd-or-nzbget-downloads-from-the-same-provider)). |
| `nntp: authentication failed` | User name or password is wrong. | Check `[directsearch]`. |
| `NZBGet: 401 Unauthorized: check username and password in [nzbget]` | NZBGet refused the login. | Check `username` and `password` under `[nzbget]` (NZBGet, Settings, Security). |
| `NZBKing refused the sign-in: check username and password in [nzbking]` | NZBKing refused the login. | Enter your (free) NZBKing account under `[nzbking]`. |
| `Easynews: 401 Unauthorized: check username and password in [easynews]` | Easynews refused the login. | Enter the login of the Easynews web search under `[easynews]`. |
| `unknown group …` / `nntp: no such group` | The server has no such group: a typo in the link, or the provider does not carry it. | – |
| `the link names no groups` | The direct search needs `g=` in the link, or an index that knows the header: it then searches in that index's groups. | – |
| `the link has 2 different headers (h=)` | The link holds several headers; the first one is searched. | See [links.md](links.md). |
| `[directsearch.x] is not in [sources] order: not used` | A further server is set up but not listed in `order`. | Add it to `[sources] order`. |

## Configuration examples

**Which example fits?** The examples show only the lines that matter; everything else
stays as it is in your configuration. A section such as `[sabnzbd]` exists only once: lines
from an example go into the section you already have.

| I want to … | Example |
|---|---|
| simply start, one Usenet server | [One server](#one-server-default) |
| send the NZB to SABnzbd on this machine | [SABnzbd on the same machine](#sabnzbd-on-the-same-machine) |
| use SABnzbd on a NAS, with HTTPS or behind a reverse proxy | [SABnzbd on a NAS](#sabnzbd-on-a-nas-or-behind-a-reverse-proxy) |
| send the NZB to NZBGet | [NZBGet as the target](#nzbget-as-the-target) |
| put the NZB into a folder SABnzbd/NZBGet watches | [Watched folder](#a-watched-folder) |
| set categories automatically by the title | [Categories](#categories) |
| choose the category myself for every link | [Category by hand](#choose-the-category-by-hand-for-every-link) |
| add a block account or a second provider | [A second server](#a-second-server-as-a-fallback-for-example-a-block-account), [Three servers](#three-servers) |
| use NZBKing | [NZBKing as a source](#nzbking-as-a-source) |
| use Easynews | [Easynews as a source](#easynews-as-a-source) |
| few connections or a slow line | [Small plan](#small-plan-or-slow-line) |
| often old posts or links without a date | [Old posts](#old-posts-and-links-without-a-date) |
| check "complete" more strictly or more loosely | [Check](#a-stricter-or-looser-check) |
| put parts from several sources together, or not | [Putting parts together](#putting-parts-together) |
| limit the disk space of the caches | [Caches](#limit-or-turn-off-the-caches) |
| keep the window open longer, always a debug log | [Window and log](#window-open-longer-always-a-debug-log) |

All settings with their defaults: [All settings](#all-settings).

### One server (default)

```ini
[sources]
order = "nzbindex, binsearch, directsearch"

[directsearch]
host = "news.example.com"
port = 563
ssl = true
username = "myname"
password = "secret"
connections = 20
```

The search engines are asked first, then the program searches the server itself. Keep
`connections` within your plan (a few less if another program downloads at the same time;
SABnzbd and NZBGet it pauses itself, see
[below](#sabnzbd-or-nzbget-downloads-from-the-same-provider)).

### A second server as a fallback (for example a block account)

```ini
[sources]
order = "nzbindex, binsearch, directsearch, directsearch.block"

[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"
connections = 20

[directsearch.block]
host = "news.other-provider.example"
username = "blockname"
password = "blocksecret"
connections = 10
```

The block server is only asked when nothing complete was found before. That saves the
block account's volume: a search reads only subjects, but every search counts.

### Three servers

```ini
[sources]
order = "nzbindex, binsearch, directsearch, directsearch.eu, directsearch.block"

[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"

[directsearch.eu]
host = "news-eu.example.org"
username = "secondname"
password = "secondsecret"
connections = 30

[directsearch.block]
host = "block.example.net"
username = "blockname"
password = "blocksecret"
connections = 8
hours = 24
```

### NZBKing as a source

```ini
[sources]
order = "nzbindex, binsearch, nzbking, directsearch"

[nzbking]
username = "name"
password = "secret"
```

NZBKing (nzbking.com) searches its own index of many years of posts. Searching is open
to all, its NZBs need a free account there: register on the site and enter it here. The
program signs in only when there is a post to download. When it finds several posts under
the header, it takes one from the groups of the link, complete ones before incomplete
ones, then the one closest to the date of the link (without a date the newest). It reads at
most 8 result pages of 25 posts. A post NZBKing knows only in part is completed by the next
sources, as with the others.

### Easynews as a source

```ini
[sources]
order = "nzbindex, binsearch, easynews, directsearch"

[easynews]
username = "name"
password = "secret"
```

Easynews searches its own index and builds the NZB itself; this needs the login of the
Easynews web search (some Usenet providers include it in their plan). When it finds
several posts, the program takes one from the groups of the link, complete ones before
incomplete ones, then the one closest to the date of the link (without a date the newest,
with `oldest_result = true` the oldest). When Easynews lacks files of the post, the
program goes on with the next source. `subject_search_only = true` searches the subject
only instead of the keywords. Taken over from nzb-monkey-go: `[EASYNEWS]`. Test results
and what the program does differently from nzb-monkey-go with Easynews:
[docs/easynews.md](easynews.md).

### Categories

```ini
[categories]
TV = "s\d{1,2}e\d{1,3}|\bs\d{2}\b|season|staffel"
Movies = "\b(19|20)\d{2}\b.*\b(480p|720p|1080p|2160p|uhd|bluray|web-?dl|webrip|dvdrip|remux)\b"
Music = "\b(flac|mp3|aac|320kbps|discography|diskografie|album|vinyl)\b"
Books = "\b(epub|mobi|azw3|ebook|audiobook|hörbuch|hoerbuch)\b"
Software = "\b(x64|x86|win(dows)?|macos|linux|iso|portable)\b"
```

A new configuration has exactly these suggestions, commented out (`#` in front): remove the
`#` and write the names as SABnzbd or NZBGet spell them. Coming from an older version, copy
them from here. Series come before films, as both carry `1080p` and the like.

The category goes to SABnzbd or NZBGet with the NZB (there it decides the folder and the
post-processing); the folder target puts the NZB into a sub-folder of that name with
`category_folder = true` under `[folder]`. The patterns are regular expressions, matched
against the title of the link, upper and lower case alike; the first one that matches
wins, the name is written as the target knows it. Without a match, the `category` of
`[sabnzbd]` or `[nzbget]` applies. For a single run: `--category Movies`. The window
names the category chosen and why.

**Choosing the category by hand:** with `choose_category = true` under `[general]` the
window shows, for every link, the categories set up in SABnzbd or NZBGet (for the folder
target: its sub-folders and the names of `[categories]`). The category of `[categories]`
is preselected (`<-`). Type its number or its name; `0` means none (the target's own
category applies). Enter, or no input within `choose_category_seconds` (default 20, `0` =
no limit), takes the preselected one, so the search never hangs. `--category` skips the
question. If the target cannot be reached, the program says so and takes the automatic
category.

Taken over from nzb-monkey-go: `[CATEGORIZER]` and `categorize = auto` or `manual`
(`manual` becomes `choose_category = true`, without a time limit as there).

### NZBGet as the target

```ini
[general]
target = nzbget

[nzbget]
host = "localhost"
port = 6789
# a user that may only add: AddUsername / AddPassword in NZBGet (Settings, Security)
username = "adder"
password = "your-add-password"
category = ""
add_paused = false
# -100 very low, -50 low, 0 normal, 50 high, 100 very high, 900 force
priority = 0

[directsearch]
host = "news.example.com"
username = "you"
password = "secret"
connections = 20
```

The extraction password of the link goes to NZBGet as well, as with SABnzbd. The same NZB
twice while the first is still queued: NZBGet keeps only the first one.

### Direct search only, no search engines

```ini
[sources]
order = "directsearch, directsearch.block"
```

### SABnzbd on the same machine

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

The API key is in SABnzbd under Config, General, Security ("API Key"). An empty
`category` means SABnzbd takes its default category, unless `[categories]` chooses
another. With `add_paused = true` the NZB is queued paused. The extraction password of the
link goes along by itself.

### SABnzbd on a NAS or behind a reverse proxy

```ini
[general]
target = sabnzbd

[sabnzbd]
host = "nas.local"
port = 9090
ssl = true
# the NAS's own (self-signed) certificate
skip_check = true
api_key = "0123456789abcdef0123456789abcdef"
# reached at https://nas.local:9090/sabnzbd/
basepath = "sabnzbd"
# only if the proxy also asks for a user name and password
basicauth_username = "proxyuser"
basicauth_password = "proxypass"
```

`ssl = true` when the address starts with `https://`. `skip_check = true` only for a
self-signed certificate in your own network. `basepath` is the part of the address after
the port, without slashes. "connection refused" mostly means a wrong port, or SABnzbd
accepts only the same machine (in SABnzbd: Config, General, "External internet access").

### A watched folder

```ini
[general]
target = folder

[folder]
# Linux/macOS: "/home/name/Downloads/nzb"   Windows: "D:\Usenet\watch"
path = "/home/name/Downloads/nzb"
category_folder = true
password_in_name = true
```

The NZB is named after the title of the link. SABnzbd and NZBGet can watch a folder and
fetch every new NZB themselves (SABnzbd: Config, Folders, "Watched Folder"; NZBGet:
Settings, Paths, `NzbDir`). With `password_in_name = true` the program appends the
extraction password as `{{password}}` to the file name, where both read it. With
`category_folder = true` the NZB goes into a sub-folder of its category
(`…/nzb/TV/Title.nzb`); SABnzbd gives the NZBs in sub-folders of its watched folder the
category of that name. On Windows put the path in quotes, backslashes as they are.

### SABnzbd or NZBGet downloads from the same provider

When the downloader downloads from the same provider as the direct search, both share the
plan's connections. So that the search is still fast and takes no connections from the
downloader, nzblnk-turbo pauses its downloads while it reads:

- **Before the direct search** it asks the downloader whether it downloads and how many
  connections it has at the same provider (the same host or the same domain, e.g.
  `news.example.com` and `eu.example.com`). If it downloads, it is paused with a timer:
  after 5 minutes it resumes by itself, even if nzblnk-turbo crashes. SABnzbd closes its
  connections at once, NZBGet after a few seconds.
- **After the search** it is resumed at once, but only a pause of nzblnk-turbo's own. If
  you paused or resumed by hand meanwhile, that stays. A pause by hand is told apart by
  having no timer.
- **The search engines** before pause nothing: only the direct search reads from the
  server.
- **The local index** never pauses the downloader, as its reads take hours. It takes only
  the connections the downloader leaves free.

With `pause_downloader = false` under `[general]` it does not pause, but takes only the
rest: if the downloader has 45 of 50 connections, nzblnk-turbo searches with 5.

With `target = sabnzbd` or `nzbget` there is nothing more to set. With a watched folder
(`target = folder`) it still needs access to the downloader:

```ini
[sabnzbd]
host = "localhost"
port = 8080
# the full API key (Config, General, Security), not the NZB key
api_key = "0123456789abcdef0123456789abcdef"
```

or for NZBGet `[nzbget]` with `host`, `port`, `username` and `password`. The NZB still
goes to the folder.

### Choose the category by hand for every link

```ini
[general]
choose_category = true
choose_category_seconds = 20

[categories]
TV = "s\d{1,2}e\d{1,3}|\bs\d{2}\b|season|staffel"
Movies = "\b(19|20)\d{2}\b.*\b(480p|720p|1080p|2160p|uhd|bluray|web-?dl|webrip|dvdrip|remux)\b"
```

Before the search the window then shows the categories of your SABnzbd or NZBGet, the
matching one of `[categories]` preselected:

```
   Category?
      1  movies  <-
      2  tv
      3  audio
      0  none (SABnzbd takes software)
   Number [Enter or 20 s = movies]:
```

Type a number or a name, `0` for none; Enter or 20 seconds without input takes the
preselected one. `[categories]` is not needed for this; without it nothing is preselected.

### Small plan or slow line

```ini
[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"
connections = 8
hours = 48
forward_hours = 48
```

Fewer connections make the direct search slower, not less reliable. A smaller time window
saves time only when the post is *not* found; with the right date in the link the post is
found quickly in a large window too. If another program downloads at the same time, leave it a
few connections (SABnzbd and NZBGet are paused for the search): when the server says "too many connections", the program waits and goes on
with those it has.

### Old posts and links without a date

```ini
[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"
hours = 96
forward_hours = 96
date_cache = true
header_index = true
```

The direct search finds old posts just as fast when the link has a date; the date cache
and the local index make the second search in the same group faster still. Without a
date the program asks for one for 60 seconds (`24.12.2019`, `2019-12-24`, `3d`); without an
answer it searches the last 72 hours. An approximate date is nearly always worth it:
searching an archive of years without one takes very long. When NZBIndex, Binsearch or
Easynews find part of the post, the program knows its date and reads only there.

### A stricter or looser check

```ini
[check]
max_missing_segments_percent = 0
max_missing_files = 0
```

The default is 1 % missing segments or 1 missing file: enough when there are enough par2
files. With `0` and `0` only an NZB without any gap counts as complete; the program then
searches on more often (further sources, further servers). Looser, say `5` and `3`, delivers
an NZB sooner that may then not be repairable.

### Putting parts together

```ini
[check]
merge = true
```

When, say, NZBIndex knows 120 of 125 files and Easynews the rest, the program puts both
together into one NZB (the default). It takes only what surely fits:

- **the same articles** (same message-id): gaps in a file are filled;
- **whole files of the same post** that one source lacks;
- a file of **another upload** (other message-ids) only whole, when it is more complete
  there; parts of two uploads are never mixed, as they need not cover the same bytes.

Nothing is put together when the finds are not of one post: another number of files,
another number of parts of a file, another file under the same number. The window then
shows only the better NZB, the log says why. The NZB names its sources ("Found by
NZBIndex + Easynews"). `merge = false` turns it off.

### Limit or turn off the caches

```ini
[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"
date_cache = true
header_index = true
```

The date cache is tiny (under 1 KB per group) and should stay on. The local index keeps,
for the names of the posts a search read, the group and the minute they were seen: 10
bytes a name, a few MB after many searches (folder `tiles` in the cache folder; an older
header index in the folder `headers` is taken over once and can then be deleted).
`header_index = false` stops adding names; searches do not get wrong, only slower when
repeated. The caches are in the cache folder
(`--paths` shows it) and may be deleted at any time.

### The local index in the browser

The menu entry **nzblnk-turbo open GUI** (Mac: **Open GUI**; up to 1.15 "nzblnk-turbo
index"; or `nzblnk-turbo --index`) opens **nzblnk GUI**, a
page in your browser with three tabs: Local Index, Jobs and Settings. The **Settings** tab
shows what the configuration says (servers, search, files; never logins or passwords), the
speed the index measured per server, hints where a setting would pay (such as
`index_chunk` for a server that answers old months slowly), buttons to open the
configuration and the logs, and a check for updates. Changes are made in the file; the
running index takes them at its next start.

The Local Index tab shows the local index: one row per group, the largest first, with its articles and the
space it takes now and about with every day read. Each month is a column of three small
squares (days 1–10, 11–20, 21–end): green where the days are read (dim: only some of the
days, or names from your searches only). Grey marks articles known on the server (there
could be data), black nothing known or read and nothing there. Click a
year in a row: its twelve months appear below side by side, each day a square, with the
buttons that read more from your news server (a day, a month, a year or all). The tab
**Jobs** lists the jobs: they run one after the other, can be moved up, paused (also all
at once: **pause all jobs**, which stays so after a restart) and what is done stays; above
them the headers read per second of the last 10 minutes. **✕ forget** takes a day or a
month out of the index again, as if never read (e.g. a day read by mistake); the names
from your searches stay. "add a group" offers the 50 largest groups of your server. The queue outlives a restart of
the index: jobs waiting and paused come back as they were, a running one waits again and
reads the days left. While a link is searched, the index
gives the search all but 2 connections. The page works only on this machine. Closing the
window of the index ends it; started again from the menu while it runs, it only opens the
page.

A click sets the selection, a second click takes it away; a year above the rows selects it
in all groups. Buttons
with 📥 read post names, buttons with 📅 only date points: "map months" finds where the
months start (article counts), "map days" makes a point every 3 hours of each day (for a group, "map all its days": every
year, a job per year). With
them the direct search finds its time window faster (in the median about 2 instead of 4
seconds per group); a month takes only a few seconds.

**▶ now** in the pipeline runs a waiting job at once (the running one is paused).

**Which names are kept:** a subject gives up to two names, the file name without its
ending and the title before it (without counters like `[01/14]`); each name is in the
index once a day, with the minute of its first article. A name is kept if it is seen at
least twice or in the first part of a file (`yEnc (1/68)`, `(1/1)` too: e-books and other
small files, files whose other parts are in other groups). Left out are subjects without a
counter seen only once, and the other parts of posts that give every article a new random
name. Known endings are cut (`.part01.rar`, `.vol01+02.par2`, `.vol01-03.par2`, `.7z.001`,
`.mkv`, …), and without one of them a last ending of 1 to 8 letters or digits
(`.lfNljNLV`, `.720p`), so that the files of a post share fewer names. A search cuts the
link's header the same way, and finds names older versions stored as well.

**Checking:** **🔎 check** (for a day, a month, a year or the whole group) reads three
samples of 3,000 lines of every day read (about 0.6 MB) and compares their names with the
index. A day missing more than 1 % of them (at least 3) is read again and replaced. This
brings days read by an older version up to date (up to 1.11.5, files of a single article,
such as e-books, were left out) and repairs reads that went wrong.

Date jobs run beside the reads on a sixth of the connections (2 to 8), with no read on
their server on all of them. Time, download and space on disk are in the buttons' tooltips
(hover over them). The direct search reads the hours the index has read
whole without the name last.

**Reading on a second server:** `index = true` in a `[directsearch.<name>]` section lets
that server read for the index too, with its own `connections`: jobs then run on both at
once (a month on one server, the next job on the other), as much faster as the provider's
connections allow. `index_budget_mb = 2000` stops it after that many MB in one run of the
index (for a plan with a quota; the job goes on on the first server). Date points belong
to a server's articles: "📅 dates on" at the top picks the server a date job runs on.
`index_from = 2023-09` gives this server the months from September 2023 on (and no earlier
ones): for a provider whose group overview reaches back only so far but comes faster. While
it reads another job, or once its budget is used up, a free server takes the next one rather
than wait. A read is tied to no server: the server shows only while it runs.

**Request size:** the index asks a server for 20,000 articles a request. Some providers
fetch old months from slow storage and answer much smaller requests faster:
`index_chunk = 5000` in that server's section (the first one's too) made such a server
read about 1.8 times as fast in a test. A server that answers quickly anyway gains
nothing, and below about 5,000 it can get slower. The index log shows the size with each
job.

```ini
[directsearch.second]
host = "news.other-provider.example"
username = "…"
password = "…"
connections = 40
index = true
index_budget_mb = 2000
index_from = 2023-09
```

### Window open longer, always a debug log

```ini
[general]
success_wait = 10
error_wait = 60
debug = true
```

`success_wait` and `error_wait` are the seconds the window stays open after success or an
error (`0` = closes at once). With `debug = true` every search writes a debug log to the
log folder, without passwords; handy to look into a long search later. The index then
writes one as well (`index-….log`): start, end and progress of each job, and refused
connections. When the server refuses connections (for instance because it still counts
those of an index that ended a moment ago), the job says "server allows only N connections
now"; it goes on with fewer and tries again.

## All settings

Key, default and meaning. A key missing in the file has its default. Text in quotes,
numbers and `true`/`false` without.

**`[general]`**

| Key | Default | Meaning |
|---|---|---|
| `target` | `folder` | where the NZB goes: `folder`, `sabnzbd` or `nzbget` |
| `success_wait` | `3` | seconds the window stays open after success |
| `error_wait` | `10` | … after an error |
| `debug` | `false` | every search writes a debug log (without passwords) |
| `choose_category` | `false` | offer the categories of the target for every link |
| `choose_category_seconds` | `20` | how long the choice waits before the preselected one applies (`0` = no limit) |
| `date_prompt_seconds` | `60` | how long to wait for a date when the link has none (`0` = do not ask); typing stops the clock |
| `found_log` | `false` | keep a local log of every request (see [Debug log and privacy](#debug-log-and-privacy)) |
| `pause_downloader` | `true` | pause SABnzbd/NZBGet while the direct search reads from the same provider ([more](#sabnzbd-or-nzbget-downloads-from-the-same-provider)); `false`: take only the free connections |

**`[folder]`** (for `target = folder`)

| Key | Default | Meaning |
|---|---|---|
| `path` | `~/Downloads/nzb` | folder for the NZB; made if missing |
| `category_folder` | `false` | a sub-folder per category |
| `password_in_name` | `true` | extraction password as `{{password}}` in the file name |

**`[sabnzbd]`** (for `target = sabnzbd`)

| Key | Default | Meaning |
|---|---|---|
| `host`, `port` | `localhost`, `8080` | address of SABnzbd |
| `ssl` | `false` | `https://` instead of `http://` |
| `skip_check` | `false` | do not verify the certificate (self-signed) |
| `api_key` | – | API key of SABnzbd (Config, General) |
| `basicauth_username`, `basicauth_password` | – | only behind a proxy that asks for a login |
| `basepath` | – | path after the port, for example `sabnzbd` |
| `category` | – | category when `[categories]` chooses none (empty = SABnzbd's own) |
| `add_paused` | `false` | add paused |

**`[nzbget]`** (for `target = nzbget`)

| Key | Default | Meaning |
|---|---|---|
| `host`, `port` | `localhost`, `6789` | address of NZBGet |
| `ssl`, `skip_check` | `false` | as for SABnzbd |
| `username`, `password` | – | `ControlUsername`/`ControlPassword`, or better `AddUsername`/`AddPassword` |
| `basepath` | – | path after the port |
| `category` | – | category when `[categories]` chooses none |
| `add_paused` | `false` | add paused |
| `priority` | `0` | -100 very low … 100 very high, 900 force |

**`[easynews]`** (for the source `easynews`)

| Key | Default | Meaning |
|---|---|---|
| `username`, `password` | – | login of the Easynews web search |
| `subject_search_only` | `false` | search the subject only, not the keywords |
| `oldest_result` | `false` | several posts, no date: the oldest instead of the newest |

**`[nzbking]`** (for the source `nzbking`)

| Key | Default | Meaning |
|---|---|---|
| `username`, `password` | – | your free account at nzbking.com |

**`[categories]`**: one line `Name = "pattern"` each, see [Categories](#categories).

**`[check]`**

| Key | Default | Meaning |
|---|---|---|
| `max_missing_segments_percent` | `1` | this many percent of the segments may be missing |
| `max_missing_files` | `1` | this many files may be missing |
| `enough_missing_segments_percent` | `0.5` | a post with every file, fewer percent of its segments missing and PAR2 volumes that repair them ends the search at once instead of reading the other groups for the last few segments (`0` = search on) |
| `merge` | `true` | put the parts of a post from several sources together |

**`[sources]`**

| Key | Default | Meaning |
|---|---|---|
| `order` | `nzbindex, binsearch, directsearch` | the sources in this order; also `nzbking`, `easynews` and further servers as `directsearch.<name>` |

**`[directsearch]`** and **`[directsearch.<name>]`** (Usenet servers)

| Key | Default | Meaning |
|---|---|---|
| `host`, `port` | –, `563` | the server of your provider |
| `ssl` | `true` | encrypted (port mostly 563); `false` mostly with port 119 |
| `username`, `password` | – | your login at the provider (*not* taken over by further servers) |
| `connections` | `20` | at most this many connections; no more than your plan allows |
| `hours`, `forward_hours` | `30`, `12` | hours before and after the date of the link (the old default of 72 and 72 is changed to 30 and 12 once; other values stay) |
| `date_cache` | `true` | remembers where each day starts in a group |
| `header_index` | `true` | adds the post names a search reads to the local index |
| `parallel_groups` | `true` | searches the groups of a link at the same time, sharing the connections (`false` = one after the other) |
| `index` | `true` in `[directsearch]`, else `false` | this server reads for the local index. The first server with `index = true` also maps the months and fetches the list of groups |
| `index_budget_mb` | `0` | the most MB this server reads for the index in one run of it (`0` = no limit) |
| `index_from` | – | month `YYYY-MM`: the index reads the months from this one on on this server, earlier ones never |
| `index_until` | – | month `YYYY-MM`: the index reads the months up to this one on this server, later ones never (another server reads them) |
| `index_chunk` | `20000` | articles one request of the index asks this server for; smaller (`5000`) can be much faster on a server that answers old months slowly. |
| `index_compress` | `true` | the index reads this server's headers compressed; `false` reads them plain: about 6.5 times the data but half the CPU a header. Worth it only on a very wide line next to the server (a data centre) when the cores are the limit |
| `index_renew_minutes` | `0` | the index closes a connection to this server after about this many minutes and opens a new one (`0` = never). Some servers serve a connection slower the longer it runs; with `3` such a server was nearly twice as fast in a test |
| `dates_as` | – | host whose date points this server uses (two host names of one provider with the same article numbers). Only so do two servers share date points: what the index finds counting alike by itself (from the article ranges and date points) it only notes in `dates/same-numbering.txt` and shows under Settings |

Every key means the same in every section. A further server takes from `[directsearch]`
only the connection and the search (`port`, `ssl`, `connections`, `hours`, `forward_hours`,
`date_cache`, `header_index`, `parallel_groups`), never `host`, the login, the `index…` keys and `dates_as`; see
[Several servers](#several-servers).

## Several servers

**How do I add a server?** A new section `[directsearch.<name>]`. You choose the name
after the dot (letters, digits, `-` and `_`), for example `block`, `eu`, `backup`. It shows
in the messages: "Searching Direct search (block) …". Any number of servers is possible.

**What goes into the section?** `host`, and usually `username` and `password`. Everything
else comes from `[directsearch]`: `port`, `ssl`, `connections`, `hours`, `forward_hours`,
`date_cache`, `header_index`, `parallel_groups`. Whatever the server needs differently
goes into its section. User name and password are deliberately *not* taken over: they
belong to each provider, and so do the `index…` keys and `dates_as`.

**Which server reads for the index?** Each one with `index = true`; `[directsearch]` does
unless it says otherwise. The order of the search does not matter here: `[directsearch]`
can be searched first and still read only old months (`index_until`) or nothing at all
(`index = false`) for the index. For example, a provider with a long retention reads up to
`index_until = 2023-08`, a fast second one from `index_from = 2023-09`.

**In which order are they searched?** In the order of `order` under `[sources]`. Every
further server has to be listed there, so you decide which server is asked first and which
only as a last resort. Without an `order`: the search engines, `directsearch`, then the
further servers in the order of the file.

**My second server is not used. Why?**
- It is not in `order`. The program then says at the start: "[directsearch.block] is not
  in [sources] order: not used".
- A server before it already found the complete post. Further servers are only asked
  while nothing complete has been found.
- A typo in the name: `order` names `directsearch.blok`, the section is
  `[directsearch.block]`. The program then reports "there is no section …" and does not
  start.

**How do I test a further server?** It is normally only asked when nothing complete was
found before, so try it alone:

```bash
nzblnk-turbo --sources directsearch.block --dry-run -s "<header>" -g alt.binaries.test -d 01.12.2026
```

`--sources` replaces the order for this one run, `--dry-run` only searches and neither
saves nor sends the NZB. If the server lacks parts, the result shows it (for example
"18/18 files, 5743/6130 segments"): it does not have the complete post.

**Are the servers searched at the same time?** No, one after the other. Each one gets its
own connections (`connections`), so no plan is exceeded.

**I clicked several links at once.** Each opens its own window. The other sources run in all
of them at once, but the direct searches on one server take turns: a window says "Waiting:
another nzblnk-turbo window searches this server (1 ahead)" and starts when the one before
has finished. So each search has all connections, and the server does not refuse any.

**Why is the second server often done in seconds?** When a source before it found part of
the post (another server, or NZBIndex or Binsearch with an incomplete NZB), the program
knows when the files were posted. The next server then reads only around that time (6
hours before and after) instead of the whole window around the date of the link. A link
without a date gets its date this way too, and the date prompt is skipped. If that finds
nothing complete either, the program offers, as usual, to search a window twice as large.

**What is saved in the end?** The best NZB of all sources: complete before incomplete,
then the one with the fewest missing parts. Parts from different servers are not (yet)
merged into one NZB.

**What about the date cache and the local index?** The date cache is kept per server (by
`host`), because article numbers differ between providers; two accounts with the same
provider and the same `host` share it, which is correct. The local index knows times, not
article numbers: it serves every server.

**The server reports too many connections.** At the end you see, for example: "The server
of [directsearch.block] allowed only 8 of the 10 configured connections". Set
`connections` in that very section to the number given.

## Debug log and privacy

**How do I get a debug log?** Run with `--debug`, or set `debug = true` under
`[general]`. The window shows the path of the log. More in [INSTALL.md](INSTALL.md#something-does-not-work).

**Are my credentials in the log?** No. Replaced with `***`: the user names and passwords
of all servers, the SABnzbd API key and Basic auth, user and password of NZBGet, NZBKing and Easynews, the extraction password of the link and
a title of its own, also URL-encoded, quoted or HTML-escaped. Header, groups, date and
server name stay, so a problem can be traced with the log. Values shorter than 3 characters
are not replaced, because that would break ordinary text.

**What is in `stats` in the cache folder?** Two files that stay on your computer:

- `widths.tsv` (always): one line per post found and group, with its time, segments, size,
  how long the upload took and how many articles of the group it spans, without names. The
  search is to learn from it how wide posts usually are in a group. It is cut to its newer
  half at 4 MB.
- `found.jsonl` (only with `found_log = true` under `[general]`, off by default): per
  request the link's header, groups and date, what was found (files, segments, GB, time and
  groups of the post), every source asked with its time and result, and the whole time,
  also when nothing was found. It shows later which groups and years take long. No title,
  no password.

Both can be deleted at any time.

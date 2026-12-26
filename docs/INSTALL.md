# Installing nzblnk-turbo

nzblnk-turbo opens NZBLNK links from the browser, finds the NZB and saves it to a folder
or hands it to SABnzbd or NZBGet. Installing it takes one step on every system. It replaces an
earlier nzblnk handler (such as nzb-monkey-go) and remembers it, so
`--uninstall` brings it back.

The first install also sets up the configuration. If nzb-monkey-go was configured before,
its server, SABnzbd, NZBGet and folder settings are taken over. The install looks in
`~/.config/nzb-monkey-go.conf` on Linux. On Windows and macOS it looks for `config.txt`
next to the old program (on Windows the one the nzblnk link opened until now, on macOS
`NZBMonkeyGo.app` in Applications). Otherwise a configuration with comments is written
for you to fill in. Its place is shown at the end of the install.

## Linux

```bash
tar xzf nzblnk-turbo_<version>_linux-amd64.tar.gz
cd nzblnk-turbo_<version>_linux-amd64
./nzblnk-turbo --install
```

The program is copied to `~/.local/bin/nzblnk-turbo` and registered as the handler of
`nzblnk:` links (desktop entry `nzblnk-turbo.desktop`, opened in a terminal window).
The application menu gets "nzblnk-turbo config", "nzblnk-turbo logs" and "nzblnk-turbo
uninstall". Use the `arm64` archive on a Raspberry Pi or another ARM machine.

## Windows

1. Unzip `nzblnk-turbo_<version>_windows-amd64.zip` ("Extract all") into a folder of
   your choice, for example `Documents\nzblnk-turbo`. Not into `C:\Program Files`: the
   program writes its files next to itself.
2. Double-click `nzblnk-turbo.exe` there.

As with nzb-monkey-go, the program stays where you put it, and everything it writes stays
in that folder: the configuration `nzblnk-turbo.conf` next to the program, the caches in
`cache`, the debug logs in `logs`. The double click registers it for `nzblnk:` links and
adds a Start menu folder "nzblnk-turbo" (nzblnk-turbo config, logs, uninstall) and an entry under
Installed apps, all for the current user only (no administrator rights needed). Moved
the folder? Double-click `nzblnk-turbo.exe` in its new place once more. Windows may warn
about an unknown publisher, because the program is not signed: choose "More info", then
"Run anyway". Opened straight from the zip file, Windows runs it from a temporary folder:
the program then stops and asks you to unzip it first.

Coming from version 1.2 or older (installed in `%LOCALAPPDATA%\Programs\nzblnk-turbo`,
configuration in `%AppData%\nzblnk-turbo`): the configuration and the earlier handler are
taken over, the old copy of the program is removed. The old caches in
`%LOCALAPPDATA%\nzblnk-turbo` are no longer used; delete them if you like.

## macOS

1. Open `nzblnk-turbo_<version>_macos-universal.dmg` (Apple silicon and Intel). It opens
   without a question. The same app also comes as `.zip`.
2. In the window that opens, drag `nzblnk-turbo` along the arrow onto `Applications`
   (when asked, replace an older copy), **before** opening
   it. Opened from the disk image or from Downloads, macOS runs it from a temporary copy
   that is gone later; the install then stops and asks you to move it first.
3. Open it from Applications. As it is not notarized by Apple, macOS refuses the first
   time after each download ("not opened",
   with "Move to Trash" and "Done"): choose **Done**. Then open System Settings,
   Privacy & Security, scroll down to the note about nzblnk-turbo, click **Open Anyway**
   and confirm. Open the app again and choose Open. (On macOS 14 and older, right-click,
   Open does the same.) Instead of this, `xattr -dr com.apple.quarantine
   /Applications/nzblnk-turbo.app` in Terminal removes the download mark.
4. macOS asks once whether nzblnk-turbo may control Terminal: allow it, as the app shows
   the search in a Terminal window. If you refused, allow it later in System Settings,
   Privacy & Security, Automation. A Terminal window then runs the install.

Opened again later, the app shows a small menu: open the configuration, open the logs,
set it up again (make it the handler of nzblnk links) or uninstall.

Links then open a Terminal window with the search. macOS has no single earlier handler
to restore: after `--uninstall`, or after deleting the app, macOS falls back to another
app that handles `nzblnk:` links, such as nzb-monkey-go.

## After the install

- Check the configuration file named at the end of the install, especially the server
  and the number of connections your Usenet plan allows.
- Click an NZBLNK link in the browser. The browser asks once whether it may open
  nzblnk-turbo.

## Something does not work?

Run with a debug log, then send the log file it names:

```bash
nzblnk-turbo --debug "nzblnk:?t=...&h=...&g=...&d=..."
```

or set `debug = true` in `[general]` of the configuration to get a log for every run
from the browser. The log holds no passwords: neither those of the server, SABnzbd, NZBGet and
the link, nor user names. A title of its own in the link (`t=`) is left out too, also in
the name of the saved NZB; a title that is part of the header adds nothing and stays.
The log holds the header, groups and date of the link, so the search can be repeated.
The last 10 logs are kept.

## Uninstall

```bash
nzblnk-turbo --uninstall
```

On Windows: "nzblnk-turbo uninstall" in the Start menu, or nzblnk-turbo under Installed
apps.

The earlier nzblnk handler comes back (on Windows with its icon), and the program is
removed. On Windows the Start menu folder and the entry under Installed apps go instead;
the program's folder stays, delete it by hand. If there was none, nzblnk-turbo's own entry is removed, but only while links
still open nzblnk-turbo: a handler another program set up in the meantime is left alone.
The configuration, the caches and the logs stay. Delete them by hand if you no longer
need them. The places are shown by `--uninstall`.

`--unregister` does the same for the handler, but keeps the program.

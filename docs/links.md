# NZBLNK links

How nzblnk-turbo reads an `nzblnk:` link. The [specification](https://nzblnk.info/) knows
`t` (title), `h` (header), `p` (password) and `g` (group, may be given more than once);
`d` (date) is a common addition.

- **Groups:** every `g=`, also several in one, divided by `,`, `;` or spaces; `a.b.` is
  short for `alt.binaries.`. Empty entries are skipped.
- **Date:** `DD.MM.YYYY` (that day, local time) or a Unix timestamp (exact). An unreadable
  date gives a warning, and the search runs without it (you are asked for one).
- **Scheme:** `nzblnk:` in any case (`NZBLNK:` works too).
- **No header:** the link is refused.

## More than one header

The specification says nothing about a second `h=`. nzblnk-turbo searches the **first**
one; if another `h=` differs from it, it warns: the link is probably broken, so check
it or ask whoever posted it.

Idea for later: search the headers one after another and keep every post found. Each
would need a file name of its own (two posts with the same title must not overwrite each
other), and the search takes as much longer as there are headers.

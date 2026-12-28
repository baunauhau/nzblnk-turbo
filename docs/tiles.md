# Tiles: the format of the local index

Status: draft of 28.12.2026, describing format version 2 as nzblnk-turbo writes it. The
words MUST and SHOULD are used as in RFC 2119.

A tile tells **where** (group) and **when** (minute) a post name was seen on Usenet. It
holds no message-ids, no subjects and no NZBs: only hashes of the normalised names. It
answers "when was X posted in G?" for a known X and cannot be browsed. It does not depend
on the news server: article dates are the same on every server, so a tile read on one
provider is valid for every other one.

nzblnk-turbo uses it before a direct search: a hit narrows the search window from hours to
the minute the post was seen, and also finds a repost or a link with a wrong date.

## 1. What a reader can rely on, and what it must do

- A hit is a hint, not a result. A reader MUST still build the NZB from a news server,
  and if the post is not found at the minute (± slack) a tile gives, it MUST search the
  window it would have searched without the tile. A wrong, old or forged tile then only
  costs time, never a wrong or missing result.
- A false hit (another name with the same 64-bit hash) has a probability of about
  N / 2^64 for N names in all tiles: 3 · 10^-9 for 50 billion names.
- A day marked as read (`days`, section 3) was read completely: if a name is not in a
  tile of that day, the post was not in that group on that day (as far as the reader's
  server had it).

## 2. Layout

```
<root>/<group>/<YYYY-MM>/<id>.tile
```

- `<group>` is the group name in lower case.
- `<YYYY-MM>` is the month (UTC).
- A month can have several **shards**: one per read (or other source). A reader MUST
  combine all shards of a month. Shards are never changed after they are written.
- `<id>` is the first 24 hex digits of the SHA-256 of the file's bytes. The same shard
  copied twice is the same file; merging two trees is copying files.

## 3. A shard file

```
NZBLNK-TILE 2\n
{"group":"…","month":"YYYY-MM","hash_bits":64,"days":…,"articles":…,"source":"…","slack_hours":…,"created":"…"}\n
<record><record>…
```

1. The magic line `NZBLNK-TILE 2` and a line feed. Another version number MUST be
   refused by a reader that does not know it.
2. The header: one line of JSON, then a line feed.

   | field | type | meaning |
   |---|---|---|
   | `group` | string | the group, lower case |
   | `month` | string | `YYYY-MM`, UTC |
   | `hash_bits` | int | valid top bits of each hash: 64, or 32 for shards converted from an older index (a hit on 32 bits is weak: another name may share them) |
   | `days` | uint64 | bit d−1 set = UTC day d of the month was read completely; 0 = not known |
   | `articles` | int | about how many articles the read covered (optional) |
   | `source` | string | how the shard came about: `crawl` (a read of whole days), `peer` (days read elsewhere and copied in), `search` (names a direct search saw), `import` (converted from an older index) |
   | `slack_hours` | float | the minutes may be off by up to this many hours (optional, 0 = exact) |
   | `created` | string | when the shard was written (RFC 3339) |

   Readers SHOULD ignore fields they do not know.
3. The records, 10 bytes each, big-endian, up to the end of the file:

   | bytes | content |
   |---|---|
   | 0–7 | the hash of the name (only the top `hash_bits` bits are valid, the rest is 0) |
   | 8–9 | the minute of the month: minutes since 00:00 UTC on day 1 (0 … 44,639) |

   Records are sorted by hash, then by minute, without duplicates, so a reader can find
   a hash by binary search. The same hash can appear with several minutes (a repost
   in the same month). A file whose record part is not a multiple of 10 bytes is broken
   and MUST be ignored.

## 4. Names and their hashes

The hash is FNV-1a 64 of the **key**: a name normalised to lower-case ASCII.

**Normalising:** bytes of 0x80 and above are dropped (so umlauts vanish: `Grüße` becomes
`gre`). Runs of space, tab, CR and LF become one space. ASCII letters become lower case.
Spaces at both ends are cut. A key shorter than 4 bytes is not used.

**A subject** (as read from the server) gives up to two keys:

- With a quoted file name (the first `"…"` with something in it):
  1. the file name with its known suffixes cut (`.part01.rar`, `.vol07+08.par2`,
     `.vol01-03.par2`, `.7z.001`, `.r00`, `.001`, `.par2`, `.rar`, `.nfo`, `.mkv`, …;
     repeatedly). If none was cut, one last ending of 1 to 8 ASCII letters or digits is
     cut instead (`.720p`, `.hbRejNER`; not `.H265-GRP`).
  2. the text before the quote, without file counters (`[01/14]`, `[1 of 3]`, `(1 of 14)`) and
     without the characters ` -[]` at both ends.
- Without a quoted name: the subject without segment counters (`(3/69)`), file counters
  and `yEnc`, trimmed of ` -`.

**A header** (from a link) is looked up under the keys of the header taken as a subject,
plus the header cut as a file name and the header cut only of known suffixes, where these
differ. So `Some.Movie.mkv` finds names stored with and without the `.mkv`.

**The rules are defined by the test vectors** in
[`internal/index/testdata/name-vectors.json`](../internal/index/testdata/name-vectors.json):
inputs, their keys and their hashes. The descriptions above only explain them. An
implementation MUST give the same keys and hashes for every vector. A change of the rules
changes the vectors and needs a new format version: tiles written under other rules find
fewer names.

## 5. Which names a writer keeps (informative)

Readers do not depend on this. It explains the sizes and why a name can be missing from
a day that was read.

nzblnk-turbo keeps a name when it is seen in two articles, or in the first segment of a
file (`(1/N)`: e-books and other small files, or files whose other parts went to other
groups). Names seen once within 2 million names in a row are dropped. Those are mostly
the random subjects of obfuscated posts, which would otherwise fill the tile. A kept name
is dated by its earliest article. Dates outside the month (posters' clocks) are moved to
its first or last minute.

That gives about 3 names per 1,000 articles, so 10 bytes × 0.003 per article. A month of a
group with 76 million articles takes about 4 MB.

## 6. Looking a header up

1. Compute the hashes of the header (section 4).
2. In each shard of the groups asked for, find the records with those hashes (on
   `hash_bits` bits). Each one gives a time: the month's start plus the minute, ± the
   shard's `slack_hours`.
3. Hits within a few hours of each other are one post. Of several posts, take the one
   nearest the link's date.
4. Search the news server around that time. If the post is not there, search as without
   the tile (section 1).

## 7. Not specified yet

- A package format for handing tiles to others: an archive per group and year, with a
  manifest (format version, group, the days read per month, the writer's version, SHA-256
  per file) and a signature, so that a reader trusts a key rather than a download.
- A Go module for reading and looking up, outside nzblnk-turbo's internal packages.

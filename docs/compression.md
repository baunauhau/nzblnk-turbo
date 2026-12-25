# Header compression

nzblnk-turbo reads the subject of every article in the search window, so how those
headers travel decides most of a search's time. This page lists the commands that ask a
server for headers, what each one sends back, how fast it was on a real server, and what
nzblnk-turbo uses.

All numbers: one large European provider, one connection, December 2026, 5 × 5,000
consecutive articles per command (25,000 articles), in two busy binary groups. They are
from a probe that sends each command for the same ranges one after another.

## The commands

| Command | Sends | Standard |
|---|---|---|
| `XHDR Subject a-b` | one line per article: number and subject | RFC 2980 (as `HDR` in RFC 3977) |
| `XOVER a-b` | the overview line: number, subject, from, date, message-id, references, bytes, lines (and Xref) | RFC 2980 (as `OVER` in RFC 3977) |
| `XFEATURE COMPRESS GZIP` | switches the connection on: every later multi-line answer comes as a zlib stream, marked `[COMPRESS=GZIP]` in its status line, then a plain `.` | none (Giganews and others) |
| `XFEATURE COMPRESS GZIP TERMINATOR` | as above, but the final `.` is inside the stream, so the stream is self-delimiting | none |
| `XZHDR Subject a-b` | `XHDR` compressed, for this one answer | none |
| `XZVER a-b` | `XOVER` compressed, for this one answer | none |
| `COMPRESS DEFLATE` | the whole connection compressed both ways | RFC 8054, rarely offered |

`XZHDR` and `XZVER` exist in two formats:

- **zlib** (also called the Diablo format): a zlib stream that holds the lines and the
  final `.\r\n`, the same bytes as `XFEATURE COMPRESS GZIP TERMINATOR` gives.
- **yEnc** (documented by Astraweb): the lines as raw deflate, yEnc encoded between an
  `=ybegin` and an `=yend` line (with the CRC32 of the deflate bytes), then the plain `.`.
  A large answer comes in several such blocks, each its own deflate stream with its own
  CRC (the second server below: one block per 10,000 articles).

The name says GZIP, but all of these are zlib or raw deflate streams; none is gzip.

## Measured

alt.binaries.test, 25,000 articles:

| Command | Received | Time | Compression |
|---|---|---|---|
| `XHDR Subject`, plain | 1.87 MB | 3.50 s | – |
| `XHDR Subject` after `XFEATURE … TERMINATOR` | 0.51 MB | 0.39 s | 3.7× |
| `XZHDR Subject` | 0.51 MB | 0.34 s | 3.7× |
| `XOVER`, plain | 6.31 MB | 12.6 s | – |
| `XOVER` after `XFEATURE … TERMINATOR` | 1.49 MB | 0.41 s | 4.2× |
| `XZVER` | 1.49 MB | 0.40 s | 4.2× |

A second busy group gave the same picture with less compression (2.3× for subjects, 2.8×
for overviews: more random, obfuscated subjects).

What it shows:

- **Compressed is 9 to 30 times faster, although it is only 3 to 4 times smaller.** The
  plain answers are slow on the server's side (about 0.5 s per 5,000 subjects, 2.5 s per
  5,000 overviews), the compressed ones are not.
- **On this server `XZHDR`/`XZVER` and `XFEATURE` send byte-identical streams** (zlib
  format, `[COMPRESS=GZIP]` in the status line even for `XZHDR`/`XZVER`). They only
  differ in how compression is switched on.
- **Subjects instead of overviews: about 3 times less data**, compressed or not (0.51 vs
  1.49 MB). For 5,000-article requests both took about the same time, because the
  answers are small and the time per request dominates. In a real search, all
  connections stream pipelined requests at once, the line is the limit, and three
  times less data is three times less waiting: a group with 12 million new articles a
  day sends about 245 MB of compressed subjects per day of window, but about 720 MB of
  compressed overviews. nzblnk-turbo therefore reads only subjects and asks for
  overviews only for the articles of a post it found.

## Under search-like load

Same provider, 100 Mbit/s line, alt.binaries.test, chunks of 5,000 articles, two
pipelined requests per connection, as a search reads.

**Data the server had just read (warm), 40 connections, 1 million articles each:**

| Command | Received | Time |
|---|---|---|
| `XHDR Subject`, plain | 65 MB | 5.3 s (line full) |
| `XHDR Subject` after `XFEATURE … TERMINATOR` | 19 MB | **1.7 s** |
| `XZHDR Subject` | 19 MB | 2.1 s |
| `XOVER`, plain | 251 MB | 20.0 s (line full) |
| `XOVER` after `XFEATURE … TERMINATOR` | 61 MB | 5.3 s (line full) |
| `XZVER` | 61 MB | 5.0 s (line full) |

**Data the server had not touched for a while (cold), all six variants at once on
interleaved chunks of the same range (7 connections each, 200,000 articles per variant,
3 rounds on different ranges), time per chunk:**

| Command | Received | Median | 90 % within |
|---|---|---|---|
| `XHDR Subject`, plain | 15.6 MB | 1.6–3.5 s | 2.5–19 s |
| `XHDR Subject` after `XFEATURE … TERMINATOR` | 2.8 MB | 1.7–2.4 s | 3.1–16 s |
| `XZHDR Subject` | 2.8 MB | 1.1–3.2 s | 3.1–16 s |
| `XOVER`, plain | 53 MB | 5.2–6.0 s | 5.6–21 s |
| `XOVER` after `XFEATURE … TERMINATOR` | 10.9 MB | 1.6–2.8 s | 2.7–25 s |
| `XZVER` | 10.9 MB | 1.4–3.2 s | 2.3–25 s |

What it shows:

- **Cold, the server is the limit, not the line:** about 1.5–3 s per chunk for every
  compressed variant, subjects or overviews alike, and some chunks take 10–30 s (the same
  stalls hit all variants of a round). Re-sending slow chunks on idle connections, as the
  search does, matters more there than the format.
- **Warm, the line is the limit:** compressed subjects need a third of the time of
  compressed overviews, and a twelfth of plain overviews.
- **Subjects never lose:** they cost the server the same time per chunk as overviews and
  bring 3–4 times less data. Plain `XOVER` is the slowest everywhere.
- **`XFEATURE` and `XZHDR`/`XZVER` are equal** (identical bytes, no consistent difference
  in time). An earlier run with the variants one after another on separate ranges had
  suggested otherwise; with them side by side on the same data the difference vanished,
  so that was the server's load and the age of the ranges.

## A second server: yEnc format, no 4,096-byte bug

A second provider with its own backend (`IMPLEMENTATION nntpd` in `CAPABILITIES`) refuses
`XFEATURE COMPRESS` (`500 Unsupported command.`) and offers `XZHDR` and `XZVER` in the
**yEnc format**. nzblnk-turbo switches to them by itself there; its answers were line for
line the same as plain `XHDR`/`XOVER` (8 ranges of 5,000, and pipelined).

- Compression 3.6× for subjects, 3.7× for overviews (alt.binaries.test).
- Plain answers are not slow there: 0.2–0.3 s per 5,000 articles, compressed or not.
  Compression saves line, not server time.
- **No 4,096-byte bug:** 12 of 12 ranges whose content is an exact multiple of 4,096
  bytes (with and without the final `.` counted) came back complete.
- **Blocks of 10,000 articles:** an answer for 20,000 articles holds two `=ybegin` ..
  `=yend` blocks before the `.`. nzblnk-turbo asks for 5,000 at a time and so never met
  them at first; it reads any number of blocks since 1.0.3 (ranges of 25,000 checked: the
  same lines as plain).

Under load (100 Mbit/s line, 40 connections, 1 million articles per command, each on its
own range):

| Command | Received | Time |
|---|---|---|
| `XHDR Subject`, plain | 68.6 MB | 9.0 s |
| **`XZHDR Subject`** | 18.5 MB | **4.0 s** |
| `XOVER`, plain | 234.9 MB | 21.7 s (line nearly full) |
| `XZVER` | 58.2 MB | 6.9 s |

All four at once on interleaved chunks (10 connections each, 120,000 articles per
command, two rounds) gave medians per chunk of 1.7–2.0 s for `XZHDR` against 2.6–3.7 s
for the others. So the order is the same as on the first server: compressed subjects,
then compressed overviews, then plain subjects, then plain overviews.

## What nzblnk-turbo uses

1. `XFEATURE COMPRESS GZIP TERMINATOR` at login. With it, every `XHDR`/`XOVER` comes
   compressed and self-delimiting.
2. If the server refuses it, `CAPABILITIES` is asked: if it lists `XZHDR` and/or `XZVER`,
   those are used instead of `XHDR Subject` and `XOVER` (in either format; the format is
   recognised from the first bytes of each answer).
3. Otherwise plain `XHDR`/`XOVER`.

Plain `XFEATURE COMPRESS GZIP` without `TERMINATOR` is not used: on the measured server
some of its streams are cut (see below), and without the terminator inside the stream
that cannot be told from a complete answer reliably.

## The 4,096-byte bug

On the measured server, a compressed answer whose uncompressed content is an exact
multiple of 4,096 bytes is never finished: the server compresses in 4 KiB blocks and
loses the last one, then goes on with the next command as if the answer were complete.
The client gets the first part of the lines and then nothing more.

- It affects `XFEATURE` (with and without `TERMINATOR`), `XZHDR` and `XZVER` alike: the
  same range gives the same cut bytes with each of them, with or without `XFEATURE` on
  the connection. Predicted from the plain answer sizes and checked: 7 of 7 ranges cut; the same
  ranges one article longer, and ranges whose size misses the rule, came back complete.
- About 1 in 4,096 compressed answers is hit.
- It is a server bug, not a different reading of the protocol: the missing lines are not
  in the bytes sent at all, and waiting longer brings nothing.

nzblnk-turbo sends a `DATE` after every compressed request. If `DATE`'s answer arrives
while the stream is still open, the answer was cut: the lines so far are kept and the
rest is asked for again (a different length, so a different answer size), or, if nothing
came, the range is split in two.

## Which server software

The server answers `400 Unrecognized command`, `412 No Group Selected` and
`100 Legal Commands`, and offers `XFEATURE`, `XZHDR` and `XZVER`. The open-source Diablo
reader (`dreaderd`) answers `500 What?` and `412 Not in a newsgroup` and has none of
these commands. So the server is not Diablo, although its `XZVER` uses the format named
after it; its software is not public.

## Tests

`internal/nntp/xz_test.go` runs the fallback against the fake server in both formats:
same lines as plain `XHDR`/`XOVER`, cut answers recognised and completed (single and
pipelined; in yEnc also in the middle of a line and between blocks), the connection still
in sync afterwards. `internal/testkit` can play a server that refuses `XFEATURE` and offers
`XZHDR`/`XZVER` (`Options.XZ = "zlib"` or `"yenc"`, `Options.YEncBlock` for blocks).
Both formats were also checked against real servers (zlib: the first provider, yEnc: the
second).

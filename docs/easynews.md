# Easynews: what we found and how nzblnk-turbo deals with it

Easynews is a Usenet provider with its own web search over the files it keeps. Some other
providers include its web search login in their plans. nzb-monkey-go had it as a search
engine; nzblnk-turbo 1.6.0 has it again as the source `easynews`. This page sums up what the
tests in December 2026 showed, and what the program does about it.

## How it works

1. **Search:** one request to the Easynews web search with the header of the link (as
   keywords, or only in the subject with `subject_search_only = true`), with the login
   as HTTP Basic auth. Easynews answers with JSON: **one row per file**, at most 1,000
   rows, newest first. Every row has the subject, the groups, the time of the post, a set
   id (the files Easynews thinks belong together) and a signature.
2. **Choice of a post:** the program groups the rows by set and takes one set (see
   below).
3. **NZB:** a second request sends the files of that set (hash, signature, name,
   extension, as nzb-monkey-go did) and gets the NZB, which Easynews builds itself.
4. **Check:** the NZB goes through the same completeness check as any other source. If
   files or segments are missing, the search goes on with the next source.

## Test results

The benchmark posts of the README and the FAQ, each searched once with the header, the
groups and the date of its link (26 December 2026):

| Post | Easynews | Time | Compared with the NZB of the direct search |
|---|---|---|---|
| ~107 MB, December 2026 | 13 files, 275 segments | 0.9–1.4 s | identical |
| ~140 MB, December 2026 | not found | 0.5 s | |
| ~137 MB, December 2026 (searched early) | not found | 0.6 s | |
| ~16 GB, December 2026 | 73 files, 21,892 segments | 3.9 s | 1 whole file missing (the direct search has 74 of 75) |
| ~100 GB, December 2026 | 309 files, 249,041 segments | 23 s | 4 whole files of 313 missing |
| ~10 GB, 2020 | 105 files, 25,117 segments | 4.6 s | (no NZB to compare); 8 sets in the answer, see below |
| ~2.6 GB, 2019 | 23 files, 6,551 segments | 1.6 s | (no NZB to compare) |
| ~7.8 GB, 2021 | 84 files, 19,569 segments | 3.0 s | identical |
| ~7.6 GB, 2017 | not found | 0.5 s | the first try ended in a TLS handshake timeout |
| 2022, post A | 87 files, 20,336 segments | 10 s | (no NZB to compare) |
| 2022, post B | not found | 1.6 s | |
| 2022, the probing outlier of the FAQ | 48 files, 8,790 segments | 3.1 s | (no NZB to compare) |

8 of 12 posts found, in 1–23 seconds; 2 of them identical with the direct search, 2 with
whole files missing. A test through the finished program (Easynews as the only source,
folder target with a category): 105/105 files, 0.00 % missing, 2.6 s.

## What we found, and the workarounds

**Several posts in one answer.** The header of an obfuscated post is unique, but Easynews
searches keywords: for the post from 2020 it answered 113 files in 8 sets, 105 of them the
post, the rest single files of other posts. nzb-monkey-go takes the set of the newest file:
here a set of 2 files that do not belong to the post. nzblnk-turbo chooses:

1. sets with a file in a group of the link first (if none has, all sets);
2. complete sets before incomplete ones: complete means all `[n/N]` of the subjects are
   there (Easynews lists one row per file, so it counts files, not segments);
3. then the set closest to the date of the link (a whole day counts from its middle);
   without a date the newest, or the oldest with `oldest_result = true`;
4. if no set is complete, the largest part first.

**Whole files missing.** For two large posts Easynews does not have every file (4 of 313,
1 of 75). The segments of the files it has are all there. The completeness check notices
this, the NZB is kept as a fallback and the next source (usually the direct search) is
tried. The best NZB of all sources is used in the end.

**No dates in the NZB.** Easynews writes `date=""` for every file. When a source finds
only part of a post, nzblnk-turbo uses the dates of its files to let the direct search read
only around them (±6 hours), and a link without a date gets that date: much faster than
reading days or years. Without dates this did not work for Easynews. Workaround: the
program fills in the dates from the times of the search answer (by subject, else the
earliest time of the post). For the ~100 GB post all 309 files got a date, within three
hours on the day of the link.

**Subjects HTML-escaped.** The search answer has `&quot;` and the like in the subjects;
they are unescaped before the `[n/N]` count and before the dates are matched.

**Not every post is there.** 4 of the 12 test posts were not found, some of them recent.
Then the program goes on with the next source; nothing to do here.

**At most 1,000 files per answer.** Only the first page is read (as in nzb-monkey-go). A
post with more than 1,000 files, or a header that matches many posts, may not be complete
in the answer; the completeness check then sends the search to the next source.

**Time limits.** One search timed out at the TLS handshake (the next try worked). The
requests have the same limits as NZBIndex and Binsearch: the answer must start within 30
seconds, then it is cut only after 30 seconds without data. There is no retry: the next
source is tried.

**Wrong login.** Easynews answers 401; the program says
`Easynews: 401 Unauthorized: check username and password in [easynews]`. User name and
password are masked in the logs like all other credentials.

## Configuration

```ini
[sources]
order = "nzbindex, binsearch, easynews, directsearch"

[easynews]
username = "name"
password = "secret"
# only in the subject, not in the keywords
subject_search_only = false
# several posts and no date in the link: the oldest instead of the newest
oldest_result = false
```

Taken over from nzb-monkey-go with `--import`: `[EASYNEWS]` and the position of easynews in
`[SEARCHENGINES]`; without a login it is dropped from the sources, with a note.

## Testing it yourself

The tests use a fake Easynews. A live test with your own login reads it from a file and
never prints it:

```bash
NZBLNK_EASYNEWS=path/to/file.conf NZBLNK_EASYNEWS_HEADER="the header" \
NZBLNK_EASYNEWS_GROUPS="alt.binaries.example" NZBLNK_EASYNEWS_DATE=24.12.2026 \
go test -run EasynewsLive -v ./internal/engines/
```

The file needs an `[easynews]` section with `username = "…"` and `password = "…"`;
`NZBLNK_EASYNEWS_OUT=file.nzb` also writes the NZB.

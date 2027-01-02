package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Text returns c as a commented configuration file.
func (c Config) Text() string {
	q := func(s string) string { return `"` + s + `"` } // raw, see parseINI
	b := func(v bool) string { return strconv.FormatBool(v) }
	return fmt.Sprintf(`# nzblnk-turbo configuration

[general]
# Where the NZB goes: folder, sabnzbd or nzbget
target = %s
# Seconds the window stays open after success / after an error
success_wait = %d
error_wait = %d
# Write a debug log for every run (no passwords in it)
debug = %s
# Keep a log of every request in the cache folder (stats/found.jsonl: header, groups, date,
# size of the post, how long the search took). Only on this computer, for tuning the search
found_log = %s
# While a direct search reads from the news server SABnzbd or NZBGet downloads from, pause
# its downloads (resumed right after the search, or by the downloader itself after 5 min).
# false: the search uses only the connections the downloader leaves free. With target =
# folder this needs [sabnzbd] api_key (or [nzbget] username) of the downloader watching it
pause_downloader = %s
# Ask for the category on every link: the categories of SABnzbd or NZBGet (of the folder
# target: its sub-folders), the one of [categories] preselected
choose_category = %s
# Seconds before the preselected category is taken without an answer (0 = wait)
choose_category_seconds = %d
# Seconds to wait for a date when a link has none (0 = do not ask); typing stops the clock
date_prompt_seconds = %d

[folder]
path = %s
# A sub-folder per category
category_folder = %s
# Append {{password}} to the file name (SABnzbd and NZBGet read it from there)
password_in_name = %s

[sabnzbd]
host = %s
port = %d
ssl = %s
# Do not verify the TLS certificate (self-signed)
skip_check = %s
api_key = %s
basicauth_username = %s
basicauth_password = %s
basepath = %s
category = %s
add_paused = %s

[nzbget]
host = %s
port = %d
ssl = %s
# Do not verify the TLS certificate (self-signed)
skip_check = %s
# NZBGet's ControlUsername/ControlPassword; a user that may only add (AddUsername,
# AddPassword in NZBGet's settings, Security) is enough and safer
username = %s
password = %s
basepath = %s
category = %s
add_paused = %s
# -100 very low, -50 low, 0 normal, 50 high, 100 very high, 900 force
priority = %d

[easynews]
# The login of the Easynews web search; to use it, add easynews to [sources] order
username = %s
password = %s
# Search the subjects only, not the keywords (finds fewer obfuscated posts)
subject_search_only = %s
# Several posts and no date in the link: take the oldest instead of the newest
oldest_result = %s

[nzbking]
# A free account at nzbking.com (its NZBs need a sign-in); to use it, add nzbking to
# [sources] order
username = %s
password = %s

[categories]
# The category for the target, chosen by the title of the link: the first pattern that
# matches wins (a regular expression, upper and lower case alike). Without a match, the
# category of [sabnzbd] or [nzbget] is used; --category gives one for a single run. The
# folder target puts the NZB into a sub-folder of that name with category_folder = true.
%s
[check]
# An NZB counts as complete with at most this much missing
max_missing_segments_percent = %s
max_missing_files = %d
# A post with every file and fewer than this many percent of its segments missing, whose
# PAR2 volumes repair them, ends the search at once instead of reading the other groups
# for the last few segments (0 = search on for a complete one)
enough_missing_segments_percent = %s
# Several sources found parts of a post: put them together into one NZB (only the same
# articles, or whole files of the same post; parts of two uploads are never mixed)
merge = %s

[sources]
# Tried in this order until a complete NZB is found: nzbindex, binsearch, nzbking, easynews, directsearch,
# and further servers as directsearch.<name> (see [directsearch.<name>] below)
order = %s

[directsearch]
host = %s
port = %d
ssl = %s
username = %s
password = %s
connections = %d
# Searched before and after the date of the link
hours = %d
forward_hours = %d
# Remember article numbers per day, and where and when post names were seen (the local
# index): faster next time
date_cache = %s
header_index = %s
# Search the groups of a link at the same time, sharing the connections (false: one after
# the other)
parallel_groups = %s
%s%s`, q(c.General.Target), c.General.SuccessWait, c.General.ErrorWait, b(c.General.Debug), b(c.General.FoundLog), b(c.General.PauseDownloader),
		b(c.General.ChooseCategory), c.General.ChooseSeconds, c.General.DateSeconds,
		q(c.Folder.Path), b(c.Folder.CategoryFolder), b(c.Folder.PasswordInName),
		q(c.SABnzbd.Host), c.SABnzbd.Port, b(c.SABnzbd.SSL), b(c.SABnzbd.SkipCheck), q(c.SABnzbd.APIKey),
		q(c.SABnzbd.BasicAuthUser), q(c.SABnzbd.BasicAuthPass), q(c.SABnzbd.BasePath), q(c.SABnzbd.Category), b(c.SABnzbd.AddPaused),
		q(c.NZBGet.Host), c.NZBGet.Port, b(c.NZBGet.SSL), b(c.NZBGet.SkipCheck), q(c.NZBGet.Username), q(c.NZBGet.Password),
		q(c.NZBGet.BasePath), q(c.NZBGet.Category), b(c.NZBGet.AddPaused), c.NZBGet.Priority,
		q(c.Easynews.Username), q(c.Easynews.Password), b(c.Easynews.SubjectOnly), b(c.Easynews.Oldest),
		q(c.NZBKing.Username), q(c.NZBKing.Password),
		c.categoriesText(),
		strconv.FormatFloat(c.Check.MaxMissingSegmentsPercent, 'f', -1, 64), c.Check.MaxMissingFiles,
		strconv.FormatFloat(c.Check.EnoughMissingPercent, 'f', -1, 64), b(c.Check.Merge),
		q(strings.Join(c.Sources, ", ")),
		q(c.DirectSearch.Host), c.DirectSearch.Port, b(c.DirectSearch.SSL), q(c.DirectSearch.Username), q(c.DirectSearch.Password),
		c.DirectSearch.Connections, c.DirectSearch.Hours, c.DirectSearch.ForwardHours,
		b(c.DirectSearch.DateCache), b(c.DirectSearch.HeaderIndex), b(c.DirectSearch.ParallelGroups),
		c.DirectSearch.indexText(true), c.moreServersText())
}

// categoriesText: the categories, or commented examples when there are none.
func (c Config) categoriesText() string {
	if len(c.Categories) == 0 {
		return categorySuggestions
	}
	var b strings.Builder
	for _, cat := range c.Categories {
		fmt.Fprintf(&b, "%s = \"%s\"\n", cat.Name, cat.Pattern)
	}
	return b.String()
}

// moreServersText: the further servers, or a commented example when there are none.
func (c Config) moreServersText() string {
	if len(c.MoreServers) == 0 {
		return `
# A further server (for example a block account): searched only when the sources before
# it found no complete NZB. Remove the # signs, choose a name after "directsearch." and
# add it to [sources] order, for example: order = "nzbindex, binsearch, directsearch,
# directsearch.block". Keys it leaves out come from [directsearch] (not host and login).
# Any number of servers, each with a name of its own. Examples:
# https://github.com/baunauhau/nzblnk-turbo/blob/main/docs/FAQ.en.md (Deutsch: FAQ.md)
#[directsearch.block]
#host = "news.other-provider.example"
#username = ""
#password = ""
#connections = 10
`
	}
	q := func(s string) string { return `"` + s + `"` }
	var b strings.Builder
	for _, d := range c.MoreServers {
		fmt.Fprintf(&b, "\n# searched only when the sources before it found no complete NZB\n[%s]\n", d.Source)
		fmt.Fprintf(&b, "host = %s\nport = %d\nssl = %t\nusername = %s\npassword = %s\nconnections = %d\n",
			q(d.Host), d.Port, d.SSL, q(d.Username), q(d.Password), d.Connections)
		fmt.Fprintf(&b, "hours = %d\nforward_hours = %d\ndate_cache = %t\nheader_index = %t\nparallel_groups = %t\n",
			d.Hours, d.ForwardHours, d.DateCache, d.HeaderIndex, d.ParallelGroups)
		b.WriteString(d.indexText(false))
	}
	return b.String()
}

// indexText: the server's index keys (each server's own, the same in every section); main:
// it is [directsearch], where index is on unless it says otherwise.
func (d DirectSearch) indexText(main bool) string {
	var b strings.Builder
	if !d.Index {
		if main {
			b.WriteString("index = false\n")
		}
	} else {
		if !main {
			b.WriteString("index = true\n")
		}
		if d.IndexBudgetMB > 0 || !main {
			fmt.Fprintf(&b, "index_budget_mb = %d\n", d.IndexBudgetMB)
		}
		if d.IndexFrom != "" {
			fmt.Fprintf(&b, "index_from = %s\n", d.IndexFrom)
		}
		if d.IndexUntil != "" {
			fmt.Fprintf(&b, "index_until = %s\n", d.IndexUntil)
		}
		if d.IndexChunk > 0 {
			fmt.Fprintf(&b, "index_chunk = %d\n", d.IndexChunk)
		}
		if !d.IndexCompress {
			b.WriteString("index_compress = false\n")
		}
		if d.IndexRenewMinutes > 0 {
			fmt.Fprintf(&b, "index_renew_minutes = %d\n", d.IndexRenewMinutes)
		}
	}
	if d.DatesAs != "" {
		fmt.Fprintf(&b, "dates_as = \"%s\"\n", d.DatesAs)
	}
	return b.String()
}

// Write saves c to path (0600: it holds passwords); an existing file is not overwritten.
func (c Config) Write(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(c.Text()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// categorySuggestions: the [categories] of a new configuration, all off. Series come before
// films, as both carry 1080p and the like.
const categorySuggestions = `# Suggestions, off: remove the # in front of those you want, and write the names as
# SABnzbd or NZBGet spell them (Settings, Categories).
# TV = "s\d{1,2}e\d{1,3}|\bs\d{2}\b|season|staffel"
# Movies = "\b(19|20)\d{2}\b.*\b(480p|720p|1080p|2160p|uhd|bluray|web-?dl|webrip|dvdrip|remux)\b"
# Music = "\b(flac|mp3|aac|320kbps|discography|diskografie|album|vinyl)\b"
# Books = "\b(epub|mobi|azw3|ebook|audiobook|hörbuch|hoerbuch)\b"
# Software = "\b(x64|x86|win(dows)?|macos|linux|iso|portable)\b"
`

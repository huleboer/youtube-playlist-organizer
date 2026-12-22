package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

type planLine struct {
	Target  string
	VideoID string
}

func (a *App) cmdPlan(args []string) error {
	fl := flag.NewFlagSet("plan", flag.ExitOnError)
	var o planOpts
	fl.StringVar(&o.By, "by", "month", "how to pick the target playlist: month | ai | ai-and-month (topic playlists plus a month playlist) | month-ai | none (leave targets empty)")
	fl.StringVar(&o.Source, "source", "WL", "source list: WL or a playlist ID that was imported")
	out := fl.String("o", "plan.tsv", "plan file to write")
	fl.StringVar(&o.Date, "date", "added", "date used for {yy}-{mm}: added (to Watch Later; Takeout, else first import) | published")
	fl.BoolVar(&o.NewestFirst, "newest-first", false, "order videos newest first inside each playlist")
	fl.BoolVar(&o.IncludeCopied, "include-copied", false, "also plan videos that ytorg has already copied somewhere")
	fl.BoolVar(&o.Reclassify, "reclassify", false, "ask the AI again even for videos it has already classified")
	fl.IntVar(&o.Limit, "limit", 0, "plan at most this many videos (0 = all), e.g. to try the AI on a few first")
	fl.Parse(args)

	rows, err := a.buildPlan(o)
	if err != nil || len(rows) == 0 {
		return err
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintf(w, `# ytorg plan for %s, made %s (--by %s)
# One line per video. Edit the first column (target playlist) freely:
#  - change it to move a video to another playlist (new names are created),
#  - separate several playlists with " | " to copy the video into each,
#  - make it empty or "-" to skip the video this time,
#  - the order of lines is the order videos are added to each playlist.
# Then run: ytorg apply %s
# Nothing is ever removed from %s by apply.
# target	video_id	date	length	channel	title	note
`, sourceName(o.Source), time.Now().Format("2006-01-02 15:04"), o.By, *out, sourceName(o.Source))
	for _, r := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", clean(strings.Join(r.Targets, " | ")), r.V.ID, r.Date.Format(time.DateOnly),
			fmtDuration(r.V.DurationSec), clean(r.V.Channel), clean(r.V.Title), clean(r.V.AIReason))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	a.printPlanSummary(rows)
	a.logf("\nReview and edit %s, then: ytorg apply %s\n", *out, *out)
	return nil
}

type planOpts struct {
	By, Source, Date                       string
	NewestFirst, IncludeCopied, Reclassify bool
	Limit                                  int
	OnlyIDs                                map[string]bool // GUI: plan only these videos (nil = all)
}

type planRow struct {
	Targets Targets // the main playlist first, then other topics and the event
	V       *Video
	Date    time.Time
}

// buildPlan suggests a target playlist for each video in the source that
// has not been copied yet. It asks Claude first when the plan needs topics.
func (a *App) buildPlan(o planOpts) ([]planRow, error) {
	switch o.By {
	case "month", "ai", "ai-and-month", "month-ai", "none":
	default:
		return nil, fmt.Errorf("--by must be month, ai, month-ai or none")
	}
	if o.Source == "" {
		o.Source = "WL"
	}
	var vids []*Video
	skippedUnavailable := 0
	for _, v := range a.state.inSource(o.Source) {
		if o.OnlyIDs != nil && !o.OnlyIDs[v.ID] {
			continue
		}
		if v.Unavailable {
			skippedUnavailable++
			continue
		}
		if !v.WatchedAt.IsZero() {
			continue
		}
		if v.hasCopy(o.Source) && !o.IncludeCopied {
			continue
		}
		vids = append(vids, v)
	}
	if o.Limit > 0 && len(vids) > o.Limit {
		vids = vids[:o.Limit]
	}
	if len(vids) == 0 {
		a.logf("Nothing to plan: every video in %s is already copied (or import it first).\n", sourceName(o.Source))
		return nil, nil
	}

	if err := a.fetchMissingDetails(vids); err != nil {
		return nil, err
	}

	if o.By == "ai" || o.By == "ai-and-month" || o.By == "month-ai" {
		var todo []*Video
		for _, v := range vids {
			if v.AICategory == "" || o.Reclassify || v.AIKey != a.aiKey() {
				todo = append(todo, v)
			}
		}
		if err := a.classify(todo); err != nil {
			return nil, err
		}
	}

	dateOf := func(v *Video) time.Time {
		if o.Date == "published" && !v.PublishedAt.IsZero() {
			return v.PublishedAt
		}
		return v.sourceDate(o.Source)
	}
	type row struct {
		base string
		v    *Video
		d    time.Time
	}
	rows := make([]row, 0, len(vids))
	for _, v := range vids {
		d := dateOf(v).Local()
		var tmpl string
		switch o.By {
		case "month":
			tmpl = a.cfg.Names.Month
		case "ai", "ai-and-month":
			tmpl = a.cfg.Names.Category
		case "month-ai":
			tmpl = a.cfg.Names.MonthCategory
		}
		rows = append(rows, row{base: renderName(tmpl, d, v.AICategory), v: v, d: d})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].base != rows[j].base {
			return rows[i].base < rows[j].base
		}
		if o.NewestFirst {
			return rows[i].d.After(rows[j].d)
		}
		return rows[i].d.Before(rows[j].d)
	})

	// Count what ytorg has already copied into each playlist in earlier runs.
	counts := map[string]int{}
	for _, v := range a.state.Videos {
		for _, c := range v.Copies {
			counts[c.PlaylistTitle]++
		}
	}
	// nameFor continues a full playlist as "Name (2)", "Name (3)"... as a last resort.
	nameFor := func(base string) string {
		name := base
		if max := a.cfg.MaxPerPlaylist; max > 0 {
			for n := 2; counts[name] >= max; n++ {
				name = fmt.Sprintf("%s (%d)", base, n)
			}
		}
		counts[name]++
		return name
	}

	// Collect every playlist each video should go into. Topic and event
	// playlists that would get too big are split by publication date.
	type slot struct {
		row   int
		base  string
		split bool
	}
	var slots []slot
	for i, r := range rows {
		if o.By == "none" {
			continue
		}
		slots = append(slots, slot{i, r.base, o.By != "month"})
		if o.By == "ai" || o.By == "ai-and-month" || o.By == "month-ai" {
			tmpl := a.cfg.Names.Category
			if o.By == "month-ai" {
				tmpl = a.cfg.Names.MonthCategory
			}
			for _, cat := range r.v.AIAlso {
				slots = append(slots, slot{i, renderName(tmpl, r.d, cat), true})
			}
			if r.v.AIEvent != "" {
				slots = append(slots, slot{i, r.v.AIEvent, true})
			}
			if r.v.AICert != "" {
				slots = append(slots, slot{i, renderName(a.cfg.Names.Certification, r.d, r.v.AICert), true})
			}
		}
		if o.By == "ai-and-month" {
			// A month playlist too, by the date the video was added.
			slots = append(slots, slot{i, renderName(a.cfg.Names.Month, r.d, ""), false})
		}
	}
	published := func(v *Video) time.Time {
		if !v.PublishedAt.IsZero() {
			return v.PublishedAt.Local()
		}
		return v.sourceDate(o.Source).Local()
	}
	byBase := map[string][]int{} // base -> rows
	var bases []string
	for _, sl := range slots {
		if !sl.split {
			continue
		}
		if _, ok := byBase[sl.base]; !ok {
			bases = append(bases, sl.base)
		}
		byBase[sl.base] = append(byBase[sl.base], sl.row)
	}
	dated := map[[2]any]string{} // (base, row) -> dated name
	for _, base := range bases {
		rs := byBase[base]
		items := make([]datedItem, len(rs))
		for i, ri := range rs {
			items[i] = datedItem{ri, published(rows[ri].v)}
		}
		for ri, name := range a.splitByDate(base, items, counts) {
			dated[[2]any{base, ri}] = name
		}
	}

	out := make([]planRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, planRow{V: r.v, Date: r.d})
	}
	for _, sl := range slots {
		name := sl.base
		if d, ok := dated[[2]any{sl.base, sl.row}]; ok {
			name = d
		}
		if !out[sl.row].Targets.Has(name) {
			out[sl.row].Targets.Add(nameFor(name))
		}
	}
	if skippedUnavailable > 0 {
		a.logf("Skipped %d deleted/private videos.\n", skippedUnavailable)
	}
	return out, nil
}

func (a *App) printPlanSummary(rows []planRow) {
	perTarget := map[string]int{}
	for _, r := range rows {
		if len(r.Targets) == 0 {
			perTarget[""]++
		}
		for _, t := range r.Targets {
			perTarget[t]++
		}
	}
	names := make([]string, 0, len(perTarget))
	for n := range perTarget {
		names = append(names, n)
	}
	sort.Strings(names)
	a.logf("Planned %d videos into %d playlists:\n", len(rows), len(names))
	for _, n := range names {
		label := n
		if label == "" {
			label = "(no target)"
		}
		a.logf("  %4d  %s\n", perTarget[n], label)
	}
}

func renderName(tmpl string, d time.Time, category string) string {
	if category == "" {
		category = "Uncategorized"
	}
	r := strings.NewReplacer("{yyyy}", d.Format("2006"), "{yy}", d.Format("06"), "{mm}", d.Format("01"), "{category}", category)
	return strings.TrimSpace(r.Replace(tmpl))
}

func clean(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s))
}

func fmtDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// readPlan reads a plan file. Only the first two columns matter.
func readPlan(path string) ([]planLine, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []planLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := sc.Text()
		if strings.HasPrefix(line, "#") || strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 2 {
			return nil, fmt.Errorf("%s line %d: expected tab-separated columns (target, video_id, ...)", path, n)
		}
		id := strings.TrimSpace(cols[1])
		if len(id) != 11 {
			return nil, fmt.Errorf("%s line %d: %q is not a YouTube video ID", path, n, id)
		}
		for _, target := range strings.Split(cols[0], "|") {
			target = strings.TrimSpace(target)
			if target == "" || target == "-" {
				continue
			}
			if len([]rune(target)) > 150 {
				return nil, fmt.Errorf("%s line %d: playlist name longer than YouTube's 150 characters", path, n)
			}
			out = append(out, planLine{Target: target, VideoID: id})
		}
	}
	return out, sc.Err()
}

func (a *App) cmdCategories(args []string) error {
	fl := flag.NewFlagSet("categories", flag.ExitOnError)
	src := fl.String("source", "WL", "source list: WL or an imported playlist ID")
	fl.Parse(args)
	cats, err := a.suggestCategories(*src)
	if err != nil {
		return err
	}
	a.logln("\nPaste the ones you want into ai.categories in config.yaml (or use Connections in the interface):")
	for _, c := range cats {
		a.logln("    - " + c.Name)
	}
	return nil
}

type datedItem struct {
	row  int
	date time.Time
}

// splitByDate names the playlists for videos that share a topic. When they
// fit (with what earlier runs copied), they all get base. Otherwise they are
// split by publication date into "base 2019–2022", "base 2024",
// "base 2025-01–05": whole years where they fit, months within a busy year.
// Once a topic has been split, later runs keep splitting it, so new videos
// go to the playlist for their own year.
func (a *App) splitByDate(base string, items []datedItem, counts map[string]int) map[int]string {
	out := map[int]string{}
	max := a.cfg.MaxPerPlaylist
	splitBefore := false
	for title := range counts {
		if rest, ok := strings.CutPrefix(title, base+" "); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			splitBefore = true
		}
	}
	if max <= 0 || (!splitBefore && counts[base]+len(items) <= max) {
		for _, it := range items {
			out[it.row] = base
		}
		return out
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].date.Before(items[j].date) })

	// Split into chunks of at most max videos: whole years where they fit,
	// then months within a busy year, days within a busy month, and times
	// within a busy day.
	levels := []struct {
		key  func(time.Time) int64
		name func(first, last time.Time) string
	}{
		{func(t time.Time) int64 { return int64(t.Year()) }, func(f, l time.Time) string {
			if f.Year() == l.Year() {
				return f.Format("2006")
			}
			return f.Format("2006") + "–" + l.Format("2006")
		}},
		{func(t time.Time) int64 { return int64(t.Month()) }, func(f, l time.Time) string {
			if f.Month() == l.Month() {
				return f.Format("2006-01")
			}
			return f.Format("2006-01") + "–" + l.Format("01")
		}},
		{func(t time.Time) int64 { return int64(t.Day()) }, func(f, l time.Time) string {
			if f.Day() == l.Day() {
				return f.Format("2006-01-02")
			}
			return f.Format("2006-01-02") + "–" + l.Format("02")
		}},
		{func(t time.Time) int64 { return int64(t.Hour()*60 + t.Minute()) }, func(f, l time.Time) string {
			if f.Hour() == l.Hour() && f.Minute() == l.Minute() {
				return f.Format("2006-01-02 15:04")
			}
			return f.Format("2006-01-02 15:04") + "–" + l.Format("15:04")
		}},
	}
	var split func(its []datedItem, level int)
	split = func(its []datedItem, level int) {
		lv := levels[level]
		// Group consecutive videos with the same key at this level.
		var groups [][]datedItem
		for i, it := range its {
			if i == 0 || lv.key(it.date) != lv.key(its[i-1].date) {
				groups = append(groups, nil)
			}
			groups[len(groups)-1] = append(groups[len(groups)-1], it)
		}
		var cur []datedItem
		flush := func() {
			if len(cur) > 0 {
				name := base + " " + lv.name(cur[0].date, cur[len(cur)-1].date)
				for _, it := range cur {
					out[it.row] = name // still too big at the last level: nameFor adds "(2)"
				}
				cur = nil
			}
		}
		for _, g := range groups {
			if len(g) > max && level+1 < len(levels) {
				flush()
				split(g, level+1)
				continue
			}
			if len(cur) > 0 && len(cur)+len(g) > max {
				flush()
			}
			cur = append(cur, g...)
		}
		flush()
	}
	split(items, 0)
	return out
}

// fetchMissingDetails fetches publish dates, tags and descriptions for videos
// imported before ytorg was signed in to YouTube (1 quota unit per 50 videos).
// Without a sign-in it does nothing.
func (a *App) fetchMissingDetails(vids []*Video) error {
	if !a.hasToken() {
		return nil
	}
	var todo []*Video
	for _, v := range vids {
		if !v.Enriched {
			todo = append(todo, v)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	yt, err := a.youtube()
	if err != nil {
		return err
	}
	a.logf("Fetching publish dates and details for %d videos (about %d quota units)...\n", len(todo), (len(todo)+49)/50)
	if err := yt.enrich(todo); err != nil {
		if isQuotaErr(err) {
			a.logln("The YouTube quota is used up for today, so some videos have no publish date yet.")
			return nil
		}
		return err
	}
	a.dirty = true
	return a.checkpoint()
}

package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// srcItem is one video as read from a source list.
type srcItem struct {
	ID, Title, Channel string
	DurationSec        int
	AddedAt            time.Time
}

func (a *App) cmdImport(args []string) error {
	fl := flag.NewFlagSet("import", flag.ExitOnError)
	takeout := fl.String("takeout", "", "read Watch Later from a Google Takeout CSV file instead of yt-dlp\n(\"Watch later-videos.csv\"; it also has the date each video was added)")
	playlist := fl.String("playlist", "", "import a normal playlist by ID (via the API) instead of Watch Later")
	noEnrich := fl.Bool("no-enrich", false, "do not fetch titles/durations/tags from the API")
	partial := fl.Bool("partial", false, "the input is not the whole list: do not mark missing videos as gone")
	fl.Usage = func() {
		fmt.Fprintln(fl.Output(), "Usage: ytorg import [--takeout FILE | --playlist ID]\n\nReads Watch Later with yt-dlp by default (the YouTube API cannot read it).")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	return a.runImport(importOpts{Takeout: *takeout, Playlist: *playlist, NoEnrich: *noEnrich, Partial: *partial})
}

type importOpts struct {
	Takeout, Playlist string
	Title             string // the playlist's name, if known
	NoEnrich, Partial bool
}

func (a *App) runImport(o importOpts) error {
	var (
		src   = "WL"
		items []srcItem
		err   error
	)
	switch {
	case o.Takeout != "":
		items, err = readTakeoutCSV(o.Takeout)
	case o.Playlist != "":
		src = o.Playlist
		var yt *YT
		if yt, err = a.youtube(); err == nil {
			items, err = a.importPlaylistAPI(yt, o.Playlist)
			if err == nil {
				a.rememberPlaylistTitle(yt, o.Playlist, o.Title)
			}
		}
	default:
		items, err = a.readWatchLaterYtDlp()
	}
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return errors.New("the source list came back empty; nothing imported (for Watch Later: are you signed in to YouTube in the configured browser?)")
	}

	now := time.Now().UTC()
	seen := map[string]bool{}
	added := 0
	for _, it := range items {
		seen[it.ID] = true
		v := a.state.video(it.ID)
		if v.Sources == nil {
			v.Sources = map[string]*SourceRef{}
		}
		ref := v.Sources[src]
		if ref == nil {
			ref = &SourceRef{FirstSeen: now}
			v.Sources[src] = ref
			added++
		}
		ref.LastSeen = now
		ref.GoneAt = time.Time{}
		if !it.AddedAt.IsZero() {
			ref.AddedAt = it.AddedAt.UTC()
		}
		if v.Title == "" {
			v.Title = it.Title
		}
		if v.Channel == "" {
			v.Channel = it.Channel
		}
		if v.DurationSec == 0 {
			v.DurationSec = it.DurationSec
		}
	}
	gone := 0
	if !o.Partial {
		for _, v := range a.state.Videos {
			if r := v.Sources[src]; r != nil && r.GoneAt.IsZero() && !seen[v.ID] {
				r.GoneAt = now
				gone++
			}
		}
	}
	a.dirty = true
	a.logf("%s: %d videos in the list, %d new since last import, %d no longer there.\n",
		sourceName(src), len(items), added, gone)

	if o.NoEnrich {
		return nil
	}
	if !a.hasToken() {
		a.logln("Note: ytorg is not connected to your YouTube account yet (that is separate from the browser cookies\n" +
			"yt-dlp used above). Reading Watch Later does not need it, but copying videos into playlists does.\n" +
			"Connect it with \"Sign in to YouTube\" in the interface or \"ytorg auth\". The next import then\n" +
			"also fetches tags, descriptions and upload dates, which help the AI suggestions.")
		return nil
	}
	var todo []*Video
	for _, v := range a.state.inSource(src) {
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
	a.logf("Fetching details for %d videos (about %d quota units)...\n", len(todo), (len(todo)+49)/50)
	if err := yt.enrich(todo); err != nil {
		if isQuotaErr(err) {
			return newQuotaError(0, len(todo), "detail lookups")
		}
		return err
	}
	unavailable := 0
	for _, v := range todo {
		if v.Unavailable {
			unavailable++
		}
	}
	if unavailable > 0 {
		a.logf("%d videos are deleted or private on YouTube; they are skipped when planning.\n", unavailable)
	}
	return nil
}

func sourceName(src string) string {
	if src == "WL" {
		return "Watch Later"
	}
	return "Playlist " + src
}

func (a *App) readWatchLaterYtDlp() ([]srcItem, error) {
	c := a.cfg.YtDlp
	args := []string{"--flat-playlist", "--dump-single-json", "--no-warnings"}
	if c.Browser != "" {
		args = append(args, "--cookies-from-browser", c.Browser)
	}
	args = append(args, c.ExtraArgs...)
	args = append(args, "https://www.youtube.com/playlist?list=WL")

	a.logf("Reading Watch Later with %s (cookies from %s)...\n", c.Binary, c.Browser)
	cmd := exec.CommandContext(a.ctx, c.Binary, args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = a.out
	if err := cmd.Run(); err != nil {
		var ee *exec.Error
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("%s not found: install it with:\n  %s\n(or import a Google Takeout file instead)", c.Binary, ytdlpInstallHint())
		}
		return nil, fmt.Errorf("yt-dlp could not read Watch Later (%w).\n"+
			"Usually the browser setting is wrong or you are not signed in to YouTube in that browser:\n"+
			"check \"Reading Watch Later\" under Connections (currently %q)", err, c.Browser)
	}
	var res struct {
		Entries []struct {
			ID       string  `json:"id"`
			Title    string  `json:"title"`
			Channel  string  `json:"channel"`
			Uploader string  `json:"uploader"`
			Duration float64 `json:"duration"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return nil, fmt.Errorf("reading yt-dlp output: %w", err)
	}
	out := make([]srcItem, 0, len(res.Entries))
	for _, e := range res.Entries {
		if e.ID == "" {
			continue
		}
		ch := e.Channel
		if ch == "" {
			ch = e.Uploader
		}
		out = append(out, srcItem{ID: e.ID, Title: e.Title, Channel: ch, DurationSec: int(e.Duration)})
	}
	return out, nil
}

// readTakeoutCSV reads a Takeout playlist export. Current exports have the
// header "Video ID,Playlist Video Creation Timestamp"; older ones start with a
// block of playlist metadata before the video rows.
func readTakeoutCSV(path string) ([]srcItem, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	idCol, tsCol := -1, -1
	var out []srcItem
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if idCol < 0 {
			for i, h := range rec {
				h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
				switch {
				case h == "video id" || h == "video-id":
					idCol = i
				case strings.Contains(h, "timestamp") || strings.Contains(h, "time added"):
					tsCol = i
				}
			}
			continue
		}
		if idCol >= len(rec) {
			continue
		}
		id := strings.TrimSpace(rec[idCol])
		if len(id) != 11 {
			continue
		}
		it := srcItem{ID: id}
		if tsCol >= 0 && tsCol < len(rec) {
			it.AddedAt = parseLooseTime(strings.TrimSpace(rec[tsCol]))
		}
		out = append(out, it)
	}
	if idCol < 0 {
		return nil, fmt.Errorf("%s: no \"Video ID\" column found; is this a Takeout playlist CSV?", path)
	}
	return out, nil
}

func parseLooseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05 MST", "2006-01-02 15:04:05", "Jan 2, 2006, 3:04:05 PM MST", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (a *App) importPlaylistAPI(yt *YT, id string) ([]srcItem, error) {
	items, err := yt.playlistItems(id)
	if err != nil {
		if isQuotaErr(err) {
			return nil, newQuotaError(0, 1, "reads")
		}
		return nil, err
	}
	out := make([]srcItem, 0, len(items))
	for _, it := range items {
		out = append(out, srcItem{ID: it.VideoID, Title: it.Title, Channel: it.Channel, AddedAt: it.AddedAt})
	}
	return out, nil
}

// rememberPlaylistTitle stores the name of an imported playlist, so that the
// interface shows its name instead of its ID.
func (a *App) rememberPlaylistTitle(yt *YT, id, title string) {
	if title == "" {
		if pls, err := yt.myPlaylists(); err == nil {
			for _, p := range pls {
				if p.ID == id {
					title = p.Title
				}
			}
		}
	}
	if title != "" {
		if a.state.Playlists == nil {
			a.state.Playlists = map[string]string{}
		}
		a.state.Playlists[title] = id
		a.dirty = true
	}
}

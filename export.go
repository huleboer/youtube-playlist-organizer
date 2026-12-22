package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type exportPlaylist struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Privacy string       `json:"privacy,omitempty"`
	Note    string       `json:"note,omitempty"`
	Items   []exportItem `json:"items"`
}

type exportItem struct {
	Position int    `json:"position"`
	VideoID  string `json:"video_id"`
	Title    string `json:"title"`
	Channel  string `json:"channel,omitempty"`
	Length   string `json:"length,omitempty"`
	AddedAt  string `json:"added_at,omitempty"`
	URL      string `json:"url"`
}

type exportData struct {
	ExportedAt string           `json:"exported_at"`
	Playlists  []exportPlaylist `json:"playlists"`
}

func (a *App) cmdExport(args []string) error {
	fl := flag.NewFlagSet("export", flag.ExitOnError)
	dir := fl.String("o", "", "folder for the backup files (default: the backups folder in the data directory)")
	name := fl.String("name", "", "file name without extension (default: ytorg-backup-DATE-TIME)")
	offline := fl.Bool("offline", false, "do not read playlists from YouTube; export only what ytorg already knows")
	fl.Parse(args)
	files, err := a.runExport(*dir, *name, *offline)
	for _, f := range files {
		a.logln("Wrote", f)
	}
	return err
}

func (a *App) backupDir() string { return a.path("backups") }

// runExport writes a backup of every playlist (read from YouTube) and of
// Watch Later (as of the last import) to HTML, CSV and JSON.
// runExport writes name.html, name.csv and name.json into dir. Empty values
// mean the default folder and a dated name.
func (a *App) runExport(dir, name string, offline bool) ([]string, error) {
	if name == "" {
		name = defaultBackupName()
	}
	if dir == "" {
		dir = a.backupDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	data := exportData{ExportedAt: time.Now().Format("2006-01-02 15:04")}

	if wl := a.state.inSource("WL"); len(wl) > 0 {
		last := time.Time{}
		pl := exportPlaylist{ID: "WL", Title: "Watch later", Privacy: "private"}
		for i, v := range wl {
			if r := v.Sources["WL"]; r.LastSeen.After(last) {
				last = r.LastSeen
			}
			pl.Items = append(pl.Items, a.exportItem(i+1, v.ID, v.Title, v.Channel, v.sourceDate("WL")))
		}
		pl.Note = "As of the last import, " + last.Local().Format("2006-01-02 15:04")
		data.Playlists = append(data.Playlists, pl)
	}

	if !offline && a.hasToken() {
		yt, err := a.youtube()
		if err != nil {
			return nil, err
		}
		pls, err := yt.myPlaylists()
		if err != nil {
			if isQuotaErr(err) {
				return nil, newQuotaError(0, 1, "playlist reads")
			}
			return nil, err
		}
		sort.Slice(pls, func(i, j int) bool { return pls[i].Title < pls[j].Title })
		a.logf("Reading %d playlists from YouTube...\n", len(pls))
		for _, p := range pls {
			items, err := yt.playlistItems(p.ID)
			if err != nil {
				if isQuotaErr(err) {
					return nil, newQuotaError(0, len(pls), "playlist reads")
				}
				return nil, fmt.Errorf("reading %q: %w", p.Title, err)
			}
			ep := exportPlaylist{ID: p.ID, Title: p.Title, Privacy: p.Privacy}
			for i, it := range items {
				ep.Items = append(ep.Items, a.exportItem(i+1, it.VideoID, it.Title, it.Channel, it.AddedAt))
			}
			data.Playlists = append(data.Playlists, ep)
			a.logf("  %4d  %s\n", len(ep.Items), p.Title)
		}
	} else {
		a.logln("Not reading playlists from YouTube (offline, or not signed in): exporting the playlists ytorg filled.")
		for _, title := range sortedKeys(a.state.Playlists) {
			pid := a.state.Playlists[title]
			ep := exportPlaylist{ID: pid, Title: title, Note: "Copies made by ytorg, not read from YouTube"}
			var vids []*Video
			for _, v := range a.state.Videos {
				if c := v.Copies[pid]; c != nil && !c.Missing {
					vids = append(vids, v)
				}
			}
			sort.Slice(vids, func(i, j int) bool { return vids[i].Copies[pid].CopiedAt.Before(vids[j].Copies[pid].CopiedAt) })
			for i, v := range vids {
				ep.Items = append(ep.Items, a.exportItem(i+1, v.ID, v.Title, v.Channel, v.Copies[pid].CopiedAt))
			}
			data.Playlists = append(data.Playlists, ep)
		}
	}

	base := filepath.Join(dir, name)
	var files []string
	for _, w := range []struct {
		ext string
		fn  func(string, exportData) error
	}{{".html", writeExportHTML}, {".csv", writeExportCSV}, {".json", writeExportJSON}} {
		if err := w.fn(base+w.ext, data); err != nil {
			return files, err
		}
		files = append(files, base+w.ext)
	}
	return files, nil
}

func (a *App) exportItem(pos int, id, title, channel string, added time.Time) exportItem {
	it := exportItem{Position: pos, VideoID: id, Title: title, Channel: channel, URL: "https://www.youtube.com/watch?v=" + id}
	if v := a.state.Videos[id]; v != nil {
		if it.Title == "" {
			it.Title = v.Title
		}
		if it.Channel == "" {
			it.Channel = v.Channel
		}
		it.Length = fmtDuration(v.DurationSec)
	}
	if it.Title == "" {
		it.Title = id
	}
	if !added.IsZero() {
		it.AddedAt = added.Local().Format(time.DateOnly)
	}
	return it
}

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}

func writeExportJSON(path string, d exportData) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func writeExportCSV(path string, d exportData) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	w.Write([]string{"playlist", "playlist_id", "position", "video_id", "title", "channel", "length", "added", "url"})
	for _, p := range d.Playlists {
		for _, it := range p.Items {
			w.Write([]string{p.Title, p.ID, strconv.Itoa(it.Position), it.VideoID, it.Title, it.Channel, it.Length, it.AddedAt, it.URL})
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

var exportTmpl = template.Must(template.New("export").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>YouTube playlists backup {{.ExportedAt}}</title>
<style>
 body{font:15px/1.45 system-ui,sans-serif;max-width:980px;margin:2rem auto;padding:0 1rem;color:#1d1d1f;background:#fafafa}
 h1{font-size:1.5rem;margin-bottom:.2rem} h2{font-size:1.15rem;margin:2.2rem 0 .3rem;border-bottom:1px solid #ddd;padding-bottom:.2rem}
 .meta{color:#666;font-size:.85rem} nav ul{columns:2;padding-left:1.2rem} nav li{break-inside:avoid}
 ol{padding-left:2.6rem} li{margin:.15rem 0} a{color:#0b57d0;text-decoration:none} a:hover{text-decoration:underline}
 a:visited{color:#6b3fa0} .ch{color:#666;font-size:.85rem} input{font:inherit;padding:.3rem .5rem;width:100%;max-width:420px;margin:.6rem 0}
 @media (prefers-color-scheme:dark){body{background:#151515;color:#e8e8e8}a{color:#8ab4f8}a:visited{color:#c58af9}.meta,.ch{color:#aaa}h2{border-color:#333}}
</style></head><body>
<h1>YouTube playlists backup</h1>
<div class="meta">Exported {{.ExportedAt}} by ytorg. Visited links change colour, so you can keep track while you work through a list.</div>
<input id="q" type="search" placeholder="Filter by title or channel…" oninput="filter(this.value)">
<nav><ul>{{range $i, $p := .Playlists}}<li><a href="#p{{$i}}">{{$p.Title}}</a> <span class="meta">({{len $p.Items}})</span></li>{{end}}</ul></nav>
{{range $i, $p := .Playlists}}
<section id="p{{$i}}"><h2>{{$p.Title}} <span class="meta">· {{len $p.Items}} videos{{if $p.Privacy}} · {{$p.Privacy}}{{end}}</span></h2>
{{if $p.Note}}<div class="meta">{{$p.Note}}</div>{{end}}
<ol>{{range $p.Items}}<li><a href="{{.URL}}" target="_blank" rel="noopener">{{.Title}}</a> <span class="ch">— {{.Channel}}{{if .Length}} · {{.Length}}{{end}}{{if .AddedAt}} · added {{.AddedAt}}{{end}}</span></li>
{{end}}</ol></section>
{{end}}
<script>
function filter(q){q=q.toLowerCase();document.querySelectorAll("section li").forEach(li=>{li.style.display=li.textContent.toLowerCase().includes(q)?"":"none"})}
</script>
</body></html>
`))

func writeExportHTML(path string, d exportData) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := exportTmpl.Execute(f, d); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func defaultBackupName() string { return "ytorg-backup-" + time.Now().Format("2006-01-02-1504") }

// backupTarget checks a folder and file name chosen in the interface and
// returns the folder and the name without extension.
func backupTarget(dir, name string) (string, string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", err
		}
		dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
	}
	if !filepath.IsAbs(dir) {
		return "", "", fmt.Errorf("choose a full folder path, such as ~/Documents")
	}
	name = strings.TrimSpace(name)
	for _, ext := range []string{".html", ".htm", ".csv", ".json"} {
		name = strings.TrimSuffix(name, ext)
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", "", fmt.Errorf("the file name can not be empty or contain / or \\")
	}
	return filepath.Clean(dir), name, nil
}

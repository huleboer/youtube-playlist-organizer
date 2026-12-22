package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2/google"
)

//go:embed web/index.html
var indexHTML string

// The GUI is a small web page served on 127.0.0.1 and opened in your browser.
// Each start makes a new secret; only the page opened with it can use the API.

type gui struct {
	app    *App
	token  string
	host   string
	jobMu  sync.Mutex
	job    *job
	cancel context.CancelFunc
}

type job struct {
	mu       sync.Mutex
	Name     string
	Running  bool
	Err      string
	Log      strings.Builder
	Started  time.Time
	Finished time.Time
	Result   any
}

func (j *job) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.Log.Write(p)
}

func (a *App) cmdGUI(args []string) error {
	fl := flag.NewFlagSet("gui", flag.ExitOnError)
	port := fl.Int("port", 0, "port on 127.0.0.1 (0 = any free port)")
	noBrowser := fl.Bool("no-browser", false, "do not open the browser, just print the address")
	fl.Parse(args)

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	b := make([]byte, 24)
	rand.Read(b)
	g := &gui{app: a, token: hex.EncodeToString(b), host: ln.Addr().String()}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", g.index)
	mux.HandleFunc("GET /backup-file", g.backupFile)
	mux.HandleFunc("GET /api/backup-info", g.api(g.backupInfo))
	mux.HandleFunc("GET /api/dirs", g.api(g.listDirs))
	mux.HandleFunc("GET /api/my-playlists", g.api(g.myPlaylists))
	mux.HandleFunc("POST /api/watched/scan", g.api(g.scanWatched))
	mux.HandleFunc("POST /api/watched/remove", g.api(g.removeWatched))
	mux.HandleFunc("POST /api/watched/keep", g.api(g.setKeep))
	mux.HandleFunc("GET /api/state", g.api(g.getState))
	mux.HandleFunc("GET /api/job", g.api(g.getJob))
	mux.HandleFunc("POST /api/job/stop", g.api(g.stopJob))
	mux.HandleFunc("GET /api/config", g.api(g.getConfig))
	mux.HandleFunc("POST /api/config", g.api(g.saveConfig))
	mux.HandleFunc("POST /api/client-secret", g.api(g.saveClientSecret))
	mux.HandleFunc("POST /api/targets", g.api(g.setTargets))
	mux.HandleFunc("POST /api/auth", g.api(g.startAuth))
	mux.HandleFunc("GET /api/connections", g.api(g.getConnections))
	mux.HandleFunc("POST /api/connections", g.api(g.saveConnections))
	mux.HandleFunc("POST /api/connections/test-ai", g.api(g.testAI))
	mux.HandleFunc("POST /api/connections/suggest-categories", g.api(g.suggestCats))
	mux.HandleFunc("POST /api/connections/test-watchlater", g.api(g.testWatchLater))
	mux.HandleFunc("POST /api/import", g.api(g.startImport))
	mux.HandleFunc("POST /api/import-takeout", g.api(g.startTakeout))
	mux.HandleFunc("POST /api/suggest", g.api(g.startSuggest))
	mux.HandleFunc("POST /api/apply", g.api(g.startApply))
	mux.HandleFunc("POST /api/verify", g.api(g.startVerify))
	mux.HandleFunc("POST /api/prune", g.api(g.startPrune))
	mux.HandleFunc("POST /api/export", g.api(g.startExport))

	url := fmt.Sprintf("http://%s/?t=%s", g.host, g.token)
	fmt.Println("ytorg is running at", url)
	fmt.Println("Keep this terminal open; press Ctrl+C to quit.")
	if !*noBrowser {
		openBrowser(url)
	}
	srv := &http.Server{Handler: g.guard(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-a.baseCtx.Done()
		srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Let a running job save its state before exiting.
	a.mu.Lock()
	defer a.mu.Unlock()
	return nil
}

// guard refuses requests for another host name (DNS rebinding) and
// requests without the secret.
func (g *gui) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != g.host {
			http.Error(w, "wrong host", http.StatusForbidden)
			return
		}
		ok := false
		if c, err := r.Cookie("ytorg"); err == nil && g.same(c.Value) {
			ok = true
		}
		if r.URL.Path == "/" && g.same(r.URL.Query().Get("t")) {
			http.SetCookie(w, &http.Cookie{Name: "ytorg", Value: g.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			ok = true
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			// A custom header cannot be sent by another web site without CORS, which this server never allows.
			ok = ok && g.same(r.Header.Get("X-Ytorg-Token"))
		}
		if !ok {
			http.Error(w, "Open ytorg with the link printed in the terminal.", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (g *gui) same(s string) bool {
	return subtle.ConstantTimeCompare([]byte(s), []byte(g.token)) == 1
}

func (g *gui) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https://i.ytimg.com; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
	io.WriteString(w, strings.Replace(indexHTML, "{{TOKEN}}", g.token, 1))
}

// backupFile serves a file of a known backup: the HTML page itself, or the
// CSV/JSON next to it.
func (g *gui) backupFile(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	html := strings.TrimSuffix(strings.TrimSuffix(p, ".csv"), ".json")
	if html != p {
		html += ".html"
	}
	if !g.app.mu.TryLock() {
		http.Error(w, "ytorg is busy with a task; open the backup again when it has finished", http.StatusServiceUnavailable)
		return
	}
	ok := slices.Contains(g.app.knownBackups(), html)
	g.app.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !strings.HasSuffix(p, ".html") {
		w.Header().Set("Content-Disposition", "attachment; filename=\""+filepath.Base(p)+"\"")
	}
	http.ServeFile(w, r, p)
}

type apiFunc func(r *http.Request) (any, error)

var errBusy = errors.New("another task is still running; wait for it to finish")

func (g *gui) api(fn apiFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := fn(r)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, errBusy) {
				code = http.StatusConflict
			}
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if res == nil {
			res = map[string]bool{"ok": true}
		}
		json.NewEncoder(w).Encode(res)
	}
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(v)
}

// locked runs fn with the state lock, or fails if a task holds it.
func (g *gui) locked(fn func() (any, error)) (any, error) {
	if !g.app.mu.TryLock() {
		return nil, errBusy
	}
	defer g.app.mu.Unlock()
	res, err := fn()
	if serr := g.app.saveState(); err == nil {
		err = serr
	}
	return res, err
}

// start runs fn in the background as the one current task.
func (g *gui) start(name string, fn func() (any, error)) (any, error) {
	if !g.app.mu.TryLock() {
		return nil, errBusy
	}
	j := &job{Name: name, Running: true, Started: time.Now()}
	ctx, cancel := context.WithCancel(g.app.baseCtx)
	g.jobMu.Lock()
	g.job, g.cancel = j, cancel
	g.jobMu.Unlock()
	go func() {
		a := g.app
		defer a.mu.Unlock()
		a.ctx, a.out = ctx, io.MultiWriter(os.Stdout, j)
		res, err := fn()
		if serr := a.saveState(); err == nil {
			err = serr
		}
		a.ctx, a.out = a.baseCtx, os.Stdout
		cancel()
		j.mu.Lock()
		j.Running, j.Finished, j.Result = false, time.Now(), res
		if errors.Is(err, context.Canceled) {
			j.Err = "Stopped. Everything finished so far is saved."
		} else if err != nil {
			j.Err = err.Error()
		}
		j.mu.Unlock()
	}()
	return map[string]string{"started": name}, nil
}

func (g *gui) getJob(r *http.Request) (any, error) {
	g.jobMu.Lock()
	j := g.job
	g.jobMu.Unlock()
	if j == nil {
		return map[string]any{"name": ""}, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return map[string]any{"name": j.Name, "running": j.Running, "error": j.Err, "log": j.Log.String(), "result": j.Result}, nil
}

func (g *gui) stopJob(r *http.Request) (any, error) {
	g.jobMu.Lock()
	defer g.jobMu.Unlock()
	if g.cancel != nil {
		g.cancel()
	}
	return nil, nil
}

// --- state for the page ---

type guiCopy struct {
	Title    string `json:"title"`
	Verified bool   `json:"verified"`
	Missing  bool   `json:"missing"`
}

type guiVideo struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Channel    string    `json:"channel"`
	Length     string    `json:"length"`
	Added      string    `json:"added"`
	Published  string    `json:"published"`
	Planned    []string  `json:"planned"`
	AIAlso     []string  `json:"aiAlso"`
	AIEvent    string    `json:"aiEvent"`
	AICert     string    `json:"aiCert"`
	Moving     bool      `json:"moving"` // waiting to be removed from the source after a move
	AICategory string    `json:"aiCategory"`
	AIReason   string    `json:"aiReason"`
	Status     string    `json:"status"` // todo | copied | safe | unavailable
	Copies     []guiCopy `json:"copies"`
	sortDate   time.Time
}

func (g *gui) getState(r *http.Request) (any, error) {
	return g.locked(func() (any, error) {
		a := g.app
		src := r.URL.Query().Get("source")
		if src == "" {
			src = "WL"
		}
		_, csErr := os.Stat(a.path(a.cfg.ClientSecretFile))

		// Sources: Watch Later always, plus imported playlists.
		counts := map[string]int{"WL": 0}
		for _, v := range a.state.Videos {
			for s, ref := range v.Sources {
				if ref.GoneAt.IsZero() {
					counts[s]++
				} else if _, ok := counts[s]; !ok {
					counts[s] = 0
				}
			}
		}
		titleOf := map[string]string{}
		for t, id := range a.state.Playlists {
			titleOf[id] = t
		}
		type source struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Count int    `json:"count"`
		}
		var sources []source
		for s, n := range counts {
			name := sourceName(s)
			if t := titleOf[s]; t != "" {
				name = t
			}
			sources = append(sources, source{s, name, n})
		}
		sort.Slice(sources, func(i, j int) bool {
			if (sources[i].ID == "WL") != (sources[j].ID == "WL") {
				return sources[i].ID == "WL"
			}
			return sources[i].Name < sources[j].Name
		})

		vids := []guiVideo{}
		lastImport := time.Time{}
		targets := map[string]bool{}
		for t := range a.state.Playlists {
			targets[t] = true
		}
		for _, v := range a.state.inSource(src) {
			if ls := v.Sources[src].LastSeen; ls.After(lastImport) {
				lastImport = ls
			}
			gv := guiVideo{ID: v.ID, Title: v.Title, Channel: v.Channel, Length: fmtDuration(v.DurationSec),
				Planned: append([]string{}, v.Planned...), AIAlso: append([]string{}, v.AIAlso...), AIEvent: v.AIEvent, AICert: v.AICert, AICategory: v.AICategory, AIReason: v.AIReason, sortDate: v.sourceDate(src), Copies: []guiCopy{}}
			if gv.Title == "" {
				gv.Title = v.ID
			}
			gv.Added = gv.sortDate.Local().Format(time.DateOnly)
			if !v.PublishedAt.IsZero() {
				gv.Published = v.PublishedAt.Local().Format(time.DateOnly)
			}
			for _, t := range v.Planned {
				targets[t] = true
			}
			gv.Moving = v.MoveFrom == src
			for pid, c := range v.Copies {
				if pid == src {
					continue
				}
				gv.Copies = append(gv.Copies, guiCopy{c.PlaylistTitle, !c.VerifiedAt.IsZero() && !c.Missing, c.Missing})
			}
			sort.Slice(gv.Copies, func(i, j int) bool { return gv.Copies[i].Title < gv.Copies[j].Title })
			switch {
			case v.Unavailable:
				gv.Status = "unavailable"
			case len(v.Planned) > 0:
				gv.Status = "todo" // still to be copied into some playlists
			case v.safeToRemove(src):
				gv.Status = "safe"
			case v.hasCopy(src):
				gv.Status = "copied"
			default:
				gv.Status = "todo"
			}
			vids = append(vids, gv)
		}
		tl := make([]string, 0, len(targets))
		for t := range targets {
			tl = append(tl, t)
		}
		sort.Strings(tl)

		backups := a.knownBackups()

		li := ""
		if !lastImport.IsZero() {
			li = lastImport.Local().Format("2006-01-02 15:04")
		}
		return map[string]any{
			"dir":             a.dir,
			"hasClientSecret": csErr == nil,
			"signedIn":        a.hasToken(),
			"watchedPercent":  a.cfg.WatchedPercent,
			"archivePlaylist": a.cfg.ArchivePlaylist,
			"keepPlaylists":   append([]string{}, a.cfg.KeepPlaylists...),
			"archives":        append([]string{}, a.state.Archives...),
			"quota":           map[string]any{"used": dailyQuota - a.quotaLeft(), "limit": dailyQuota, "resetIn": untilQuotaReset().String(), "resetAt": time.Now().Add(untilQuotaReset()).UnixMilli()},
			"source":          src,
			"sources":         sources,
			"lastImport":      li,
			"videos":          vids,
			"targets":         tl,
			"backups":         backups,
			"maxPerPlaylist":  a.cfg.MaxPerPlaylist,
			"connections":     a.connections(),
			"ai":              map[string]string{"provider": a.cfg.AI.Provider, "model": a.cfg.AI.Model},
		}, nil
	})
}

func (g *gui) setTargets(r *http.Request) (any, error) {
	var req struct {
		Targets map[string][]string `json:"targets"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return g.locked(func() (any, error) {
		for id, list := range req.Targets {
			var ts Targets
			for _, t := range list {
				t = clean(t)
				if len([]rune(t)) > 150 {
					return nil, fmt.Errorf("playlist names can be at most 150 characters")
				}
				ts.Add(t)
			}
			if v := g.app.state.Videos[id]; v != nil {
				v.Planned = ts
				v.PlannedByUser = len(ts) > 0
			}
		}
		g.app.dirty = true
		return nil, nil
	})
}

// --- settings ---

func (g *gui) getConfig(r *http.Request) (any, error) {
	data, err := os.ReadFile(g.app.path("config.yaml"))
	if err != nil {
		data = []byte(defaultConfigYAML)
	}
	return map[string]string{"text": string(data), "path": g.app.path("config.yaml")}, nil
}

func (g *gui) saveConfig(r *http.Request) (any, error) {
	var req struct {
		Text string `json:"text"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	cfg, err := parseConfig([]byte(req.Text))
	if err != nil {
		return nil, fmt.Errorf("not saved: %w", err)
	}
	return g.locked(func() (any, error) {
		if err := os.WriteFile(g.app.path("config.yaml"), []byte(req.Text), 0o600); err != nil {
			return nil, err
		}
		g.app.cfg = cfg
		g.app.ytCache = nil
		return nil, nil
	})
}

func (g *gui) saveClientSecret(r *http.Request) (any, error) {
	f, _, err := r.FormFile("file")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	if _, err := google.ConfigFromJSON(data); err != nil {
		return nil, fmt.Errorf("this is not an OAuth client file from Google Cloud Console: %w", err)
	}
	return g.locked(func() (any, error) {
		g.app.ytCache = nil
		return nil, os.WriteFile(g.app.path(g.app.cfg.ClientSecretFile), data, 0o600)
	})
}

// --- tasks ---

func (g *gui) startAuth(r *http.Request) (any, error) {
	return g.start("Sign in to YouTube", func() (any, error) {
		g.app.ytCache = nil
		return nil, g.app.cmdAuth(nil)
	})
}

func (g *gui) startImport(r *http.Request) (any, error) {
	var req struct {
		Playlist string `json:"playlist"`
		Title    string `json:"title"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	name := "Import Watch Later"
	if req.Playlist != "" {
		name = "Import playlist"
	}
	return g.start(name, func() (any, error) {
		return nil, g.app.runImport(importOpts{Playlist: strings.TrimSpace(req.Playlist), Title: req.Title})
	})
}

func (g *gui) startTakeout(r *http.Request) (any, error) {
	f, _, err := r.FormFile("file")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tmp, err := os.CreateTemp(g.app.dir, "takeout-*.csv")
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(tmp, io.LimitReader(f, 64<<20)); err != nil {
		tmp.Close()
		return nil, err
	}
	tmp.Close()
	return g.start("Import Takeout file", func() (any, error) {
		defer os.Remove(tmp.Name())
		return nil, g.app.runImport(importOpts{Takeout: tmp.Name()})
	})
}

func (g *gui) startSuggest(r *http.Request) (any, error) {
	var req struct {
		Source    string   `json:"source"`
		By        string   `json:"by"`
		Date      string   `json:"date"`
		KeepEdits bool     `json:"keepEdits"`
		IDs       []string `json:"ids"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return g.start("Suggest playlists", func() (any, error) {
		o := planOpts{By: req.By, Source: req.Source, Date: req.Date}
		if len(req.IDs) > 0 {
			o.OnlyIDs = map[string]bool{}
			for _, id := range req.IDs {
				o.OnlyIDs[id] = true
			}
		}
		rows, err := g.app.buildPlan(o)
		if err != nil {
			return nil, err
		}
		var used []planRow
		for _, row := range rows {
			if req.KeepEdits && row.V.PlannedByUser && len(row.V.Planned) > 0 {
				continue
			}
			row.V.Planned = row.Targets
			row.V.PlannedByUser = false
			used = append(used, row)
		}
		g.app.dirty = true
		g.app.printPlanSummary(used)
		g.app.logln("These are suggestions: change any target in the table before you copy.")
		return nil, nil
	})
}

func (g *gui) plannedLines(src string) []planLine {
	vids := g.app.state.inSource(src)
	var lines []planLine
	for _, v := range vids {
		if !v.Unavailable {
			for _, t := range v.Planned {
				lines = append(lines, planLine{Target: t, VideoID: v.ID})
			}
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].Target < lines[j].Target })
	return lines
}

func (g *gui) startApply(r *http.Request) (any, error) {
	var req struct {
		Source string   `json:"source"`
		Move   bool     `json:"move"`
		IDs    []string `json:"ids"` // only these videos; empty = all
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Source == "" {
		req.Source = "WL"
	}
	name := "Copy to YouTube playlists"
	if req.Move {
		name = "Move to YouTube playlists"
	}
	return g.start(name, func() (any, error) {
		a := g.app
		lines := g.plannedLines(req.Source)
		if len(req.IDs) > 0 {
			only := map[string]bool{}
			for _, id := range req.IDs {
				only[id] = true
			}
			lines = slices.DeleteFunc(lines, func(l planLine) bool { return !only[l.VideoID] })
		}
		if req.Move {
			for _, l := range lines {
				a.state.Videos[l.VideoID].MoveFrom = req.Source
			}
			a.dirty = true
		}
		if len(lines) > 0 {
			if err := a.runApply(lines, false); err != nil {
				return nil, err
			}
		} else if !req.Move {
			return nil, errors.New("no video has a target playlist yet")
		}
		if !req.Move {
			return nil, nil
		}
		a.logln("\nChecking the copies on YouTube before removing anything...")
		return nil, a.runPrune(req.Source, true, true)
	})
}

func (g *gui) startVerify(r *http.Request) (any, error) {
	var req struct {
		Source string `json:"source"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return g.start("Verify copies on YouTube", func() (any, error) {
		_, err := g.app.runVerify(req.Source)
		return nil, err
	})
}

func (g *gui) startPrune(r *http.Request) (any, error) {
	var req struct {
		Source string `json:"source"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Source == "" {
		req.Source = "WL"
	}
	return g.start("Remove verified videos from the source playlist", func() (any, error) {
		return nil, g.app.runPrune(req.Source, true, false)
	})
}

func (g *gui) startExport(r *http.Request) (any, error) {
	var req struct {
		Dir       string `json:"dir"`
		Name      string `json:"name"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Dir == "" {
		req.Dir = g.app.backupDir()
	}
	dir, name, err := backupTarget(req.Dir, req.Name)
	if err != nil {
		return nil, err
	}
	if !req.Overwrite {
		for _, ext := range []string{".html", ".csv", ".json"} {
			if _, err := os.Stat(filepath.Join(dir, name+ext)); err == nil {
				return map[string]any{"exists": name + ext}, nil
			}
		}
	}
	return g.start("Backup / export", func() (any, error) {
		files, err := g.app.runExport(dir, name, false)
		for _, f := range files {
			g.app.logln("Wrote", f)
		}
		var html string
		for _, f := range files {
			if strings.HasSuffix(f, ".html") {
				html = f
			}
		}
		if html != "" {
			st := g.app.state
			st.BackupDir = dir
			list := []string{html}
			for _, p := range st.Backups {
				if p != html && len(list) < 100 {
					list = append(list, p)
				}
			}
			st.Backups = list
			g.app.dirty = true
			g.app.saveState()
		}
		return map[string]string{"html": html}, err
	})
}

// backupInfo suggests where to save a backup.
func (g *gui) backupInfo(r *http.Request) (any, error) {
	home, _ := os.UserHomeDir()
	dir := g.app.state.BackupDir
	if dir == "" {
		dir = g.app.backupDir()
	}
	var places []string
	for _, p := range []string{dir, g.app.backupDir(), filepath.Join(home, "Documents"), filepath.Join(home, "Downloads"), home} {
		if fi, err := os.Stat(p); (err == nil && fi.IsDir()) || p == g.app.backupDir() {
			if !slices.Contains(places, p) {
				places = append(places, p)
			}
		}
	}
	return map[string]any{"dir": dir, "name": defaultBackupName(), "places": places}, nil
}

// listDirs lists the sub-folders of a folder, for choosing where to save.
func (g *gui) listDirs(r *http.Request) (any, error) {
	dir, _, err := backupTarget(r.URL.Query().Get("path"), "x")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("can not open %s: %w", dir, err)
	}
	subs := []string{}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			subs = append(subs, e.Name())
		}
	}
	sort.Strings(subs)
	return map[string]any{"path": dir, "parent": filepath.Dir(dir), "dirs": subs}, nil
}

// knownBackups lists backups made from the interface and any in the default folder.
func (a *App) knownBackups() []string {
	list := []string{}
	seen := map[string]bool{}
	for _, p := range a.state.Backups {
		if _, err := os.Stat(p); err == nil && !seen[p] {
			list, seen[p] = append(list, p), true
		}
	}
	if entries, err := os.ReadDir(a.backupDir()); err == nil {
		for i := len(entries) - 1; i >= 0; i-- {
			p := filepath.Join(a.backupDir(), entries[i].Name())
			if strings.HasSuffix(p, ".html") && !seen[p] {
				list, seen[p] = append(list, p), true
			}
		}
	}
	return list
}

// myPlaylists lists the user's own playlists, to choose one to organize.
func (g *gui) myPlaylists(r *http.Request) (any, error) {
	return g.locked(func() (any, error) {
		a := g.app
		if !a.hasToken() {
			return map[string]any{"signedIn": false, "playlists": []any{}}, nil
		}
		yt, err := a.youtube()
		if err != nil {
			return nil, err
		}
		pls, err := yt.myPlaylists()
		if err != nil {
			return nil, err
		}
		type pl struct {
			ID       string `json:"id"`
			Title    string `json:"title"`
			Count    int64  `json:"count"`
			Imported bool   `json:"imported"`
			Kept     bool   `json:"kept"`
			Archive  bool   `json:"archive"`
		}
		out := []pl{}
		for _, p := range pls {
			kept := false
			for _, k := range a.cfg.KeepPlaylists {
				kept = kept || k == p.ID || k == p.Title
			}
			out = append(out, pl{p.ID, p.Title, p.Count, len(a.state.inSource(p.ID)) > 0, kept, slices.Contains(a.state.Archives, p.ID)})
		}
		sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
		return map[string]any{"signedIn": true, "playlists": out}, nil
	})
}

// scanWatched finds watched videos in one playlist, Watch Later, or all of them.
func (g *gui) scanWatched(r *http.Request) (any, error) {
	var req struct {
		Source  string `json:"source"` // "WL", a playlist ID, or "all"
		Percent int    `json:"percent"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Percent < 1 || req.Percent > 100 {
		return nil, errors.New("the percentage must be between 1 and 100")
	}
	return g.start("Find watched videos", func() (any, error) {
		a := g.app
		if req.Percent != a.cfg.WatchedPercent {
			if err := a.setConfig(map[string]any{"watched_percent": req.Percent}); err != nil {
				return nil, err
			}
		}
		titles := map[string]string{"WL": "Watch Later"}
		for t, id := range a.state.Playlists {
			titles[id] = t
		}
		ids := []string{req.Source}
		if req.Source == "all" {
			ids = []string{}
			if !a.isKept("WL", "Watch Later") {
				ids = append(ids, "WL")
			}
			if a.hasToken() {
				yt, err := a.youtube()
				if err != nil {
					return nil, err
				}
				pls, err := yt.myPlaylists()
				if err != nil {
					return nil, err
				}
				for _, p := range pls {
					titles[p.ID] = p.Title
					if a.isKept(p.ID, p.Title) {
						a.logf("Skipping %q (kept).\n", p.Title)
						continue
					}
					ids = append(ids, p.ID)
				}
			} else {
				a.logln("Not signed in to YouTube, so only Watch Later is checked.")
			}
		}
		lists, err := a.scanWatched(ids, titles, req.Percent)
		return map[string]any{"watched": lists, "percent": req.Percent}, err
	})
}

func (g *gui) removeWatched(r *http.Request) (any, error) {
	var req struct {
		Lists   []watchedList `json:"lists"`
		Archive *string       `json:"archive"` // nil = use the setting; "" = just remove
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return g.start("Remove watched videos", func() (any, error) {
		a := g.app
		archive := a.cfg.ArchivePlaylist
		if req.Archive != nil {
			archive = strings.TrimSpace(*req.Archive)
			if archive != a.cfg.ArchivePlaylist {
				if err := a.setConfig(map[string]any{"archive_playlist": archive}); err != nil {
					return nil, err
				}
			}
		}
		return nil, a.removeWatched(req.Lists, archive)
	})
}

// setKeep saves the playlists "Remove watched" must leave alone.
func (g *gui) setKeep(r *http.Request) (any, error) {
	var req struct {
		Keep []string `json:"keep"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return g.locked(func() (any, error) {
		keep := []string{}
		for _, k := range req.Keep {
			if k = strings.TrimSpace(k); k != "" {
				keep = append(keep, k)
			}
		}
		return nil, g.app.setConfig(map[string]any{"keep_playlists": keep})
	})
}

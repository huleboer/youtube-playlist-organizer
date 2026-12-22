package main

// Removing videos from Watch Later.
//
// The YouTube Data API cannot change Watch Later. The YouTube website removes
// videos with its own internal request (youtubei/v1/browse/edit_playlist),
// signed with the browser's YouTube login. ytorg does the same: yt-dlp copies
// the browser's YouTube cookies into a private temporary file, which is read
// and deleted at once. The cookies are only sent to www.youtube.com.
//
// This is not an official API: Google can change it at any time.

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const ytOrigin = "https://www.youtube.com"

// browserCookies returns the browser's youtube.com cookies, read with yt-dlp.
func (a *App) browserCookies() (map[string]string, error) {
	c := a.cfg.YtDlp
	if c.Browser == "" {
		return nil, errors.New("no browser is set under Connections → Reading Watch Later")
	}
	dir, err := os.MkdirTemp("", "ytorg-cookies-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir) // the cookie file never outlives this function
	file := filepath.Join(dir, "cookies.txt")
	args := []string{"--cookies-from-browser", c.Browser, "--cookies", file,
		"--flat-playlist", "--playlist-end", "1", "--skip-download", "--quiet", "--no-warnings",
		ytOrigin + "/playlist?list=WL"}
	cmd := exec.CommandContext(a.ctx, c.Binary, args...)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("yt-dlp could not read the browser's YouTube login (%w): %s", err, truncate(stderr.String(), 300))
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cookies := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimPrefix(sc.Text(), "#HttpOnly_")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		col := strings.Split(line, "\t")
		if len(col) < 7 {
			continue
		}
		if d := strings.TrimPrefix(col[0], "."); d == "youtube.com" || d == "www.youtube.com" {
			cookies[col[5]] = col[6]
		}
	}
	if cookies["SAPISID"] == "" && cookies["__Secure-3PAPISID"] == "" {
		return nil, fmt.Errorf("the browser %q is not signed in to YouTube", c.Browser)
	}
	return cookies, nil
}

// sapisidAuth builds the Authorization header the YouTube website sends.
func sapisidAuth(cookies map[string]string) string {
	ts := time.Now().Unix()
	hash := func(v string) string {
		h := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", ts, v, ytOrigin)))
		return fmt.Sprintf("%d_%s", ts, hex.EncodeToString(h[:]))
	}
	var parts []string
	for _, p := range []struct{ scheme, cookie string }{
		{"SAPISIDHASH", "SAPISID"}, {"SAPISID1PHASH", "__Secure-1PAPISID"}, {"SAPISID3PHASH", "__Secure-3PAPISID"},
	} {
		v := cookies[p.cookie]
		if p.cookie == "SAPISID" && v == "" {
			v = cookies["__Secure-3PAPISID"]
		}
		if v != "" {
			parts = append(parts, p.scheme+" "+hash(v))
		}
	}
	return strings.Join(parts, " ")
}

// ytWeb talks to the YouTube website's internal interface with the browser's
// YouTube login.
type ytWeb struct {
	a       *App
	cookies map[string]string
	header  string
	client  *http.Client
}

func (a *App) newYTWeb() (*ytWeb, error) {
	cookies, err := a.browserCookies()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cookies))
	for k := range cookies {
		names = append(names, k)
	}
	sort.Strings(names)
	var parts []string
	for _, k := range names {
		parts = append(parts, k+"="+cookies[k])
	}
	return &ytWeb{a: a, cookies: cookies, header: strings.Join(parts, "; "), client: &http.Client{Timeout: 30 * time.Second}}, nil
}

const ytClientVersion = "2.20251215.01.00"

// post sends one request to youtubei/v1/<endpoint> and returns the JSON answer.
func (w *ytWeb) post(endpoint string, body map[string]any) (map[string]any, error) {
	body["context"] = map[string]any{"client": map[string]string{"clientName": "WEB", "clientVersion": ytClientVersion, "hl": "en"}}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(w.a.ctx, "POST", ytOrigin+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", w.header)
	req.Header.Set("Authorization", sapisidAuth(w.cookies))
	req.Header.Set("Origin", ytOrigin)
	req.Header.Set("X-Origin", ytOrigin)
	req.Header.Set("Referer", ytOrigin+"/")
	req.Header.Set("X-Goog-AuthUser", "0")
	req.Header.Set("X-Youtube-Client-Name", "1")
	req.Header.Set("X-Youtube-Client-Version", ytClientVersion)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36")
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != 200 {
		return nil, fmt.Errorf("YouTube answered HTTP %d (%s). This uses YouTube's unofficial website interface, which may have changed",
			resp.StatusCode, truncate(strings.Join(strings.Fields(string(raw)), " "), 200))
	}
	return out, nil
}

// webItem is a video in a playlist as the YouTube website shows it.
type webItem struct {
	VideoID    string `json:"id"`
	SetVideoID string `json:"setId"` // identifies the entry in the playlist
	Title      string `json:"title"`
	Percent    int    `json:"percent"` // how much of it you have watched; 0 if not started
}

// playlistProgress reads a playlist the way the website shows it, including
// the red "watched" bar under each video.
func (w *ytWeb) playlistProgress(pid string) ([]webItem, error) {
	resp, err := w.post("browse", map[string]any{"browseId": "VL" + pid})
	if err != nil {
		return nil, err
	}
	var items []webItem
	seen := map[string]bool{}
	for page := 0; page < 400; page++ {
		page, token := parsePlaylistPage(resp)
		for _, it := range page {
			if !seen[it.SetVideoID+it.VideoID] {
				seen[it.SetVideoID+it.VideoID] = true
				items = append(items, it)
			}
		}
		if token == "" {
			break
		}
		if resp, err = w.post("browse", map[string]any{"continuation": token}); err != nil {
			return items, err
		}
	}
	if len(items) == 0 {
		w.a.logf("  (no videos found in %s; it is empty, or YouTube's page format has changed)\n", pid)
	}
	return items, nil
}

// remove removes entries from a playlist, 25 per request, as the website does.
func (w *ytWeb) remove(pid string, items []webItem) ([]webItem, error) {
	var done []webItem
	for start := 0; start < len(items); start += 25 {
		batch := items[start:min(start+25, len(items))]
		actions := make([]map[string]string, len(batch))
		for i, it := range batch {
			if pid == "WL" || it.SetVideoID == "" {
				actions[i] = map[string]string{"action": "ACTION_REMOVE_VIDEO_BY_VIDEO_ID", "removedVideoId": it.VideoID}
			} else {
				actions[i] = map[string]string{"action": "ACTION_REMOVE_VIDEO", "setVideoId": it.SetVideoID}
			}
		}
		resp, err := w.post("browse/edit_playlist", map[string]any{"playlistId": pid, "actions": actions})
		if err != nil {
			return done, err
		}
		if str(resp["status"]) != "STATUS_SUCCEEDED" {
			return done, fmt.Errorf("YouTube refused to change the playlist (status %q). This uses YouTube's unofficial website interface, which may have changed", str(resp["status"]))
		}
		done = append(done, batch...)
		w.a.logf("  removed %d of %d\n", len(done), len(items))
		time.Sleep(time.Second)
	}
	return done, nil
}

// add adds videos to a playlist, 25 per request, as the website's "Save" does.
func (w *ytWeb) add(pid string, videoIDs []string) error {
	for start := 0; start < len(videoIDs); start += 25 {
		batch := videoIDs[start:min(start+25, len(videoIDs))]
		actions := make([]map[string]string, len(batch))
		for i, id := range batch {
			actions[i] = map[string]string{"action": "ACTION_ADD_VIDEO", "addedVideoId": id}
		}
		resp, err := w.post("browse/edit_playlist", map[string]any{"playlistId": pid, "actions": actions})
		if err != nil {
			return err
		}
		if str(resp["status"]) != "STATUS_SUCCEEDED" {
			return fmt.Errorf("YouTube refused to add to the playlist (status %q). This uses YouTube's unofficial website interface, which may have changed", str(resp["status"]))
		}
		w.a.logf("  added %d of %d\n", min(start+25, len(videoIDs)), len(videoIDs))
		time.Sleep(time.Second)
	}
	return nil
}

// removeFromWatchLater removes videos from Watch Later.
func (a *App) removeFromWatchLater(ids []string) ([]string, error) {
	w, err := a.newYTWeb()
	if err != nil {
		return nil, err
	}
	items := make([]webItem, len(ids))
	for i, id := range ids {
		items[i] = webItem{VideoID: id}
	}
	done, err := w.remove("WL", items)
	out := make([]string, len(done))
	for i, it := range done {
		out[i] = it.VideoID
	}
	return out, err
}

func walkJSON(v any, fn func(key string, v any)) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			fn(k, x)
			walkJSON(x, fn)
		}
	case []any:
		for _, x := range t {
			walkJSON(x, fn)
		}
	}
}

func str(v any) string { s, _ := v.(string); return s }

// textOf reads YouTube's {"simpleText": ...} or {"runs": [{"text": ...}]}.
func textOf(v any) string {
	m, _ := v.(map[string]any)
	if s := str(m["simpleText"]); s != "" {
		return s
	}
	var b strings.Builder
	if runs, ok := m["runs"].([]any); ok {
		for _, r := range runs {
			if rm, ok := r.(map[string]any); ok {
				b.WriteString(str(rm["text"]))
			}
		}
	}
	return b.String()
}

// pruneWatchLater removes videos with verified copies from Watch Later, then
// reads Watch Later again to confirm they are gone. With onlyMoves it removes
// only videos marked by Move.
func (a *App) pruneWatchLater(really, onlyMoves bool) error {
	yt, err := a.youtube()
	if err != nil {
		return err
	}
	// Always re-check the copies on YouTube right before removing anything.
	if _, _, err := a.verifyCopies(yt); err != nil {
		return err
	}
	var ids []string
	for _, v := range a.state.inSource("WL") {
		if v.safeToRemove("WL") && (!onlyMoves || v.MoveFrom == "WL") {
			ids = append(ids, v.ID)
		}
	}
	a.logf("%d videos in Watch Later have every copy verified.\n", len(ids))
	if len(ids) == 0 || !really {
		return nil
	}
	a.logln("Removing them from Watch Later through your browser's YouTube login (unofficial; no quota used)...")
	_, rmErr := a.removeFromWatchLater(ids)

	// Check the result by reading Watch Later again.
	a.logln("Reading Watch Later again to check...")
	items, err := a.readWatchLaterYtDlp()
	if err != nil {
		return errors.Join(rmErr, fmt.Errorf("could not read Watch Later to check the result: %w", err))
	}
	still := map[string]bool{}
	for _, it := range items {
		still[it.ID] = true
	}
	gone, left := 0, 0
	now := time.Now().UTC()
	for _, id := range ids {
		v := a.state.Videos[id]
		if still[id] {
			left++
			continue
		}
		gone++
		if r := v.Sources["WL"]; r != nil {
			r.GoneAt = now
		}
		if v.MoveFrom == "WL" {
			v.MoveFrom = ""
		}
	}
	a.dirty = true
	_ = a.checkpoint()
	a.logf("Removed from Watch Later: %d. Still there: %d.\n", gone, left)
	if rmErr != nil {
		return rmErr
	}
	if left > 0 {
		return fmt.Errorf("%d videos are still in Watch Later; try again, or remove them by hand under \"Safe to remove\"", left)
	}
	return nil
}

// parsePlaylistPage finds the videos, and the token for the next page, in a
// playlist page from the YouTube website.
func parsePlaylistPage(resp map[string]any) (items []webItem, token string) {
	walkJSON(resp, func(key string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		switch key {
		case "playlistVideoRenderer":
			it := webItem{VideoID: str(m["videoId"]), SetVideoID: str(m["setVideoId"]), Title: textOf(m["title"])}
			walkJSON(m, func(k string, x any) {
				if f, ok := x.(float64); ok && k == "percentDurationWatched" {
					it.Percent = int(f)
				}
			})
			if it.VideoID != "" {
				items = append(items, it)
			}
		case "continuationItemRenderer":
			walkJSON(m, func(k string, x any) {
				if c, ok := x.(map[string]any); ok && k == "continuationCommand" && token == "" {
					token = str(c["token"])
				}
			})
		}
	})
	return items, token
}

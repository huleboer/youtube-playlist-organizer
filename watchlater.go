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

// removeFromWatchLater removes videos from Watch Later, 25 per request.
// It returns the IDs YouTube accepted.
func (a *App) removeFromWatchLater(ids []string) ([]string, error) {
	cookies, err := a.browserCookies()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cookies))
	for k := range cookies {
		names = append(names, k)
	}
	sort.Strings(names)
	var cookieHeader []string
	for _, k := range names {
		cookieHeader = append(cookieHeader, k+"="+cookies[k])
	}
	client := &http.Client{Timeout: 30 * time.Second}
	var done []string
	for start := 0; start < len(ids); start += 25 {
		batch := ids[start:min(start+25, len(ids))]
		actions := make([]map[string]string, len(batch))
		for i, id := range batch {
			actions[i] = map[string]string{"action": "ACTION_REMOVE_VIDEO_BY_VIDEO_ID", "removedVideoId": id}
		}
		body, _ := json.Marshal(map[string]any{
			"context":    map[string]any{"client": map[string]string{"clientName": "WEB", "clientVersion": "2.20251215.01.00", "hl": "en"}},
			"playlistId": "WL",
			"actions":    actions,
		})
		req, err := http.NewRequestWithContext(a.ctx, "POST", ytOrigin+"/youtubei/v1/browse/edit_playlist?prettyPrint=false", bytes.NewReader(body))
		if err != nil {
			return done, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", strings.Join(cookieHeader, "; "))
		req.Header.Set("Authorization", sapisidAuth(cookies))
		req.Header.Set("Origin", ytOrigin)
		req.Header.Set("X-Origin", ytOrigin)
		req.Header.Set("Referer", ytOrigin+"/playlist?list=WL")
		req.Header.Set("X-Goog-AuthUser", "0")
		req.Header.Set("X-Youtube-Client-Name", "1")
		req.Header.Set("X-Youtube-Client-Version", "2.20251215.01.00")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36")
		resp, err := client.Do(req)
		if err != nil {
			return done, err
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		var res struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(data, &res)
		if resp.StatusCode != 200 || res.Status != "STATUS_SUCCEEDED" {
			return done, fmt.Errorf("YouTube refused to change Watch Later (HTTP %d, %s). This uses YouTube's unofficial website interface, which may have changed; remove the videos by hand under \"Safe to remove\" instead",
				resp.StatusCode, truncate(strings.Join(strings.Fields(string(data)), " "), 200))
		}
		done = append(done, batch...)
		a.logf("  removed %d of %d from Watch Later\n", len(done), len(ids))
		time.Sleep(time.Second)
	}
	return done, nil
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

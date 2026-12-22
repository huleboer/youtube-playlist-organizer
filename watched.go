package main

// Removing watched videos from playlists. YouTube's official API does not say
// how much of a video you have watched, but the playlist pages on the website
// show it. ytorg reads them, and removes entries, through the browser's
// YouTube login (see watchlater.go). It needs YouTube's watch history to be on.

import (
	"errors"
	"fmt"
	"time"
)

type watchedList struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Videos []webItem `json:"videos"`
}

// scanWatched finds the watched videos in the given playlists ("WL" for
// Watch Later). titles names them for the report.
func (a *App) scanWatched(ids []string, titles map[string]string, percent int) ([]watchedList, error) {
	w, err := a.newYTWeb()
	if err != nil {
		return nil, err
	}
	var out []watchedList
	total, anyProgress := 0, false
	for _, id := range ids {
		if err := a.ctx.Err(); err != nil {
			return out, err
		}
		title := titles[id]
		if title == "" {
			title = sourceName(id)
		}
		a.logf("Reading %q...\n", title)
		items, err := w.playlistProgress(id)
		if err != nil {
			return out, fmt.Errorf("reading %q: %w", title, err)
		}
		l := watchedList{ID: id, Title: title, Videos: []webItem{}}
		for _, it := range items {
			if it.Percent > 0 {
				anyProgress = true
			}
			if it.Percent >= percent {
				l.Videos = append(l.Videos, it)
			}
		}
		a.logf("  %d videos, %d watched (%d%% or more)\n", len(items), len(l.Videos), percent)
		total += len(l.Videos)
		if len(l.Videos) > 0 {
			out = append(out, l)
		}
	}
	a.logf("Found %d watched videos. Review them, then remove the ones you want gone.\n", total)
	if !anyProgress && total == 0 {
		a.logln("No video showed any watch progress. Is your YouTube watch history turned on? (youtube.com → History)")
	}
	return out, nil
}

// removeWatched removes the given entries and remembers the videos as
// watched, so that ytorg does not suggest or copy them again.
func (a *App) removeWatched(lists []watchedList) error {
	w, err := a.newYTWeb()
	if err != nil {
		return err
	}
	var errs []error
	now := time.Now().UTC()
	removed := 0
	for _, l := range lists {
		if len(l.Videos) == 0 {
			continue
		}
		a.logf("Removing %d watched videos from %q...\n", len(l.Videos), l.Title)
		done, err := w.remove(l.ID, l.Videos)
		for _, it := range done {
			removed++
			v := a.state.Videos[it.VideoID]
			if v == nil {
				continue
			}
			v.WatchedAt = now
			v.Planned = nil
			if r := v.Sources[l.ID]; r != nil {
				r.GoneAt = now
			}
			if c := v.Copies[l.ID]; c != nil {
				c.Missing, c.VerifiedAt = true, time.Time{}
			}
			if v.MoveFrom == l.ID {
				v.MoveFrom = ""
			}
		}
		a.dirty = true
		_ = a.checkpoint()
		if err != nil {
			errs = append(errs, fmt.Errorf("%q: %w", l.Title, err))
		}
	}
	a.logf("Removed %d watched videos.\n", removed)
	return errors.Join(errs...)
}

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

// archivePlaylist finds or creates the archive playlist for watched videos.
func (a *App) archivePlaylist(name string) (string, error) {
	if id := a.state.Playlists[name]; id != "" {
		return id, nil
	}
	if !a.hasToken() {
		return "", errors.New("to move watched videos to an archive playlist, ytorg must be signed in to YouTube (Connections), so it can find or create that playlist. Or choose \"just remove\"")
	}
	yt, err := a.youtube()
	if err != nil {
		return "", err
	}
	pls, err := yt.myPlaylists()
	if err != nil {
		return "", err
	}
	for _, p := range pls {
		if p.Title == name {
			return p.ID, nil
		}
	}
	id, err := yt.createPlaylist(name, a.cfg.Privacy)
	if err != nil {
		return "", fmt.Errorf("creating the archive playlist %q: %w", name, err)
	}
	a.logf("Created the archive playlist %q (%s)\n", name, a.cfg.Privacy)
	return id, nil
}

// isKept reports whether "Remove watched" must leave a playlist alone.
func (a *App) isKept(id, title string) bool {
	for _, k := range a.cfg.KeepPlaylists {
		if k == id || k == title {
			return true
		}
	}
	for _, x := range a.state.Archives {
		if x == id {
			return true
		}
	}
	return false
}

// removeWatched removes the given entries and remembers the videos as
// watched, so that ytorg does not suggest or copy them again. With an
// archive name, the videos are first added to that playlist, and only those
// found there afterwards are removed.
func (a *App) removeWatched(lists []watchedList, archive string) error {
	w, err := a.newYTWeb()
	if err != nil {
		return err
	}
	inArchive := map[string]bool{}
	var archiveID string
	if archive != "" {
		archive = renderName(archive, time.Now(), "")
		if archiveID, err = a.archivePlaylist(archive); err != nil {
			return err
		}
		a.state.Playlists[archive] = archiveID
		if !slicesContains(a.state.Archives, archiveID) {
			a.state.Archives = append(a.state.Archives, archiveID)
		}
		a.dirty = true
		_ = a.checkpoint()
		present, err := w.playlistProgress(archiveID)
		if err != nil {
			return fmt.Errorf("reading the archive playlist: %w", err)
		}
		for _, it := range present {
			inArchive[it.VideoID] = true
		}
		var add []string
		seen := map[string]bool{}
		for _, l := range lists {
			for _, it := range l.Videos {
				if !inArchive[it.VideoID] && !seen[it.VideoID] {
					seen[it.VideoID] = true
					add = append(add, it.VideoID)
				}
			}
		}
		if len(add) > 0 {
			a.logf("Adding %d videos to the archive playlist %q...\n", len(add), archive)
			addErr := w.add(archiveID, add)
			// Check what really arrived, and remove only those from the other playlists.
			present, err = w.playlistProgress(archiveID)
			if err != nil {
				return errors.Join(addErr, fmt.Errorf("reading the archive playlist to check: %w", err))
			}
			for _, it := range present {
				inArchive[it.VideoID] = true
			}
			if addErr != nil {
				a.logf("Adding to the archive stopped: %v\n", addErr)
			}
		}
	}
	var errs []error
	now := time.Now().UTC()
	removed, notArchived := 0, 0
	for _, l := range lists {
		var rm []webItem
		for _, it := range l.Videos {
			if archive != "" && !inArchive[it.VideoID] {
				notArchived++
				continue
			}
			rm = append(rm, it)
		}
		if len(rm) == 0 || l.ID == archiveID {
			continue
		}
		a.logf("Removing %d watched videos from %q...\n", len(rm), l.Title)
		done, err := w.remove(l.ID, rm)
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
	if archive != "" {
		a.logf("Moved %d watched videos to %q.\n", removed, archive)
	} else {
		a.logf("Removed %d watched videos.\n", removed)
	}
	if notArchived > 0 {
		errs = append(errs, fmt.Errorf("%d videos were not found in the archive playlist, so they were left where they were", notArchived))
	}
	return errors.Join(errs...)
}

func slicesContains(list []string, x string) bool {
	for _, y := range list {
		if y == x {
			return true
		}
	}
	return false
}

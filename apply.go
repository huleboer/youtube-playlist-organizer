package main

import (
	"errors"
	"flag"
	"fmt"
	"google.golang.org/api/googleapi"
	"time"
)

func (a *App) cmdApply(args []string) error {
	fl := flag.NewFlagSet("apply", flag.ExitOnError)
	dry := fl.Bool("dry-run", false, "only show what would be done and what it costs in quota")
	fl.Usage = func() {
		fmt.Fprintln(fl.Output(), "Usage: ytorg apply [--dry-run] plan.tsv\n\nCopies videos into playlists. Never removes anything.")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	if fl.NArg() != 1 {
		fl.Usage()
		return fmt.Errorf("give the plan file")
	}
	lines, err := readPlan(fl.Arg(0))
	if err != nil {
		return err
	}
	return a.runApply(lines, *dry)
}

// runApply copies each video into its target playlist. It never removes anything.
func (a *App) runApply(lines []planLine, dry bool) error {

	// Group by target, keeping the order of the file.
	var order []string
	byTarget := map[string][]string{}
	for _, l := range lines {
		if _, ok := byTarget[l.Target]; !ok {
			order = append(order, l.Target)
		}
		byTarget[l.Target] = append(byTarget[l.Target], l.VideoID)
	}

	yt, err := a.youtube()
	if err != nil {
		return err
	}
	// Reuse playlists that already exist with the same title.
	existing, err := yt.myPlaylists()
	if err != nil {
		if isQuotaErr(err) {
			return newQuotaError(0, len(lines), "copies")
		}
		return err
	}
	ids := map[string]string{}
	for _, p := range existing {
		if _, dup := ids[p.Title]; !dup {
			ids[p.Title] = p.ID
		}
	}

	// Work out what is still to do, skipping copies already made.
	type job struct{ target, video string }
	var jobs []job
	newPlaylists := 0
	for _, t := range order {
		pid := ids[t]
		if pid == "" {
			newPlaylists++
		}
		for _, vid := range byTarget[t] {
			if v := a.state.Videos[vid]; v != nil && pid != "" && v.Copies[pid] != nil && !v.Copies[pid].Missing {
				continue
			}
			jobs = append(jobs, job{t, vid})
		}
	}
	cost := newPlaylists*costWrite + len(jobs)*costWrite
	a.logf("%d videos in the plan, %d already copied, %d to copy into %d playlists (%d new).\n",
		len(lines), len(lines)-len(jobs), len(jobs), len(order), newPlaylists)
	a.logf("Estimated quota: %d units; about %d left today (YouTube allows %d a day, ~%d copies).\n",
		cost, a.quotaLeft(), dailyQuota, dailyQuota/costWrite-4)
	if days := (cost + dailyQuota - 1) / dailyQuota; days > 1 {
		a.logf("This needs about %d days: run the same command once a day until it is done.\n", days)
	}
	if dry || len(jobs) == 0 {
		return nil
	}

	// Existing target playlists may already hold some of the videos
	// (added by hand, or before ytorg's state was saved): don't add duplicates.
	present := map[string]map[string]string{} // playlist ID -> video ID -> item ID
	loadPresent := func(pid string) error {
		if present[pid] != nil {
			return nil
		}
		items, err := yt.playlistItems(pid)
		if err != nil {
			return err
		}
		m := map[string]string{}
		for _, it := range items {
			m[it.VideoID] = it.ItemID
		}
		present[pid] = m
		return nil
	}

	done, skipped, failed := 0, 0, 0
	for i, j := range jobs {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		pid := ids[j.target]
		if pid == "" {
			newID, err := yt.createPlaylist(j.target, a.cfg.Privacy)
			if err != nil {
				if isQuotaErr(err) {
					return newQuotaError(done, len(jobs)-i, "copies")
				}
				return fmt.Errorf("creating playlist %q: %w", j.target, err)
			}
			pid = newID
			ids[j.target] = pid
			present[pid] = map[string]string{}
			a.logf("Created playlist %q (%s)\n", j.target, a.cfg.Privacy)
		}
		a.state.Playlists[j.target] = pid
		if err := loadPresent(pid); err != nil {
			if isQuotaErr(err) {
				return newQuotaError(done, len(jobs)-i, "copies")
			}
			return err
		}
		v := a.state.video(j.video)
		if v.Copies == nil {
			v.Copies = map[string]*Copy{}
		}
		if itemID, ok := present[pid][j.video]; ok {
			v.Copies[pid] = &Copy{PlaylistTitle: j.target, ItemID: itemID, CopiedAt: time.Now().UTC()}
			skipped++
			v.Planned.Remove(j.target)
			a.dirty = true
			continue
		}
		itemID, err := a.insertWithRetry(yt, pid, j.video)
		if err != nil {
			if isQuotaErr(err) {
				_ = a.checkpoint()
				return newQuotaError(done, len(jobs)-i, "copies")
			}
			switch apiReason(err) {
			case "videoNotFound", "forbidden", "playlistItemsNotAccessible", "videoNotFoundOrPrivate":
				v.Unavailable = true
				failed++
				a.logf("  skipped %s %q: %s\n", j.video, v.Title, apiReason(err))
				a.dirty = true
				continue
			}
			return fmt.Errorf("adding %s to %q: %w", j.video, j.target, err)
		}
		present[pid][j.video] = itemID
		v.Copies[pid] = &Copy{PlaylistTitle: j.target, ItemID: itemID, CopiedAt: time.Now().UTC()}
		v.Planned.Remove(j.target)
		done++
		if err := a.checkpoint(); err != nil {
			return err
		}
		a.logf("  [%d/%d] %s <- %s\n", i+1, len(jobs), j.target, truncate(v.Title, 70))
	}
	a.logf("Copied %d videos", done)
	if skipped > 0 {
		a.logf(", %d were already there", skipped)
	}
	if failed > 0 {
		a.logf(", %d unavailable (deleted/private)", failed)
	}
	a.logln(".\nNext: verify the copies on YouTube.")
	return nil
}

// insertWithRetry adds a video to a playlist. YouTube sometimes answers 409
// ("already exists" or "aborted") or 5xx right after a playlist is created or
// changed, although the video is not in it. Then ytorg waits, checks whether
// the video arrived after all, and tries again.
func (a *App) insertWithRetry(yt *YT, pid, video string) (string, error) {
	waits := []time.Duration{3 * time.Second, 8 * time.Second, 20 * time.Second, 45 * time.Second}
	for attempt := 0; ; attempt++ {
		itemID, err := yt.insertItem(pid, video)
		if err == nil || isQuotaErr(err) || !transientInsertErr(err) || attempt == len(waits) {
			return itemID, err
		}
		a.logf("  YouTube answered %q for %s; waiting %s and checking...\n", apiReason(err), video, waits[attempt])
		select {
		case <-a.ctx.Done():
			return "", a.ctx.Err()
		case <-time.After(waits[attempt]):
		}
		items, rerr := yt.playlistItems(pid)
		if rerr != nil {
			return "", rerr
		}
		for _, it := range items {
			if it.VideoID == video {
				return it.ItemID, nil // it got there after all
			}
		}
	}
}

func transientInsertErr(err error) bool {
	var g *googleapi.Error
	if !errors.As(err, &g) {
		return false
	}
	return g.Code == 409 || g.Code >= 500 || apiReason(err) == "backendError"
}

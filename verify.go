package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// verifyCopies reads every playlist ytorg copied into and marks each copy
// as verified or missing.
func (a *App) verifyCopies(yt *YT) (verified, missing int, err error) {
	pids := map[string]string{}
	for _, v := range a.state.Videos {
		for pid, c := range v.Copies {
			pids[pid] = c.PlaylistTitle
		}
	}
	now := time.Now().UTC()
	for pid, title := range pids {
		items, err := yt.playlistItems(pid)
		if err != nil {
			if isQuotaErr(err) {
				return 0, 0, newQuotaError(0, len(pids), "playlist reads")
			}
			if apiReason(err) == "playlistNotFound" {
				a.logf("Playlist %q was deleted on YouTube.\n", title)
				items = nil
			} else {
				return 0, 0, fmt.Errorf("reading playlist %q: %w", title, err)
			}
		}
		there := map[string]string{}
		for _, it := range items {
			there[it.VideoID] = it.ItemID
		}
		for _, v := range a.state.Videos {
			c := v.Copies[pid]
			if c == nil {
				continue
			}
			if itemID, ok := there[v.ID]; ok {
				c.ItemID, c.VerifiedAt, c.Missing = itemID, now, false
				verified++
			} else {
				c.VerifiedAt, c.Missing = time.Time{}, true
				if !v.WatchedAt.IsZero() {
					continue // removed as watched on purpose
				}
				missing++
				v.Planned.Add(c.PlaylistTitle) // planned again, so the next copy run adds it back
			}
		}
	}
	a.dirty = true
	return verified, missing, nil
}

func (a *App) cmdVerify(args []string) error {
	fl := flag.NewFlagSet("verify", flag.ExitOnError)
	src := fl.String("source", "WL", "source list to report on: WL or an imported playlist ID")
	out := fl.String("o", "safe-to-remove.tsv", "write the videos that are safe to remove from the source here")
	fl.Parse(args)
	safe, err := a.runVerify(*src)
	if err != nil || len(safe) == 0 {
		return err
	}
	if err := writeSafeList(*out, safe, *src); err != nil {
		return err
	}
	a.logf("\nList written to %s.\n", *out)
	if *src == "WL" {
		a.logln("YouTube does not let programs remove videos from Watch Later; remove them in the YouTube app or website.\n" +
			"Run \"ytorg import\" afterwards: videos you removed are then marked as gone.")
	} else {
		a.logf("Remove them from the source with: ytorg prune --source %s\n", *src)
	}
	return nil
}

// runVerify checks every copy on YouTube and returns the videos of src that
// have a verified copy elsewhere.
func (a *App) runVerify(src string) ([]*Video, error) {
	yt, err := a.youtube()
	if err != nil {
		return nil, err
	}
	verified, missing, err := a.verifyCopies(yt)
	if err != nil {
		return nil, err
	}
	a.logf("Copies found on YouTube: %d. Missing: %d.\n", verified, missing)
	if missing > 0 {
		a.logln(`Videos whose copy is missing are planned again (GUI: "To organize"; CLI: the next "ytorg plan").`)
		for _, v := range a.state.Videos {
			for _, c := range v.Copies {
				if c.Missing {
					a.logf("  missing: %s  %s -> %s\n", v.ID, truncate(v.Title, 60), c.PlaylistTitle)
				}
			}
		}
	}

	inSrc := a.state.inSource(src)
	var safe, notCopied []*Video
	for _, v := range inSrc {
		if v.safeToRemove(src) {
			safe = append(safe, v)
		} else if !v.Unavailable {
			notCopied = append(notCopied, v)
		}
	}
	a.logf("\n%s (as of the last import): %d videos\n", sourceName(src), len(inSrc))
	a.logf("  %4d copied and verified - safe to remove from %s\n", len(safe), sourceName(src))
	a.logf("  %4d not copied yet\n", len(notCopied))
	if len(inSrc)-len(safe)-len(notCopied) > 0 {
		a.logf("  %4d deleted/private on YouTube\n", len(inSrc)-len(safe)-len(notCopied))
	}
	return safe, nil
}

func writeSafeList(path string, vids []*Video, src string) error {
	if path == "" {
		return errors.New("no output file")
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintf(w, "# Videos in %s whose copy ytorg verified on %s\n# video_id\tcopied_to\tchannel\ttitle\turl\n",
		sourceName(src), time.Now().Format("2006-01-02 15:04"))
	sort.SliceStable(vids, func(i, j int) bool { return vids[i].Title < vids[j].Title })
	for _, v := range vids {
		var to []string
		for _, c := range v.verifiedElsewhere(src) {
			to = append(to, c.PlaylistTitle)
		}
		sort.Strings(to)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\thttps://youtu.be/%s\n", v.ID, clean(strings.Join(to, ", ")),
			clean(v.Channel), clean(v.Title), v.ID)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}

func (a *App) cmdPrune(args []string) error {
	fl := flag.NewFlagSet("prune", flag.ExitOnError)
	src := fl.String("source", "", "playlist ID to remove verified videos from (required; Watch Later is not possible)")
	yes := fl.Bool("yes", false, "really remove; without it, prune only shows what it would remove")
	fl.Parse(args)
	if *src == "" {
		return errors.New("--source PLAYLIST_ID is required")
	}
	return a.runPrune(*src, *yes, false)
}

// runPrune removes from playlist src the videos that have a verified copy
// in another playlist. Without really it only lists them.
// runPrune removes videos from src that have verified copies elsewhere. With
// onlyMoves it removes only the videos marked for a move from src.
func (a *App) runPrune(src string, really, onlyMoves bool) error {
	if strings.EqualFold(src, "WL") {
		return a.pruneWatchLater(really, onlyMoves)
	}
	yt, err := a.youtube()
	if err != nil {
		return err
	}
	// Always re-check the copies on YouTube right before removing anything.
	if _, _, err := a.verifyCopies(yt); err != nil {
		return err
	}
	items, err := yt.playlistItems(src)
	if err != nil {
		if isQuotaErr(err) {
			return newQuotaError(0, 1, "reads")
		}
		return err
	}
	type rm struct {
		item plItem
		to   []string
	}
	var todo []rm
	for _, it := range items {
		v := a.state.Videos[it.VideoID]
		if v == nil || !v.safeToRemove(src) || (onlyMoves && v.MoveFrom != src) {
			continue
		}
		var to []string
		for _, c := range v.verifiedElsewhere(src) {
			to = append(to, c.PlaylistTitle)
		}
		if len(to) > 0 {
			todo = append(todo, rm{it, to})
		}
	}
	a.logf("%d of %d videos in %s have a verified copy elsewhere.\n", len(todo), len(items), src)
	if len(todo) == 0 {
		return nil
	}
	if !really {
		for _, r := range todo {
			a.logf("  would remove %s %q (copy in %s)\n", r.item.VideoID, truncate(r.item.Title, 60), strings.Join(r.to, ", "))
		}
		a.logf("Quota: %d units. Run again with --yes to remove them.\n", len(todo)*costWrite)
		return nil
	}
	for i, r := range todo {
		if err := yt.deleteItem(r.item.ItemID); err != nil {
			if isQuotaErr(err) {
				_ = a.checkpoint()
				return newQuotaError(i, len(todo)-i, "removals")
			}
			return fmt.Errorf("removing %s: %w", r.item.VideoID, err)
		}
		if v := a.state.Videos[r.item.VideoID]; v != nil {
			if v.Sources[src] != nil {
				v.Sources[src].GoneAt = time.Now().UTC()
			}
			if v.MoveFrom == src {
				v.MoveFrom = ""
			}
		}
		_ = a.checkpoint()
		a.logf("  [%d/%d] removed %s\n", i+1, len(todo), truncate(r.item.Title, 70))
	}
	return nil
}

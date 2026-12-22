package main

import (
	"flag"
	"sort"
)

func (a *App) cmdStatus(args []string) error {
	fl := flag.NewFlagSet("status", flag.ExitOnError)
	fl.Parse(args)

	sources := map[string]bool{}
	for _, v := range a.state.Videos {
		for s := range v.Sources {
			sources[s] = true
		}
	}
	names := make([]string, 0, len(sources))
	for s := range sources {
		names = append(names, s)
	}
	sort.Strings(names)
	if len(names) == 0 {
		a.logln("Nothing imported yet. Start with: ytorg import")
	}
	for _, s := range names {
		in := a.state.inSource(s)
		copied, verified, unavailable, classified := 0, 0, 0, 0
		for _, v := range in {
			if v.hasCopy(s) {
				copied++
			}
			if len(v.verifiedElsewhere(s)) > 0 {
				verified++
			}
			if v.Unavailable {
				unavailable++
			}
			if v.AICategory != "" {
				classified++
			}
		}
		a.logf("%s: %d videos (at last import)\n", sourceName(s), len(in))
		a.logf("  copied: %d   verified: %d   not copied: %d   deleted/private: %d   AI-categorized: %d\n",
			copied, verified, len(in)-copied-unavailable, unavailable, classified)
	}

	perPl := map[string]int{}
	for _, v := range a.state.Videos {
		for _, c := range v.Copies {
			perPl[c.PlaylistTitle]++
		}
	}
	if len(perPl) > 0 {
		pl := make([]string, 0, len(perPl))
		for t := range perPl {
			pl = append(pl, t)
		}
		sort.Strings(pl)
		a.logln("\nPlaylists filled by ytorg:")
		for _, t := range pl {
			a.logf("  %4d  %s\n", perPl[t], t)
		}
	}
	a.logf("\nQuota used today (by ytorg, estimate): %d of %d units; resets in %s.\n",
		dailyQuota-a.quotaLeft(), dailyQuota, untilQuotaReset())
	return nil
}

func (a *App) cmdPlaylists(args []string) error {
	fl := flag.NewFlagSet("playlists", flag.ExitOnError)
	fl.Parse(args)
	yt, err := a.youtube()
	if err != nil {
		return err
	}
	pls, err := yt.myPlaylists()
	if err != nil {
		return err
	}
	sort.Slice(pls, func(i, j int) bool { return pls[i].Title < pls[j].Title })
	for _, p := range pls {
		a.logf("%-36s %5d  %-9s %s\n", p.ID, p.Count, p.Privacy, p.Title)
	}
	return nil
}

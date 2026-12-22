// ytorg organizes a large YouTube "Watch later" list (or any playlist) into
// smaller playlists. It only ever copies videos into the new playlists; removal
// from the source is a separate, explicit step that is only offered for videos
// whose copy has been verified on YouTube.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
)

const usageText = `ytorg - split a huge YouTube Watch Later list into smaller playlists

Usage: ytorg <command> [flags]

Typical run (repeat whenever Watch Later has grown):
  ytorg import                 read Watch Later (via yt-dlp + browser cookies)
  ytorg plan --by month        write plan.tsv: one line per video -> target playlist
  (edit plan.tsv in any editor: change targets, delete lines, reorder)
  ytorg apply plan.tsv         COPY videos into the target playlists (never deletes)
  ytorg verify                 check on YouTube that every copy really is there

Run "ytorg" without a command to open the graphical interface in your browser.

Commands:
  gui         open the graphical interface (the default)
  export      back up all your playlists and Watch Later to HTML, CSV and JSON
  init        write a default config file and show the setup steps
  auth        sign in to your YouTube account (OAuth, opens a browser)
  import      read the source list (Watch Later, a Takeout CSV or a playlist)
  categories  let the AI propose a category list that fits your videos
  plan        suggest a target playlist per video (by month, AI or both)
  apply       copy videos into playlists as written in a plan file
  verify      confirm copies exist; list videos that are safe to remove
  prune       remove verified copies from a normal source playlist (not WL)
  status      show what is imported, planned, copied and verified
  playlists   list your playlists

Run "ytorg <command> -h" for the flags of a command.
Data directory: $YTORG_DIR, default ~/.config/ytorg (Linux) or %AppData%\ytorg (Windows)

Written by AI (Claude); no human has read or reviewed the code. See README.md.
`

func main() {
	if len(os.Args) < 2 {
		os.Args = append(os.Args, "gui")
	}
	if os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help" {
		fmt.Print(usageText)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	app, err := newApp(ctx)
	if err != nil {
		fail(err)
	}
	cmd, args := os.Args[1], os.Args[2:]
	commands := map[string]func([]string) error{
		"gui":        app.cmdGUI,
		"export":     app.cmdExport,
		"init":       app.cmdInit,
		"categories": app.cmdCategories,
		"auth":       app.cmdAuth,
		"import":     app.cmdImport,
		"plan":       app.cmdPlan,
		"apply":      app.cmdApply,
		"verify":     app.cmdVerify,
		"prune":      app.cmdPrune,
		"status":     app.cmdStatus,
		"playlists":  app.cmdPlaylists,
	}
	run, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usageText)
		os.Exit(2)
	}
	err = run(args)
	if serr := app.saveState(); serr != nil && err == nil {
		err = serr
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	var q *quotaError
	if errors.As(err, &q) {
		fmt.Fprintln(os.Stderr, q.Error())
		os.Exit(3)
	}
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

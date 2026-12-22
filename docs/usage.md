# Using ytorg

> Made with AI and not reviewed by a human: use it at your own risk (see the [README](../README.md)).
> **Make a backup first, and try everything on a few videos before you run it on all of them.**

Start ytorg (`ytorg` on Linux, `ytorg.exe` on Windows). It opens in your browser. Keep its
console window open while you use it; closing it (or Ctrl+C) quits. If anything is missing
(YouTube sign-in, yt-dlp, AI), the **Connections** window opens and tells you what to do.

## The normal round

1. **Backup / export** (top right): save all your playlists as an HTML page with clickable
   links, plus CSV and JSON. You choose the folder and file name.
2. **Import… → Watch Later**: reads your Watch Later list with yt-dlp.
3. **Suggest targets**, in the *To organize* tab:
   * **By topic (AI)**: a topic playlist for each video, plus a playlist per conference for
     recorded talks, plus up to two other topics that also fit.
   * **Topic and month (AI)**: both at once: the topic playlists *and* a playlist for the month
     you added the video, e.g. `Security 2025` and `WL 26-12`. Handy together with
     *Remove watched*: you can browse by topic, or work through a month and clean it up.
   * **By month**: one playlist per month you added the videos, e.g. `WL 26-12`.
   * **Month + topic in one name**: one playlist per month and topic, e.g. `WL 26-12 Security`.

   yt-dlp doesn't tell when you *added* a video, so for the first import every video gets the
   month of that import. For real months, import a Google Takeout file the first time (see the
   end of this page); later imports date new videos correctly.

   Select some rows first to get suggestions for just those videos.
4. **Review.** Each target playlist is a chip: **×** removes it, the *+ add* box adds another.
   Select rows to **Add**, **Remove** or **Clear all** for many videos at once. The left
   column shows each playlist and how many videos it gets; click one to show only those.
   * New suggestions replace earlier ones. With **keep my edits** ticked, targets you set or
     changed yourself are kept. **Clear targets** starts over.
   * Your targets are saved, so you can close ytorg and continue the review later.
5. **Copy ▶** or **Move ▶** (with rows selected, only those videos):
   * **Copy** adds the videos to the playlists and never removes anything.
   * **Move** copies, reads the playlists back from YouTube to check that *every* copy is
     there, and only then removes each video from the list it came from (Watch Later
     included). A video with a missing copy stays where it is.

   A big list takes several days; see [the daily quota](#the-daily-quota-and-how-to-resume).
6. After **Copy**: the *Copied, not verified* tab → **Verify on YouTube** checks the copies;
   the *Safe to remove* tab → **Remove these…** removes the verified ones from the original list.

Run the round again whenever Watch Later has grown: ytorg remembers what it has done, so it
only suggests and copies new videos, and new videos go into the existing playlists.

**Tip: try it small first.** Tick 2–3 videos, click **Move**, and check the result on YouTube
before you select more.

## Reorganizing other playlists

Any of your playlists can be sorted the same way as Watch Later, for example one that has
grown too big, or an "Inbox" playlist you save new videos to:

1. Pick it in the list at the top left. Watch Later comes first; below it are the playlists
   you have imported, then all your other playlists. Picking one of those imports it.
   (Or use **Import…**, where you can also paste a link to someone else's public playlist, to copy from it.)
2. The list at the top left now shows that playlist. Suggest, review, **Copy** or **Move** as usual.
   **Move** removes each video from that playlist once all its copies are checked.

Switch between Watch Later and your other imported playlists with the list at the top left.
Import a playlist again to pick up videos added to it since.

## The daily quota, and how to resume

YouTube limits how much each Google Cloud project may do per day. This is the main thing
that makes a big clean-up slow, so here is how it works.

**What it costs.** You get **10,000 units a day**:

| Action | Cost |
|---|---|
| Copy one video into a playlist | 50 units |
| Create a new playlist | 50 units |
| Remove a video from a normal playlist | 50 units |
| Read a playlist, or details of videos | 1 unit per 50 videos |
| Remove a video from Watch Later | free (it doesn't use the official API) |

So **about 195 copies a day**. A video that goes into three playlists (topic, second topic,
conference) is three copies. 500 videos with two or three playlists each are around 1,000
copies: about **5 days**.

**The counter** at the top shows how many units are left today, about how many copies that is,
and when the quota resets, in your own time (e.g. *"2,350 of 10,000 left · ~47 copies · resets
in 6 h 12 min (09:00)"*). Before a job starts, **Copy** and **Move** show what it needs. If it
needs more than is left today, a warning says how many days it will take and how to resume.

**When the quota runs out**, ytorg stops cleanly with a message like
*"YouTube API daily quota used up after 160 copies; 754 still to do"*. Nothing is lost:

* Every copy is saved the moment it is made.
* **Move** removes nothing from the original list until all of its copies are done. So after
  a stop, your videos are still in Watch Later, and some of them are also in the new playlists.

**To resume:** wait until the quota resets at **midnight Pacific time** (09:00 in Central
Europe, 08:00 in the UK; the message says how long), start ytorg if it isn't running, and click
the same button again (**Copy** or **Move**). ytorg skips everything already copied, reuses
the playlists it created, and carries on. If you used **Move**, the button shows how many
videos are copied and *waiting* to be removed; they are removed once their copies are done
and checked. Repeat each day until it is finished.

**Make each day's batch finish: "Select what fits today".** This button ticks as many
videos (in the order shown) as today's remaining quota can copy and move completely. Then
click **Move** (or **Copy**). Do the same the next day. With **Move** this way, Watch Later
shrinks every day, instead of all at once when the whole job is finished.

**Good to know:**

* The quota is per Google Cloud project, not per computer: running ytorg on two computers
  with the same project shares the same 10,000 units.
* ytorg counts the units itself. If something else uses the same project, YouTube may stop
  earlier than ytorg expects; that is harmless, it just stops sooner.
* Google can grant a higher quota, but only after a review of your app. For a personal
  tool, waiting a few days is easier.
* If YouTube answers with a temporary error instead (it sometimes does right after a
  playlist is created), ytorg waits a few seconds, checks, and tries again by itself.

## Removing watched videos

**✓ Remove watched…** (top right) finds videos you have already watched and moves them out of
the way:

1. Choose where to look: Watch Later, one playlist, or **all your playlists**.
2. Choose what counts as watched, e.g. **90 %** of the video (the default).
3. Choose what happens to them: **moved to an archive playlist** (the default, `Watched archive`,
   created the first time) or **just removed**. When moving, ytorg adds them to the archive
   first, checks that they are really there, and only then removes them from the other playlists.
   The name may contain `{yyyy}` and `{mm}`, e.g. `Watched {yyyy}` for one archive per year.
4. **Playlists to keep**: tick the playlists the cleanup should never touch. The archive
   playlists are always left alone.
5. **Find watched videos** lists them per playlist, with how much you watched. Untick any you
   want to keep, then **Move / remove selected**.

All of these are saved as settings (`watched_percent`, `archive_playlist`, `keep_playlists`
in **Advanced**).

ytorg remembers removed videos as watched, so it won't suggest or copy them again. How much
you have watched comes from the red bar YouTube shows under each thumbnail, which ytorg reads
through your browser's YouTube login (unofficial, no quota). It needs your YouTube **watch
history** to be turned on; videos watched while history was paused show no progress.

## Removing from Watch Later

YouTube's official API can't change Watch Later. ytorg removes videos from it the way the
YouTube website does: it uses your browser's YouTube login (read by yt-dlp into a private
temporary file that is deleted right away) and sends the same request the website sends.
Afterwards it reads Watch Later again to confirm the videos are gone.

This is **unofficial**. If Google changes it, ytorg stops with a message, and you can still
remove the videos by hand: in the *Safe to remove* tab each title opens the video inside
Watch Later, where *⋮ → Remove from Watch later* is one click.

## The AI topics

* **Connections → AI suggestions** holds the category list (one per line; the names become
  playlist names). The default list is detailed for IT (Go, Python, Kubernetes, AWS, GCP,
  Security…) plus broad ones for everything else.
* **✨ Suggest categories from my videos** lets the AI read all your titles and propose a list
  that fits *your* videos. Edit it and click **Save**.
* *Also add up to N other categories*, *conference playlists* and *certification playlists*
  control how many playlists a video can go into. With certification playlists on, a video
  that prepares you for a certification exam (course, study guide, exam tips) also goes into
  e.g. `Cert CKA`, `Cert AWS SAA` or `Cert RHCE` (`names.certification` sets the name).
* Each video is only sent to the AI once. When you change the categories, the videos are
  asked about again.

## Playlist names and size

* A playlist gets at most **50 videos** (`max_per_playlist`; easier to browse on a TV).
* A topic with more videos is split by the date the videos were **published**: quiet years
  together (`Security 2019–2022`), one per busy year (`Security 2024`), months in a busy year
  (`Security 2025-01–06`), and days or times for a burst of uploads such as a conference.
* New playlists are **private** (`privacy`); you still see them on your own TV when signed in.
* A target with the same name as one of your existing playlists adds to it.

**Advanced** (top right) edits all settings in `config.yaml` directly.

## Backups

**Backup / export** writes three files with the same name, wherever you choose:

* `.html`: every playlist, every video as a link named by its title, with a filter box.
  Opened links change colour, so you can work through a list.
* `.csv`: one row per video, for spreadsheets.
* `.json`: the same data for other programs.

The **Backups** tab lists the backups you have made. Reading your playlists for a backup
costs about 1 quota unit per 50 videos.

## Command line

Everything in the interface can also be done in a terminal. `ytorg help` lists the commands,
and `ytorg <command> -h` shows the options of one:

```sh
ytorg import                      # read Watch Later (or: --takeout FILE, --playlist ID)
ytorg plan --by ai -o plan.tsv    # write suggestions to a file you can edit
ytorg apply plan.tsv              # copy (add --dry-run to see the cost first)
ytorg verify                      # check the copies
ytorg prune --source PLAYLIST_ID  # show what would be removed; add --yes to remove
ytorg export -o ~/Documents --name my-backup
ytorg status
```

In a plan file, separate several playlists for one video with ` | `.

**First run with Google Takeout:** yt-dlp doesn't tell when you *added* each video. For real
"added" dates (used by *By month*), export Watch Later from <https://takeout.google.com>
(only *YouTube and YouTube Music → playlists*) and use **Import… → Takeout CSV**.

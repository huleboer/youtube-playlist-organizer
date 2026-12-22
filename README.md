# ytorg: split a huge YouTube "Watch Later" into small playlists

> [!WARNING]
> **A small personal tool, made with AI. Use it at your own risk.**
>
> I made this for my own use, with an AI (Claude, in Claude Code). The AI wrote all of the
> code and documentation. **No human has read or reviewed the code.** It has been tried on
> one Watch Later list, on Linux, and parts of it have not been tested at all (see
> [Testing status](#testing-status)). It changes your YouTube playlists, so **make a
> backup first** and try it on a few videos before you let it loose on everything.
> It comes with no warranty and no support (see [LICENSE](LICENSE)).

Watch Later on YouTube grows forever and is hard to browse, especially on a TV. ytorg copies
or moves the videos into smaller playlists that you can find easily:

* **By topic**: an AI (Gemini, Claude Code or the Claude API) suggests a topic for each video,
  e.g. "Kubernetes & Containers", "Python", "Security". A video can go into more than one.
* **By conference**: recorded talks also go into a playlist per event, e.g. "DevConf.CZ 2025".
* **By certification**: exam-prep videos also go into e.g. "Cert CKA", "Cert AWS SAA", "Cert RHCE".
* **By month** you added them, e.g. "WL 26-12", if you prefer that.
* **Big topics are split by date**, e.g. "Security 2024", "Security 2025-01–06".
* **Topic and month together**: each video in its topic playlists *and* a month playlist.
* **Clean up watched videos** (e.g. 90% or more watched) in one playlist or all of them: they are
  moved to an archive playlist, and playlists you want to keep are left alone.

It works on Watch Later and on any of your other playlists. You review every suggestion in a
local web page before anything happens on YouTube.

![ytorg runs in your browser, on your own computer](docs/overview.svg)

## Safety first

* **Copy** never removes anything.
* **Move** copies, then reads the playlists back from YouTube to check that *every* copy is
  really there, and only then removes the video from the original list.
* **Backup / export** saves all your playlists as an HTML page with clickable links, plus CSV and JSON.
* Everything runs on your own computer. Your keys and sign-ins stay in your own user folder.

## What you need

* Linux or Windows (macOS should work too, but is untested).
* A Google account, and about 10 minutes to register ytorg as your own private app in
  Google Cloud (free, no credit card). The [install guide](docs/install.md) walks you through it.
* [yt-dlp](https://github.com/yt-dlp/yt-dlp), to read Watch Later through your browser's YouTube login.
* Optional: an AI for the topic suggestions: a free Gemini API key, Claude Code, or a Claude API key.

## Get started

1. **[Install](docs/install.md)**: download or build ytorg, install yt-dlp, and do the one-time
   Google Cloud setup. Step-by-step instructions for both Linux and Windows.
2. **[Use it](docs/usage.md)**: import Watch Later, get suggestions, review them, copy or move.

Short version, once installed: run `ytorg` (or double-click `ytorg.exe` on Windows). It opens
in your browser, and the **Connections** window asks for everything it still needs.

## Two YouTube limits

1. **About 195 copies a day.** YouTube gives each Google Cloud project 10,000 "quota units" a
   day, and each copy costs 50. When they run out, ytorg stops cleanly; click the same button
   the next day and it carries on. A big Watch Later takes a few days. See
   [the daily quota, and how to resume](docs/usage.md#the-daily-quota-and-how-to-resume).
2. **Watch Later is locked.** YouTube's official API can't read or change it. ytorg reads it with
   yt-dlp, and removes videos from it the way the YouTube website does, using your browser's
   YouTube login. That second part is **unofficial**: Google can change it at any time. If it
   stops working, ytorg says so and you remove the videos by hand (one click each).

## Testing status

Written by AI and tried by one person, in December 2026:

* **Works (used for real, on Linux):** reading Watch Later with yt-dlp, signing in to YouTube,
  topic suggestions with Claude Code, copying videos into new playlists, and stopping and
  continuing when the daily quota runs out.
* **Tested only with test data:** the interface, backups, several playlists per video, date-based names.
* **Not tested yet:** removing videos (Move, and removing from Watch Later); Gemini and the
  Claude API; Windows and macOS (it builds for them, but nobody has run it there).

Found a bug? Issues are welcome, but this is a hobby tool and may not get fixed.

## License

[BSD 3-Clause](LICENSE): free to use, change and share, with no warranty.

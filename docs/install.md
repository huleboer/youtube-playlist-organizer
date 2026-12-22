# Installing ytorg

> Made with AI and not reviewed by a human: use it at your own risk (see the [README](../README.md)).

You need four things. Steps 1 and 2 differ for Linux and Windows; steps 3 and 4 are the same.

1. [ytorg itself](#1-get-ytorg)
2. [yt-dlp](#2-install-yt-dlp), which reads your Watch Later list
3. [Your own Google Cloud app](#3-register-ytorg-with-google-once), so ytorg may change your playlists
4. Optional: [an AI](#4-optional-choose-an-ai) for the topic suggestions

---

## 1. Get ytorg

### Option A: download a ready-made program

Download the file for your system from the [Releases page](https://github.com/huleboer/youtube-playlist-organizer/releases):

| System | File |
|---|---|
| Windows | `ytorg-windows-amd64.exe` |
| Linux (normal PC) | `ytorg-linux-amd64` |
| Linux (ARM, e.g. Raspberry Pi) | `ytorg-linux-arm64` |

* **Windows:** rename it to `ytorg.exe` and put it in a folder of your own, e.g.
  `C:\Users\<you>\ytorg\`. Windows SmartScreen may warn that the file is from an unknown
  publisher, because it isn't signed: click **More info → Run anyway** if you trust it.
* **Linux:**
  ```sh
  mkdir -p ~/.local/bin
  mv ~/Downloads/ytorg-linux-amd64 ~/.local/bin/ytorg
  chmod +x ~/.local/bin/ytorg
  ```

### Option B: build it from the source code

You need [Go](https://go.dev/dl/) 1.26 or newer, and [Git](https://git-scm.com/downloads).

**Linux:**

```sh
git clone https://github.com/huleboer/youtube-playlist-organizer.git
cd youtube-playlist-organizer
go build -o ytorg .
mkdir -p ~/.local/bin && cp ytorg ~/.local/bin/
```

**Windows** (in PowerShell):

```powershell
winget install GoLang.Go Git.Git      # then open a new PowerShell window
git clone https://github.com/huleboer/youtube-playlist-organizer.git
cd youtube-playlist-organizer
go build -o ytorg.exe .
```


---

## 2. Install yt-dlp

YouTube doesn't let programs read Watch Later through its official API. ytorg uses
[yt-dlp](https://github.com/yt-dlp/yt-dlp) instead, which reads it with the YouTube login of a
browser where you are signed in. You choose which browser in ytorg (step "First start" below).

### Linux

Use the self-contained build. It includes what it needs to read Chrome's encrypted cookies;
the version in Ubuntu's package archive is usually too old.

```sh
mkdir -p ~/.local/bin
curl -L https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_linux -o ~/.local/bin/yt-dlp
chmod +x ~/.local/bin/yt-dlp
yt-dlp --version
```

`~/.local/bin` must be on your `PATH` (it is on most distributions; log out and in once if
`yt-dlp --version` says "command not found"). Update yt-dlp now and then with `yt-dlp -U`:
YouTube changes often, and old versions stop working.

**Which browser:** Firefox works as is (`firefox`). Chrome, Chromium, Brave and Edge keep their
cookies in the GNOME keyring, so ytorg uses `chrome+gnomekeyring` etc. On KDE, choose
"Chrome (KDE)" (`chrome+kwallet6`).

### Windows

In PowerShell:

```powershell
winget install yt-dlp.yt-dlp
```

Then open a **new** PowerShell window and check with `yt-dlp --version`. Update it now and
then with `winget upgrade yt-dlp.yt-dlp`.

**Which browser: use Firefox.** Newer versions of Chrome and Edge on Windows encrypt their
cookies in a way yt-dlp can't read. Sign in to YouTube in Firefox once, and pick Firefox in
ytorg. If yt-dlp says Firefox's cookie database is locked, close Firefox and try again.

---

## 3. Register ytorg with Google (once)

Google only lets registered programs change your playlists. So you register ytorg as **your
own private app**. It's free, needs no credit card, and only you can use it. It takes about
10 minutes. ytorg shows these same steps, with links, in its **Connections** window.

> On every Google Cloud page, check that the project box at the top left says **ytorg** before
> you click anything: the console sometimes switches back to another project.

1. **Create a project:** <https://console.cloud.google.com/projectcreate>. Name it `ytorg` → **Create**.
2. **Turn on the YouTube API:** <https://console.cloud.google.com/apis/library/youtube.googleapis.com>
   → **Enable**. *YouTube Data API v3* is the only API you need.
3. **Google Auth Platform:** <https://console.cloud.google.com/auth/overview> → **Get started**:
   * App name `ytorg`, support email: your own address → Next
   * Audience: **External** → Next
   * Contact information: your email address → Next
   * Tick that you agree to the user data policy → Continue → **Create**
4. **Add yourself as a test user:** <https://console.cloud.google.com/auth/audience> →
   **Test users** → **Add users** → your Google address → **Save**.
   Leave the status on **Testing**; publishing would need a review by Google.
5. **Create the client:** <https://console.cloud.google.com/auth/clients/create> → application
   type **Desktop app**, any name → **Create**. In the box that appears, click
   **Download JSON** *before* you click OK; Google only shows it once.
6. **Give the file to ytorg:** in ytorg's **Connections** window, choose the downloaded
   `client_secret_….json` and click **Save**. Then delete the copy in your Downloads folder;
   it is a secret.
7. **Sign in:** click **Sign in to YouTube** and choose the account that owns your playlists.
   Google warns *"Google hasn't verified this app"*: that's expected for your own app, so
   click **Continue**, then **Allow**. If Google says *access blocked*, you are not in the
   Test users list (step 4).

While the app is in Testing, Google ends the sign-in after 7 days. ytorg then asks you to
click **Sign in to YouTube** again.

---

## 4. Optional: choose an AI

Without an AI you can still sort videos by month, or set the playlists by hand. For topic
suggestions, pick one in **Connections → AI suggestions**:

| Choice | What you need | Cost |
|---|---|---|
| **Gemini** | A key from <https://aistudio.google.com/apikey> (*Create API key*), pasted into ytorg | Free tier available. On the free tier, Google may use what you send (titles, channels, descriptions) to improve its products. |
| **Claude Code** | The `claude` command installed and signed in | Uses your Claude plan |
| **Claude API** | A key from <https://platform.claude.com/settings/keys>, pasted into ytorg (or `ant auth login`) | Pay per use |

The AI sees each video's title, channel, length, tags and the start of its description.
Then click **Save and test with 3 videos** to check that it works.

---

## First start

* **Linux:** run `ytorg` in a terminal.
* **Windows:** double-click `ytorg.exe`, or run `.\ytorg.exe` in PowerShell.

A console window stays open while ytorg runs (closing it, or Ctrl+C, quits), and ytorg opens
in your web browser. The **Connections** window opens by itself and shows what is missing,
with a dot for each part: YouTube account, Reading Watch Later, AI. Choose the browser for
yt-dlp there and click **Test**: it should say how many videos are in your Watch Later.

Next: [using ytorg](usage.md).

## Where ytorg keeps its files

| System | Folder |
|---|---|
| Linux | `~/.config/ytorg/` |
| Windows | `%AppData%\ytorg\` (e.g. `C:\Users\<you>\AppData\Roaming\ytorg\`) |

Set the `YTORG_DIR` environment variable to use another folder. The folder holds your
settings, your Google client file, your YouTube sign-in and any AI keys you saved: **keep it
private, and never commit it to Git.** To uninstall, delete the program and this folder, and
remove ytorg's access at <https://myaccount.google.com/permissions>.

## Troubleshooting

| Problem | Fix |
|---|---|
| "The playlist does not exist" when reading Watch Later | yt-dlp got no signed-in cookies. Choose the browser where you are signed in to YouTube, and make sure you really are signed in there. |
| yt-dlp can't decrypt Chrome cookies (Windows) | Use Firefox (see step 2). |
| "yt-dlp not found" | Install it (step 2) and open a new terminal; or set the full path in **Advanced** → `yt_dlp.binary`. |
| Google says "access blocked" | Add your account under Test users (step 3.4). |
| "quota used up" | Normal: YouTube allows about 195 copies a day. Click the same button again after midnight Pacific time; see [the daily quota](usage.md#the-daily-quota-and-how-to-resume). |
| The page says the link is invalid | Each start makes a new private link. Use the tab ytorg just opened, or the link printed in its console window. |

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

type Config struct {
	// Path to the OAuth client JSON downloaded from Google Cloud Console.
	ClientSecretFile string `yaml:"client_secret_file"`
	// Privacy of playlists that ytorg creates: private, unlisted or public.
	Privacy string `yaml:"privacy"`
	// Split a playlist into "Name (2)", "Name (3)"... above this many videos (0 = never).
	MaxPerPlaylist int `yaml:"max_per_playlist"`
	// A video counts as watched from this much (percent) of it.
	WatchedPercent int `yaml:"watched_percent"`
	// Watched videos are moved to this playlist instead of only removed
	// ("" = just remove). {yyyy} and {mm} are replaced by today's date.
	ArchivePlaylist string `yaml:"archive_playlist"`
	// Playlists "Remove watched" never touches (names or IDs).
	KeepPlaylists []string `yaml:"keep_playlists"`
	// Playlist name templates. Placeholders: {yy} {mm} {yyyy} {category}
	Names struct {
		Month         string `yaml:"month"`
		Category      string `yaml:"category"`
		MonthCategory string `yaml:"month_category"`
		Certification string `yaml:"certification"`
	} `yaml:"names"`
	YtDlp struct {
		Binary    string   `yaml:"binary"`
		Browser   string   `yaml:"browser"`
		ExtraArgs []string `yaml:"extra_args"`
	} `yaml:"yt_dlp"`
	AI struct {
		Provider           string   `yaml:"provider"` // api | claude-cli
		Model              string   `yaml:"model"`
		Effort             string   `yaml:"effort"`
		BatchSize          int      `yaml:"batch_size"`
		Categories         []string `yaml:"categories"`
		AllowNewCategories bool     `yaml:"allow_new_categories"`
		Instructions       string   `yaml:"instructions"`
		ExtraTopics        int      `yaml:"extra_topics"`
		EventPlaylists     bool     `yaml:"event_playlists"`
		CertPlaylists      bool     `yaml:"certification_playlists"`
	} `yaml:"ai"`
}

const defaultConfigYAML = `# ytorg configuration

# OAuth client ("Desktop app") downloaded from Google Cloud Console.
# A relative path is relative to this directory.
client_secret_file: client_secret.json

# Privacy of playlists ytorg creates: private | unlisted | public.
# Private playlists are still visible to you on the TV app when signed in.
privacy: private

# Long playlists are hard to browse on a TV. Above this many videos a
# playlist is continued as "Name (2)", "Name (3)", ... (0 = no limit).
max_per_playlist: 50

# "Remove watched": a video counts as watched when you have seen at least
# this percentage of it (YouTube's red bar under the thumbnail).
watched_percent: 90
# Watched videos are moved to this playlist instead of only being removed
# ("" = just remove them). {yyyy} and {mm} become the current year and month.
archive_playlist: Watched archive
# Playlists that "Remove watched" never cleans up (names or IDs).
keep_playlists: []

# Names of the playlists that "plan" suggests.
# Placeholders: {yy} {mm} {yyyy} {category}
names:
  month: "WL {yy}-{mm}"
  category: "{category}"
  month_category: "WL {yy}-{mm} {category}"
  certification: "Cert {category}"   # {category} is the certification, e.g. "Cert CKA"

# Reading Watch Later. The YouTube API cannot read Watch Later, so ytorg
# uses yt-dlp with the cookies of a browser where you are signed in.
yt_dlp:
  binary: yt-dlp
  # Browser where you are signed in to YouTube: firefox, chrome, chromium, brave, edge...
  # Linux: Chrome/Chromium/Brave keep cookies in the GNOME keyring, so add "+gnomekeyring"
  # (KDE: "+kwallet6"), for example "chrome+gnomekeyring".
  # Windows: use "firefox"; newer Chrome and Edge encrypt their cookies so yt-dlp can't read them.
  browser: firefox
  extra_args: []

# Suggestions with Claude ("ytorg plan --by ai").
ai:
  # api:        Claude API (ant auth login, or ANTHROPIC_API_KEY)
  # claude-cli: runs "claude -p" and uses your Claude Code login
  provider: api
  model: claude-opus-5-5
  effort: low
  batch_size: 50
  # Claude picks one of these. Edit freely; the names become playlist names.
  # "Suggest categories from my videos" (Connections) makes a list that fits your videos.
  categories:
    - Go
    - Python
    - Rust
    - JavaScript & TypeScript
    - Java & JVM
    - C & C++
    - Linux & Shell
    - Kubernetes & Containers
    - AWS
    - GCP
    - Azure
    - Terraform & IaC
    - DevOps & CI/CD
    - Databases
    - Security
    - Networking
    - AI & Machine Learning
    - Software Architecture
    - Observability
    - Homelab & Self-hosting
    - Hardware & Electronics
    - Tech News
    - Science
    - News & Politics
    - Music
    - Comedy
    - TV & Film
    - Sport
    - Gaming
    - DIY & Making
    - Cooking
    - Travel & Outdoors
    - Health & Fitness
    - Documentaries
    - History
    - Finance & Business
  # Let the AI suggest a new category when none fits (you review the plan anyway).
  allow_new_categories: true
  # A video can go into more than one playlist. Up to this many other
  # categories that also clearly fit (0 = only the main category).
  extra_topics: 2
  # Also put recorded conference talks into a playlist per event and year,
  # e.g. "DevConf 2025", "KubeCon EU 2024".
  event_playlists: true
  # Videos that help you prepare for a certification exam also go into a
  # playlist per certification, e.g. "Cert CKA", "Cert AWS SAA".
  certification_playlists: true
  # Extra guidance, e.g. "Put anything about Kubernetes in 'Work'."
  instructions: ""
`

type App struct {
	mu      sync.Mutex      // held by every operation that reads or changes state
	out     io.Writer       // where progress messages go (stdout, or the GUI log)
	ctx     context.Context // the current operation; the GUI can cancel it
	baseCtx context.Context
	dir     string
	cfg     Config
	state   *State
	dirty   bool
	ytCache *YT
}

func newApp(ctx context.Context) (*App, error) {
	dir := os.Getenv("YTORG_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, "ytorg")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	a := &App{ctx: ctx, baseCtx: ctx, dir: dir, out: os.Stdout}
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, err
	}
	a.cfg = cfg
	st, err := loadState(a.path("state.json"))
	if err != nil {
		return nil, err
	}
	a.state = st
	return a, nil
}

// loadConfig reads config.yaml over the built-in defaults.
func (a *App) loadConfig() (Config, error) {
	data, err := os.ReadFile(a.path("config.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return parseConfig(nil)
	}
	if err != nil {
		return Config{}, err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", a.path("config.yaml"), err)
	}
	return cfg, nil
}

func parseConfig(data []byte) (Config, error) {
	var cfg Config
	if err := yaml.Unmarshal([]byte(defaultConfigYAML), &cfg); err != nil {
		return cfg, fmt.Errorf("built-in config: %w", err)
	}
	if data != nil {
		// Lists are replaced, not merged, so a user's categories win.
		cfg.AI.Categories = nil
		cfg.KeepPlaylists = nil
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return cfg, err
		}
	}
	switch cfg.Privacy {
	case "private", "unlisted", "public":
	default:
		return cfg, fmt.Errorf("privacy must be private, unlisted or public, not %q", cfg.Privacy)
	}
	return cfg, nil
}

func (a *App) path(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(a.dir, name)
}

func (a *App) saveState() error {
	if !a.dirty {
		return nil
	}
	if err := a.state.save(a.path("state.json")); err != nil {
		return err
	}
	a.dirty = false
	return nil
}

// checkpoint saves state now; used after every change made on YouTube so an
// interruption never loses track of what was already copied.
func (a *App) checkpoint() error {
	a.dirty = true
	return a.saveState()
}

func (a *App) cmdInit(args []string) error {
	fl := flag.NewFlagSet("init", flag.ExitOnError)
	fl.Parse(args)
	p := a.path("config.yaml")
	if _, err := os.Stat(p); err == nil {
		a.logln("Config already exists:", p)
	} else {
		if err := os.WriteFile(p, []byte(defaultConfigYAML), 0o600); err != nil {
			return err
		}
		a.logln("Wrote", p)
	}
	a.logf(`
Setup (once). Check that the project box at the top left says "ytorg" on every page:
 1. https://console.cloud.google.com/projectcreate -> name "ytorg" -> Create
 2. https://console.cloud.google.com/apis/library/youtube.googleapis.com -> Enable
    (the only API needed; ignore APIs with "OAuth" in the name)
 3. https://console.cloud.google.com/auth/overview -> Get started:
    app name + your email -> External -> your email -> tick the policy -> Create
 4. https://console.cloud.google.com/auth/audience -> Test users -> Add users -> you -> Save
 5. https://console.cloud.google.com/auth/clients/create -> Desktop app -> Create
    -> click "Download JSON" BEFORE "OK" (it is shown only once), and save it as
    %s
 6. ytorg auth   (Google warns "hasn't verified this app": Continue, then allow)
 7. Install yt-dlp and stay signed in to YouTube in %s (for reading Watch Later)
`, a.path(a.cfg.ClientSecretFile), a.cfg.YtDlp.Browser)
	return nil
}

func (a *App) logf(format string, args ...any) { fmt.Fprintf(a.out, format, args...) }
func (a *App) logln(args ...any)               { fmt.Fprintln(a.out, args...) }

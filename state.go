package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"
	"time"
)

// State is everything ytorg knows, kept in state.json between runs.
type State struct {
	Videos map[string]*Video `json:"videos"`
	// Playlists ytorg has created or copied into: title -> playlist ID.
	Playlists map[string]string `json:"playlists"`
	// Backups made from the interface (paths of the HTML files), newest first,
	// and the folder last chosen for them.
	Backups   []string `json:"backups,omitempty"`
	BackupDir string   `json:"backup_dir,omitempty"`
	// Archive playlists for watched videos (IDs); cleanup never touches them.
	Archives []string `json:"archives,omitempty"`
	Quota    Quota    `json:"quota"`
}

type Video struct {
	ID          string    `json:"id"`
	Title       string    `json:"title,omitempty"`
	Channel     string    `json:"channel,omitempty"`
	DurationSec int       `json:"duration_sec,omitempty"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	Tags        []string  `json:"tags,omitempty"`
	Description string    `json:"description,omitempty"`
	Enriched    bool      `json:"enriched,omitempty"`
	Unavailable bool      `json:"unavailable,omitempty"` // deleted or private on YouTube

	// Where the video was found: "WL" or a playlist ID.
	Sources map[string]*SourceRef `json:"sources,omitempty"`

	// Target playlists chosen in the GUI (the CLI uses a plan file instead).
	Planned Targets `json:"planned,omitempty"`

	AICategory string `json:"ai_category,omitempty"`
	AIReason   string `json:"ai_reason,omitempty"`
	// Source playlist to remove the video from once all its copies are verified
	// ("Move" in the interface).
	MoveFrom string `json:"move_from,omitempty"`
	// PlannedByUser is set when the targets were set or changed by hand, so
	// that new suggestions do not overwrite them.
	PlannedByUser bool `json:"planned_by_user,omitempty"`
	// WatchedAt is set when the video was removed as watched; ytorg then
	// neither suggests it again nor puts its copies back.
	WatchedAt time.Time `json:"watched_at,omitzero"`
	AIAlso    []string  `json:"ai_also,omitempty"`  // other categories that also fit
	AIEvent   string    `json:"ai_event,omitempty"` // conference or event, e.g. "DevConf 2025"
	AICert    string    `json:"ai_cert,omitempty"`  // certification it prepares for, e.g. "CKA"
	AIKey     string    `json:"ai_key,omitempty"`   // category settings the answer was given for

	// Copies made by ytorg, keyed by playlist ID.
	Copies map[string]*Copy `json:"copies,omitempty"`
}

type SourceRef struct {
	AddedAt   time.Time `json:"added_at,omitzero"` // when it was added to the source (Takeout only)
	FirstSeen time.Time `json:"first_seen"`        // first import that saw it
	LastSeen  time.Time `json:"last_seen"`
	GoneAt    time.Time `json:"gone_at,omitzero"` // no longer in the source at the last import
}

type Copy struct {
	PlaylistTitle string    `json:"playlist_title"`
	ItemID        string    `json:"item_id,omitempty"`
	CopiedAt      time.Time `json:"copied_at"`
	VerifiedAt    time.Time `json:"verified_at,omitzero"`
	Missing       bool      `json:"missing,omitempty"` // verify did not find it
}

type Quota struct {
	Day  string `json:"day"` // YYYY-MM-DD in Pacific time, when YouTube resets quota
	Used int    `json:"used"`
}

func loadState(path string) (*State, error) {
	st := &State{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, st); err != nil {
			return nil, err
		}
	}
	if st.Videos == nil {
		st.Videos = map[string]*Video{}
	}
	if st.Playlists == nil {
		st.Playlists = map[string]string{}
	}
	return st, nil
}

func (s *State) save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *State) video(id string) *Video {
	v, ok := s.Videos[id]
	if !ok {
		v = &Video{ID: id}
		s.Videos[id] = v
	}
	return v
}

// inSource returns the videos currently in a source, oldest first.
func (s *State) inSource(src string) []*Video {
	var out []*Video
	for _, v := range s.Videos {
		if r := v.Sources[src]; r != nil && r.GoneAt.IsZero() {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		di, dj := out[i].sourceDate(src), out[j].sourceDate(src)
		if !di.Equal(dj) {
			return di.Before(dj)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// sourceDate is when the video was added to the source: the Takeout timestamp
// if known, otherwise the first import that saw it.
func (v *Video) sourceDate(src string) time.Time {
	r := v.Sources[src]
	if r == nil {
		return time.Time{}
	}
	if !r.AddedAt.IsZero() {
		return r.AddedAt
	}
	return r.FirstSeen
}

// verifiedElsewhere reports whether a copy outside playlist src was verified.
func (v *Video) verifiedElsewhere(src string) []*Copy {
	var out []*Copy
	for pid, c := range v.Copies {
		if pid != src && !c.VerifiedAt.IsZero() && !c.Missing {
			out = append(out, c)
		}
	}
	return out
}

// hasCopy reports whether at least one copy was not found missing.
// safeToRemove reports whether v has a verified copy outside src and no
// playlist it is still waiting to be copied into.
func (v *Video) safeToRemove(src string) bool {
	return len(v.Planned) == 0 && len(v.verifiedElsewhere(src)) > 0
}

// hasCopy reports whether v has a copy in a playlist other than src (the
// list it is being organized from).
func (v *Video) hasCopy(src string) bool {
	for pid, c := range v.Copies {
		if pid != src && !c.Missing {
			return true
		}
	}
	return false
}

func (v *Video) copyTitles() []string {
	var t []string
	for _, c := range v.Copies {
		t = append(t, c.PlaylistTitle)
	}
	sort.Strings(t)
	return t
}

// Targets is a list of playlist names. It also reads the single name that
// older versions stored.
type Targets []string

func (t *Targets) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*t = nil
		if one != "" {
			*t = Targets{one}
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*t = Targets(many)
	return nil
}

func (t Targets) Has(name string) bool {
	for _, x := range t {
		if x == name {
			return true
		}
	}
	return false
}

func (t *Targets) Add(name string) {
	if name != "" && !t.Has(name) {
		*t = append(*t, name)
	}
}

func (t *Targets) Remove(name string) {
	out := (*t)[:0]
	for _, x := range *t {
		if x != name {
			out = append(out, x)
		}
	}
	*t = out
}

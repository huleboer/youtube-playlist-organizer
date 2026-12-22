package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseISODuration(t *testing.T) {
	for in, want := range map[string]int{"PT1H2M3S": 3723, "PT45S": 45, "PT10M": 600, "P1DT1S": 86401, "P0D": 0, "bogus": 0} {
		if got := parseISODuration(in); got != want {
			t.Errorf("%s: got %d, want %d", in, got, want)
		}
	}
}

func TestReadTakeoutCSV(t *testing.T) {
	dir := t.TempDir()
	newFmt := filepath.Join(dir, "new.csv")
	os.WriteFile(newFmt, []byte("\ufeffVideo ID,Playlist Video Creation Timestamp\n"+
		"dQw4w9WgXcQ,2024-03-05T10:11:12+00:00\n"+
		"abcdefghijk,2025-11-30T23:00:00+00:00\n\n"), 0o600)
	items, err := readTakeoutCSV(newFmt)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "dQw4w9WgXcQ" || items[0].AddedAt.Month() != time.March {
		t.Fatalf("unexpected: %+v", items)
	}

	oldFmt := filepath.Join(dir, "old.csv")
	os.WriteFile(oldFmt, []byte("Playlist Id,Add new videos to top,Playlist Title\nWL,False,Watch later\n\n"+
		"Video Id,Time Added\ndQw4w9WgXcQ,2021-01-02 03:04:05 UTC\n"), 0o600)
	items, err = readTakeoutCSV(oldFmt)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].AddedAt.Year() != 2021 {
		t.Fatalf("unexpected: %+v", items)
	}
}

func TestReadPlan(t *testing.T) {
	p := filepath.Join(t.TempDir(), "plan.tsv")
	os.WriteFile(p, []byte("# comment\nWL 26-12\tdQw4w9WgXcQ\t2026-12-01\t3:32\tRick\tSong\t\n"+
		"-\tabcdefghijk\tx\n\tabcdefghij2\tx\nMusic\tabcdefghij3\n"), 0o600)
	lines, err := readPlan(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Target != "WL 26-12" || lines[1].VideoID != "abcdefghij3" {
		t.Fatalf("unexpected: %+v", lines)
	}
}

func TestRenderName(t *testing.T) {
	d := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	if got := renderName("WL {yy}-{mm} {category}", d, "Science"); got != "WL 26-03 Science" {
		t.Fatal(got)
	}
	if got := renderName("{category}", d, ""); got != "Uncategorized" {
		t.Fatal(got)
	}
}

func TestExtractJSON(t *testing.T) {
	if got := extractJSON("Here:\n```json\n{\"items\":[]}\n```"); got != `{"items":[]}` {
		t.Fatal(got)
	}
}

func TestTargetsReadsOldAndNew(t *testing.T) {
	var v struct{ Planned Targets }
	if err := json.Unmarshal([]byte(`{"Planned":"WL 26-12"}`), &v); err != nil || len(v.Planned) != 1 || v.Planned[0] != "WL 26-12" {
		t.Fatalf("old format: %v %v", v.Planned, err)
	}
	if err := json.Unmarshal([]byte(`{"Planned":["Go","DevConf 2025"]}`), &v); err != nil || len(v.Planned) != 2 {
		t.Fatalf("new format: %v %v", v.Planned, err)
	}
	v.Planned.Add("Go")
	v.Planned.Remove("DevConf 2025")
	if len(v.Planned) != 1 || v.Planned[0] != "Go" {
		t.Fatalf("add/remove: %v", v.Planned)
	}
}

func TestReadPlanSeveralTargets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "plan.tsv")
	os.WriteFile(p, []byte("Go | DevConf 2025\tdQw4w9WgXcQ\t2026-01-01\n"), 0o600)
	lines, err := readPlan(p)
	if err != nil || len(lines) != 2 || lines[0].Target != "Go" || lines[1].Target != "DevConf 2025" {
		t.Fatalf("%+v %v", lines, err)
	}
}

func TestBackupTarget(t *testing.T) {
	if _, _, err := backupTarget("rel", "a"); err == nil {
		t.Error("relative folder accepted")
	}
	if _, _, err := backupTarget("/tmp", "../x"); err == nil {
		t.Error("name with / accepted")
	}
	d, n, err := backupTarget("/tmp/", "wl.html")
	if err != nil || d != "/tmp" || n != "wl" {
		t.Errorf("%q %q %v", d, n, err)
	}
}

func TestSplitByDate(t *testing.T) {
	a := &App{cfg: Config{MaxPerPlaylist: 3}}
	d := func(y, m int) time.Time { return time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC) }
	items := []datedItem{
		{0, d(2019, 5)}, {1, d(2020, 1)}, // quiet years are grouped
		{2, d(2021, 1)}, {3, d(2021, 2)}, {4, d(2021, 2)}, {5, d(2021, 6)}, // busy year: months
		{6, d(2022, 3)},
	}
	got := a.splitByDate("Security", items, map[string]int{})
	want := map[int]string{0: "Security 2019–2020", 1: "Security 2019–2020",
		2: "Security 2021-01–02", 3: "Security 2021-01–02", 4: "Security 2021-01–02", 5: "Security 2021-06",
		6: "Security 2022"}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("item %d: got %q, want %q", k, got[k], w)
		}
	}
	// Small topics keep their plain name...
	if n := a.splitByDate("Go", items[:2], map[string]int{})[0]; n != "Go" {
		t.Errorf("small topic: %q", n)
	}
	// ...unless the topic was split in an earlier run.
	if n := a.splitByDate("Go", items[6:], map[string]int{"Go 2021": 3})[6]; n != "Go 2022" {
		t.Errorf("after an earlier split: %q", n)
	}
}

func TestSplitByDateDays(t *testing.T) {
	a := &App{cfg: Config{MaxPerPlaylist: 2}}
	d := func(day, h int) time.Time { return time.Date(2024, 3, day, h, 0, 0, 0, time.UTC) }
	items := []datedItem{{0, d(1, 9)}, {1, d(2, 9)}, {2, d(15, 9)}, {3, d(15, 10)}, {4, d(15, 11)}, {5, d(15, 11)}, {6, d(15, 11)}}
	got := a.splitByDate("K8s", items, map[string]int{})
	want := map[int]string{0: "K8s 2024-03-01–02", 1: "K8s 2024-03-01–02",
		2: "K8s 2024-03-15 09:00–10:00", 3: "K8s 2024-03-15 09:00–10:00",
		4: "K8s 2024-03-15 11:00", 5: "K8s 2024-03-15 11:00", 6: "K8s 2024-03-15 11:00"}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("item %d: got %q, want %q", k, got[k], w)
		}
	}
}

func TestSapisidAuth(t *testing.T) {
	h := sapisidAuth(map[string]string{"SAPISID": "abc", "__Secure-3PAPISID": "def"})
	parts := strings.Fields(h)
	if len(parts) != 4 || parts[0] != "SAPISIDHASH" || parts[2] != "SAPISID3PHASH" || !strings.Contains(parts[1], "_") || len(parts[1]) < 40 {
		t.Fatalf("unexpected header %q", h)
	}
}

func TestParsePlaylistPage(t *testing.T) {
	var resp map[string]any
	json.Unmarshal([]byte(`{"contents":{"x":[
	  {"playlistVideoRenderer":{"videoId":"aaaaaaaaaaa","setVideoId":"S1","title":{"runs":[{"text":"Talk "},{"text":"one"}]},
	    "thumbnailOverlays":[{"thumbnailOverlayResumePlaybackRenderer":{"percentDurationWatched":95}}]}},
	  {"playlistVideoRenderer":{"videoId":"bbbbbbbbbbb","setVideoId":"S2","title":{"simpleText":"Two"}}},
	  {"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"NEXT"}}}}]}}`), &resp)
	items, token := parsePlaylistPage(resp)
	if token != "NEXT" || len(items) != 2 {
		t.Fatalf("token %q, items %+v", token, items)
	}
	byID := map[string]webItem{}
	for _, it := range items {
		byID[it.VideoID] = it
	}
	if a := byID["aaaaaaaaaaa"]; a.Percent != 95 || a.Title != "Talk one" || a.SetVideoID != "S1" {
		t.Errorf("first: %+v", a)
	}
	if b := byID["bbbbbbbbbbb"]; b.Percent != 0 || b.Title != "Two" {
		t.Errorf("second: %+v", b)
	}
}

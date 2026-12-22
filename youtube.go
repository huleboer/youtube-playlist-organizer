package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"
	_ "time/tzdata" // Pacific time for the quota day, also on minimal systems

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"
)

// YouTube Data API quota: 10,000 units a day per Google Cloud project.
// Reads cost 1 unit per page of 50; every insert, delete or new playlist costs 50.
const (
	dailyQuota = 10000
	costRead   = 1
	costWrite  = 50
)

type YT struct {
	app *App
	svc *youtube.Service
}

type quotaError struct{ msg string }

func (e *quotaError) Error() string { return e.msg }

func (a *App) oauthConfig() (*oauth2.Config, error) {
	p := a.path(a.cfg.ClientSecretFile)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("reading OAuth client file: %w\nRun \"ytorg init\" for the setup steps", err)
	}
	return google.ConfigFromJSON(data, youtube.YoutubeScope)
}

// cmdAuth runs the OAuth loopback flow and stores the token.
func (a *App) cmdAuth(args []string) error {
	fl := flag.NewFlagSet("auth", flag.ExitOnError)
	noBrowser := fl.Bool("no-browser", false, "print the URL instead of opening a browser")
	fl.Parse(args)

	conf, err := a.oauthConfig()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	conf.RedirectURL = fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)

	stateBytes := make([]byte, 16)
	rand.Read(stateBytes)
	oauthState := hex.EncodeToString(stateBytes)
	verifier := oauth2.GenerateVerifier()
	url := conf.AuthCodeURL(oauthState, oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"), oauth2.S256ChallengeOption(verifier))

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	var once sync.Once
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != oauthState {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		once.Do(func() {
			if e := q.Get("error"); e != "" {
				errCh <- fmt.Errorf("authorization refused: %s", e)
				fmt.Fprintln(w, "Authorization refused. You can close this tab.")
				return
			}
			codeCh <- q.Get("code")
			fmt.Fprintln(w, "ytorg is signed in. You can close this tab.")
		})
	})}
	go srv.Serve(ln)
	defer srv.Close()

	a.logln("Sign in to the YouTube account that owns the playlists:")
	a.logln(url)
	if !*noBrowser {
		openBrowser(url)
	}
	var code string
	select {
	case code = <-codeCh:
	case err := <-errCh:
		return err
	case <-a.ctx.Done():
		return a.ctx.Err()
	case <-time.After(5 * time.Minute):
		return errors.New("timed out waiting for sign-in")
	}
	tok, err := conf.Exchange(a.ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return err
	}
	if err := a.saveToken(tok); err != nil {
		return err
	}
	yt, err := a.youtube()
	if err != nil {
		return err
	}
	resp, err := yt.svc.Channels.List([]string{"snippet"}).Mine(true).Context(a.ctx).Do()
	yt.charge(costRead)
	if err != nil {
		return err
	}
	for _, c := range resp.Items {
		a.logln("Signed in as channel:", c.Snippet.Title)
	}
	return nil
}

func (a *App) saveToken(tok *oauth2.Token) error {
	data, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.path("token.json"), data, 0o600)
}

func (a *App) hasToken() bool {
	_, err := os.Stat(a.path("token.json"))
	return err == nil
}

// savingSource writes the token back to disk whenever it is refreshed.
type savingSource struct {
	app  *App
	src  oauth2.TokenSource
	last string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	t, err := s.src.Token()
	if err != nil {
		return nil, fmt.Errorf("%w\n(if the sign-in expired, run \"ytorg auth\" again)", err)
	}
	if t.AccessToken != s.last {
		s.last = t.AccessToken
		_ = s.app.saveToken(t)
	}
	return t, nil
}

func (a *App) youtube() (*YT, error) {
	if a.ytCache != nil {
		return a.ytCache, nil
	}
	conf, err := a.oauthConfig()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(a.path("token.json"))
	if err != nil {
		return nil, errors.New("not signed in: run \"ytorg auth\" first")
	}
	tok := &oauth2.Token{}
	if err := json.Unmarshal(data, tok); err != nil {
		return nil, err
	}
	ts := &savingSource{app: a, src: conf.TokenSource(a.baseCtx, tok), last: tok.AccessToken}
	svc, err := youtube.NewService(a.baseCtx, option.WithTokenSource(oauth2.ReuseTokenSource(nil, ts)))
	if err != nil {
		return nil, err
	}
	a.ytCache = &YT{app: a, svc: svc}
	return a.ytCache, nil
}

// --- quota ---

func pacificDay(t time.Time) string {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return t.UTC().Format(time.DateOnly)
	}
	return t.In(loc).Format(time.DateOnly)
}

// untilQuotaReset is the time to the next midnight in Pacific time.
func untilQuotaReset() time.Duration {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return 0
	}
	now := time.Now().In(loc)
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
	return next.Sub(now).Round(time.Minute)
}

func (y *YT) charge(units int) {
	q := &y.app.state.Quota
	if d := pacificDay(time.Now()); q.Day != d {
		q.Day, q.Used = d, 0
	}
	q.Used += units
	y.app.dirty = true
}

// quotaLeft is ytorg's own estimate; other apps on the same Cloud project are not counted.
func (a *App) quotaLeft() int {
	q := a.state.Quota
	if q.Day != pacificDay(time.Now()) {
		return dailyQuota
	}
	return max(0, dailyQuota-q.Used)
}

func isQuotaErr(err error) bool {
	var g *googleapi.Error
	if errors.As(err, &g) {
		for _, e := range g.Errors {
			if e.Reason == "quotaExceeded" || e.Reason == "dailyLimitExceeded" || e.Reason == "rateLimitExceeded" {
				return true
			}
		}
	}
	return false
}

func apiReason(err error) string {
	var g *googleapi.Error
	if errors.As(err, &g) && len(g.Errors) > 0 {
		return g.Errors[0].Reason
	}
	return ""
}

func newQuotaError(done, left int, verb string) error {
	return &quotaError{msg: fmt.Sprintf(
		"YouTube API daily quota used up after %d %s; %d still to do.\n"+
			"The quota resets at midnight Pacific time (in about %s).\n"+
			"Run the same command again then: finished work is remembered and skipped.",
		done, verb, left, untilQuotaReset())}
}

// --- API calls ---

type plItem struct {
	ItemID, VideoID, Title, Channel string
	AddedAt                         time.Time
}

func (y *YT) playlistItems(playlistID string) ([]plItem, error) {
	var out []plItem
	call := y.svc.PlaylistItems.List([]string{"snippet", "contentDetails"}).
		PlaylistId(playlistID).MaxResults(50)
	err := call.Pages(y.app.ctx, func(r *youtube.PlaylistItemListResponse) error {
		y.charge(costRead)
		for _, it := range r.Items {
			p := plItem{ItemID: it.Id, VideoID: it.ContentDetails.VideoId}
			if it.Snippet != nil {
				p.Title = it.Snippet.Title
				p.Channel = it.Snippet.VideoOwnerChannelTitle
				p.AddedAt, _ = time.Parse(time.RFC3339, it.Snippet.PublishedAt)
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

type myPlaylist struct {
	ID, Title, Privacy string
	Count              int64
}

func (y *YT) myPlaylists() ([]myPlaylist, error) {
	var out []myPlaylist
	call := y.svc.Playlists.List([]string{"snippet", "contentDetails", "status"}).Mine(true).MaxResults(50)
	err := call.Pages(y.app.ctx, func(r *youtube.PlaylistListResponse) error {
		y.charge(costRead)
		for _, p := range r.Items {
			out = append(out, myPlaylist{ID: p.Id, Title: p.Snippet.Title,
				Privacy: p.Status.PrivacyStatus, Count: p.ContentDetails.ItemCount})
		}
		return nil
	})
	return out, err
}

func (y *YT) createPlaylist(title, privacy string) (string, error) {
	pl := &youtube.Playlist{
		Snippet: &youtube.PlaylistSnippet{Title: title, Description: "Created by ytorg"},
		Status:  &youtube.PlaylistStatus{PrivacyStatus: privacy},
	}
	res, err := y.svc.Playlists.Insert([]string{"snippet", "status"}, pl).Context(y.app.ctx).Do()
	y.charge(costWrite)
	if err != nil {
		return "", err
	}
	return res.Id, nil
}

func (y *YT) insertItem(playlistID, videoID string) (string, error) {
	it := &youtube.PlaylistItem{Snippet: &youtube.PlaylistItemSnippet{
		PlaylistId: playlistID,
		ResourceId: &youtube.ResourceId{Kind: "youtube#video", VideoId: videoID},
	}}
	res, err := y.svc.PlaylistItems.Insert([]string{"snippet"}, it).Context(y.app.ctx).Do()
	y.charge(costWrite)
	if err != nil {
		return "", err
	}
	return res.Id, nil
}

func (y *YT) deleteItem(itemID string) error {
	err := y.svc.PlaylistItems.Delete(itemID).Context(y.app.ctx).Do()
	y.charge(costWrite)
	return err
}

// enrich fills in title, channel, duration, tags and description (1 unit per 50 videos).
func (y *YT) enrich(videos []*Video) error {
	for i := 0; i < len(videos); i += 50 {
		batch := videos[i:min(i+50, len(videos))]
		ids := make([]string, len(batch))
		for j, v := range batch {
			ids[j] = v.ID
		}
		res, err := y.svc.Videos.List([]string{"snippet", "contentDetails"}).Id(ids...).Context(y.app.ctx).Do()
		y.charge(costRead)
		if err != nil {
			return err
		}
		found := map[string]*youtube.Video{}
		for _, it := range res.Items {
			found[it.Id] = it
		}
		for _, v := range batch {
			it := found[v.ID]
			v.Enriched = true
			if it == nil {
				v.Unavailable = true
				continue
			}
			v.Unavailable = false
			v.Title = it.Snippet.Title
			v.Channel = it.Snippet.ChannelTitle
			v.PublishedAt, _ = time.Parse(time.RFC3339, it.Snippet.PublishedAt)
			v.Tags = it.Snippet.Tags
			if len(v.Tags) > 15 {
				v.Tags = v.Tags[:15]
			}
			v.Description = truncate(it.Snippet.Description, 400)
			if it.ContentDetails != nil {
				v.DurationSec = parseISODuration(it.ContentDetails.Duration)
			}
		}
		y.app.dirty = true
	}
	return nil
}

var isoDur = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

func parseISODuration(s string) int {
	m := isoDur.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n := func(x string) int { v, _ := strconv.Atoi(x); return v }
	return n(m[1])*86400 + n(m[2])*3600 + n(m[3])*60 + n(m[4])
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

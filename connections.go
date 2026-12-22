package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// Everything ytorg needs to sign in to, shown together in one place.

const (
	secretGemini = "gemini_api_key"
	secretClaude = "anthropic_api_key"
)

// secret returns an API key: from the environment, else from the file the
// interface saved it in (readable only by you).
func (a *App) secret(name string) string {
	env := map[string][]string{secretGemini: {"GEMINI_API_KEY", "GOOGLE_API_KEY"}, secretClaude: {"ANTHROPIC_API_KEY"}}
	for _, e := range env[name] {
		if v := strings.TrimSpace(os.Getenv(e)); v != "" {
			return v
		}
	}
	b, err := os.ReadFile(a.path(name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (a *App) saveSecret(name, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		err := os.Remove(a.path(name))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if strings.ContainsAny(value, " \t\n") || len(value) < 20 {
		return errors.New("that does not look like an API key; copy the whole key")
	}
	return os.WriteFile(a.path(name), []byte(value+"\n"), 0o600)
}

func keyHint(k string) string {
	if len(k) < 8 {
		return ""
	}
	return "…" + k[len(k)-4:]
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// anthropicSignedIn reports whether "ant auth login" has left a profile.
func anthropicSignedIn() bool {
	base, err := os.UserConfigDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(base, "anthropic", "credentials"))
	return err == nil
}

type aiStatus struct {
	Ready  bool   `json:"ready"`
	Detail string `json:"detail"`
}

func (a *App) aiStatus() aiStatus {
	switch a.cfg.AI.Provider {
	case "gemini":
		if a.secret(secretGemini) != "" {
			return aiStatus{true, "Gemini key saved"}
		}
		return aiStatus{false, "Gemini needs an API key"}
	case "claude-cli":
		if hasCommand("claude") {
			return aiStatus{true, "uses your Claude Code login"}
		}
		return aiStatus{false, "Claude Code (the \"claude\" command) is not installed"}
	default:
		switch {
		case os.Getenv("ANTHROPIC_API_KEY") != "":
			return aiStatus{true, "API key from ANTHROPIC_API_KEY"}
		case a.secret(secretClaude) != "":
			return aiStatus{true, "Claude API key saved"}
		case anthropicSignedIn():
			return aiStatus{true, "signed in with ant"}
		}
		return aiStatus{false, "the Claude API needs an API key"}
	}
}

func (a *App) connections() map[string]any {
	_, csErr := os.Stat(a.path(a.cfg.ClientSecretFile))
	gem, cl := a.secret(secretGemini), a.secret(secretClaude)
	return map[string]any{
		"youtube": map[string]any{"clientSecret": csErr == nil, "signedIn": a.hasToken()},
		"watchLater": map[string]any{"ytdlp": hasCommand(a.cfg.YtDlp.Binary), "browser": a.cfg.YtDlp.Browser,
			"os": runtime.GOOS, "installHint": ytdlpInstallHint()},
		"ai": map[string]any{
			"provider": a.cfg.AI.Provider, "model": a.aiModel(), "label": a.aiLabel(), "status": a.aiStatus(),
			"categories": a.cfg.AI.Categories, "instructions": a.cfg.AI.Instructions, "allowNew": a.cfg.AI.AllowNewCategories,
			"extraTopics": a.cfg.AI.ExtraTopics, "events": a.cfg.AI.EventPlaylists, "certs": a.cfg.AI.CertPlaylists,
			"gemini":    map[string]any{"keySet": gem != "", "hint": keyHint(gem)},
			"claude":    map[string]any{"keySet": cl != "", "hint": keyHint(cl), "signedIn": anthropicSignedIn()},
			"claudeCLI": map[string]any{"installed": hasCommand("claude")},
		},
	}
}

// setConfig changes values in config.yaml and keeps its comments.
func (a *App) setConfig(values map[string]any) error {
	p := a.path("config.yaml")
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(defaultConfigYAML)
	} else if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return errors.New("config.yaml is empty")
	}
	for path, v := range values {
		node := doc.Content[0]
		keys := strings.Split(path, ".")
		for i, k := range keys {
			child := mapValue(node, k)
			if child == nil {
				child = &yaml.Node{Kind: yaml.MappingNode}
				if i == len(keys)-1 {
					child = &yaml.Node{}
				}
				node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, child)
			}
			node = child
		}
		var nv yaml.Node
		if err := nv.Encode(v); err != nil {
			return err
		}
		nv.HeadComment, nv.LineComment, nv.FootComment = node.HeadComment, node.LineComment, node.FootComment
		*node = nv
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	cfg, err := parseConfig(buf.Bytes())
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		return err
	}
	a.cfg = cfg
	return nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// --- interface endpoints ---

func (g *gui) getConnections(r *http.Request) (any, error) {
	return g.locked(func() (any, error) { return g.app.connections(), nil })
}

func (g *gui) saveConnections(r *http.Request) (any, error) {
	var req struct {
		Provider     string   `json:"provider"`
		Model        string   `json:"model"`
		Browser      string   `json:"browser"`
		Categories   []string `json:"categories"`
		Instructions string   `json:"instructions"`
		AllowNew     bool     `json:"allowNew"`
		ExtraTopics  int      `json:"extraTopics"`
		Events       bool     `json:"events"`
		Certs        bool     `json:"certs"`
		GeminiKey    *string  `json:"geminiKey"` // nil = unchanged, "" = remove
		ClaudeKey    *string  `json:"claudeKey"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if _, ok := providerNames[req.Provider]; !ok {
		return nil, fmt.Errorf("unknown AI provider %q", req.Provider)
	}
	var cats []string
	for _, c := range req.Categories {
		if c = clean(c); c != "" {
			cats = append(cats, c)
		}
	}
	if len(cats) == 0 {
		return nil, errors.New("give at least one category")
	}
	return g.locked(func() (any, error) {
		a := g.app
		if req.GeminiKey != nil {
			if err := a.saveSecret(secretGemini, *req.GeminiKey); err != nil {
				return nil, fmt.Errorf("Gemini key: %w", err)
			}
		}
		if req.ClaudeKey != nil {
			if err := a.saveSecret(secretClaude, *req.ClaudeKey); err != nil {
				return nil, fmt.Errorf("Claude key: %w", err)
			}
		}
		err := a.setConfig(map[string]any{
			"ai.provider":                req.Provider,
			"ai.model":                   strings.TrimSpace(req.Model),
			"ai.categories":              cats,
			"ai.instructions":            strings.TrimSpace(req.Instructions),
			"ai.allow_new_categories":    req.AllowNew,
			"ai.extra_topics":            min(max(req.ExtraTopics, 0), 5),
			"ai.event_playlists":         req.Events,
			"ai.certification_playlists": req.Certs,
			"yt_dlp.browser":             strings.TrimSpace(req.Browser),
		})
		if err != nil {
			return nil, err
		}
		return a.connections(), nil
	})
}

// testAI asks the AI about a few videos and shows the answer without saving it.
func (g *gui) testAI(r *http.Request) (any, error) {
	return g.start("Test AI", func() (any, error) {
		a := g.app
		var sample []*Video
		for _, v := range a.state.inSource("WL") {
			if !v.Unavailable && v.Title != "" {
				sample = append(sample, v)
			}
			if len(sample) == 3 {
				break
			}
		}
		if len(sample) == 0 {
			sample = []*Video{{ID: "test0000001", Title: "How to bake sourdough bread at home", Channel: "Kitchen Basics", DurationSec: 900}}
		}
		a.logf("Asking %s about %d videos (nothing is saved)...\n", a.aiLabel(), len(sample))
		res, err := a.classifyBatch(sample)
		if err != nil {
			return nil, err
		}
		for _, v := range sample {
			it := res[v.ID]
			a.logf("  %-26s ← %s\n      %s\n", it.Category, truncate(v.Title, 70), it.Reason)
		}
		a.logln("The AI works.")
		return nil, nil
	})
}

// testWatchLater checks that yt-dlp can read Watch Later with the chosen browser.
func (g *gui) testWatchLater(r *http.Request) (any, error) {
	return g.start("Test reading Watch Later", func() (any, error) {
		items, err := g.app.readWatchLaterYtDlp()
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return nil, errors.New("Watch Later came back empty: check that you are signed in to YouTube in that browser")
		}
		g.app.logf("Reading Watch Later works: %d videos (nothing imported yet).\n", len(items))
		return nil, nil
	})
}

// suggestCats proposes a category list from the imported video titles.
// It is shown for review in Connections, not saved.
func (g *gui) suggestCats(r *http.Request) (any, error) {
	var req struct {
		Source string `json:"source"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Source == "" {
		req.Source = "WL"
	}
	return g.start("Suggest categories", func() (any, error) {
		cats, err := g.app.suggestCategories(req.Source)
		if err != nil {
			return nil, err
		}
		names := make([]string, len(cats))
		for i, c := range cats {
			names[i] = c.Name
		}
		g.app.logln("Review the list in Connections, then click Save.")
		return map[string]any{"categories": names}, nil
	})
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sort"

	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"google.golang.org/genai"
	"os/exec"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

type aiResult struct {
	Items []aiItem `json:"items"`
}

type aiItem struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	Also     []string `json:"also"`
	Event    string   `json:"event"`
	Cert     string   `json:"certification"`
	Reason   string   `json:"reason"`
}

var aiSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"items": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":            map[string]any{"type": "string"},
					"category":      map[string]any{"type": "string"},
					"also":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"event":         map[string]any{"type": "string"},
					"certification": map[string]any{"type": "string"},
					"reason":        map[string]any{"type": "string"},
				},
				"required":             []string{"id", "category", "also", "event", "certification", "reason"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"items"},
	"additionalProperties": false,
}

func (a *App) systemPrompt() string {
	c := a.cfg.AI
	var b strings.Builder
	b.WriteString("You sort videos from a person's YouTube \"Watch later\" list into playlists, so that they can find them on a TV.\n")
	b.WriteString("For each video, choose the one category that best describes what the video is about, using its title, channel, tags and description.\n")
	b.WriteString("When both a specific and a broad category fit, choose the specific one (for example \"Go\" rather than \"Programming\").\n")
	b.WriteString("Keep broad entertainment categories narrow: music (songs, concerts, music videos), sport, documentaries and films each belong in their own category when the list has one, never in comedy or general entertainment.\n\n")
	b.WriteString("Categories:\n")
	for _, cat := range c.Categories {
		b.WriteString("- " + cat + "\n")
	}
	if c.AllowNewCategories {
		b.WriteString("\nUse one of these names exactly when one fits. When none fits, you may name a new category of one to three words; reuse that same new name for other videos like it.\n")
	} else {
		b.WriteString("\nUse one of these names exactly. When none fits, use \"Other\".\n")
	}
	if n := c.ExtraTopics; n > 0 {
		fmt.Fprintf(&b, "In \"also\", list up to %d other categories from the list that also clearly fit the video (often none; never the main category again).\n", n)
	} else {
		b.WriteString("Leave \"also\" empty.\n")
	}
	if c.EventPlaylists {
		b.WriteString("In \"event\": if the video is a recorded talk or session from a conference, summit, meetup or similar event, give the event's short name and year, e.g. \"DevConf 2025\", \"KubeCon EU 2024\", \"FOSDEM 2026\". Take the year from the title or description, else use the year it was published. Use the same spelling for the same event every time. Otherwise leave it empty.\n")
	} else {
		b.WriteString("Leave \"event\" empty.\n")
	}
	if c.CertPlaylists {
		b.WriteString("In \"certification\": if the video helps prepare for a specific professional certification exam (a course, study guide, exam tips or practice questions for it), give the certification's common short name, e.g. \"CKA\", \"CKAD\", \"CKS\", \"AWS SAA\", \"AWS SAP\", \"GCP ACE\", \"AZ-104\", \"RHCSA\", \"RHCE\", \"CISSP\", \"Security+\", \"Terraform Associate\". Only when the video is clearly aimed at that exam; a general video on the same subject gets none. Use the same spelling for the same certification every time. Otherwise leave it empty.\n")
	} else {
		b.WriteString("Leave \"certification\" empty.\n")
	}
	b.WriteString("Give a reason of at most 12 words. Return every video id you were given, once.\n")
	if strings.TrimSpace(c.Instructions) != "" {
		b.WriteString("\nThe person's own guidance:\n" + c.Instructions + "\n")
	}
	return b.String()
}

type aiVideo struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Channel     string   `json:"channel,omitempty"`
	Minutes     int      `json:"minutes,omitempty"`
	Published   int      `json:"published_year,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Description string   `json:"description,omitempty"`
}

// AI providers. "api" is the Claude API; "claude-cli" runs Claude Code.
var providerNames = map[string]string{"gemini": "Gemini", "api": "Claude API", "claude-cli": "Claude Code"}

// aiModel is the configured model, or the provider's default when the
// configured one belongs to another provider (e.g. after switching).
func (a *App) aiModel() string {
	m := strings.TrimSpace(a.cfg.AI.Model)
	switch a.cfg.AI.Provider {
	case "gemini":
		if !strings.HasPrefix(m, "gemini") {
			return "gemini-flash-latest"
		}
	case "claude-cli":
		if strings.HasPrefix(m, "gemini") || strings.HasPrefix(m, "claude-") {
			return "" // Claude Code's own default
		}
	default:
		if !strings.HasPrefix(m, "claude") {
			return "claude-opus-5-5"
		}
	}
	return m
}

func (a *App) aiLabel() string {
	name := providerNames[a.cfg.AI.Provider]
	if name == "" {
		name = providerNames["api"]
	}
	if m := a.aiModel(); m != "" {
		return name + ", " + m
	}
	return name
}

// classify asks the AI for a category per video and stores it in the state.
func (a *App) classify(vids []*Video) error {
	if len(vids) == 0 {
		return nil
	}
	size := a.cfg.AI.BatchSize
	if size <= 0 {
		size = 50
	}
	a.logf("Asking %s to categorize %d videos...\n", a.aiLabel(), len(vids))
	for i := 0; i < len(vids); i += size {
		batch := vids[i:min(i+size, len(vids))]
		res, err := a.classifyBatch(batch)
		if err != nil {
			return err
		}
		got := 0
		for _, v := range batch {
			if it, ok := res[v.ID]; ok {
				v.AICategory, v.AIReason, v.AIKey = it.Category, it.Reason, a.aiKey()
				v.AIAlso, v.AIEvent, v.AICert = it.Also, it.Event, it.Cert
				got++
			}
		}
		a.dirty = true
		if err := a.saveState(); err != nil {
			return err
		}
		a.logf("  %d/%d done\n", min(i+size, len(vids)), len(vids))
		if got < len(batch) {
			a.logf("  (the AI left %d videos out; they are planned as \"Uncategorized\")\n", len(batch)-got)
		}
	}
	return nil
}

// classifyBatch asks the AI about one batch and returns the answers by video ID.
func (a *App) classifyBatch(batch []*Video) (map[string]aiItem, error) {
	in := make([]aiVideo, len(batch))
	for j, v := range batch {
		in[j] = aiVideo{ID: v.ID, Title: v.Title, Channel: v.Channel, Minutes: (v.DurationSec + 30) / 60,
			Tags: v.Tags, Description: truncate(v.Description, 300)}
		if !v.PublishedAt.IsZero() {
			in[j].Published = v.PublishedAt.Year()
		}
	}
	payload, _ := json.MarshalIndent(in, "", " ")
	user := "Videos:\n" + string(payload)
	if cs := a.knownCerts(); a.cfg.AI.CertPlaylists && len(cs) > 0 {
		user = "Certification names already in use (reuse the exact spelling):\n" + strings.Join(cs, "\n") + "\n\n" + user
	}
	if ev := a.knownEvents(); a.cfg.AI.EventPlaylists && len(ev) > 0 {
		user = "Event names already in use (reuse the exact spelling when it is the same event):\n" + strings.Join(ev, "\n") + "\n\n" + user
	}

	text, err := a.askAI(a.systemPrompt(), user, aiSchema, `{"items":[{"id":"...","category":"...","also":["..."],"event":"","certification":"","reason":"..."}]}`)
	if err != nil {
		return nil, err
	}
	var res aiResult
	if err := json.Unmarshal([]byte(extractJSON(text)), &res); err != nil {
		return nil, fmt.Errorf("could not read the AI's answer as JSON: %w\n%s", err, truncate(text, 500))
	}
	out := map[string]aiItem{}
	for _, it := range res.Items {
		it.Category, it.Reason, it.Event, it.Cert = strings.TrimSpace(it.Category), strings.TrimSpace(it.Reason), clean(it.Event), clean(it.Cert)
		if !a.cfg.AI.CertPlaylists {
			it.Cert = ""
		}
		var also []string
		for _, x := range it.Also {
			if x = clean(x); x != "" && x != it.Category && len(also) < a.cfg.AI.ExtraTopics {
				also = append(also, x)
			}
		}
		it.Also = also
		if !a.cfg.AI.EventPlaylists {
			it.Event = ""
		}
		if it.Category != "" {
			out[it.ID] = it
		}
	}
	return out, nil
}

// askAI sends one request to the configured provider and returns its JSON text.
// example shows the JSON shape to providers that have no schema option.
func (a *App) askAI(system, user string, schema map[string]any, example string) (string, error) {
	if a.cfg.AI.Provider != "api" && a.cfg.AI.Provider != "" {
		system += "\nReply with only a JSON object of the form " + example + " and no other text.\n"
	}
	switch a.cfg.AI.Provider {
	case "gemini":
		return a.askGemini(system, user)
	case "claude-cli":
		return a.askClaudeCLI(system, user)
	case "api", "":
		return a.askClaudeAPI(system, user, schema)
	}
	return "", fmt.Errorf("unknown AI provider %q: choose one under Connections", a.cfg.AI.Provider)
}

func (a *App) askClaudeAPI(system, user string, schema map[string]any) (string, error) {
	var opts []option.RequestOption
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		if key := a.secret(secretClaude); key != "" {
			opts = append(opts, option.WithAPIKey(key))
		}
	}
	client := anthropic.NewClient(opts...)
	model := a.aiModel()
	params := anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: 16000,
		System:    []anthropic.BetaTextBlockParam{{Text: system}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(user))},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffort(a.cfg.AI.Effort),
			Format: anthropic.BetaJSONOutputFormatParam{Schema: schema},
		},
	}
	// If a safety classifier declines a request, let the API retry it on a
	// fallback model instead of failing the whole run.
	if strings.HasPrefix(model, "claude-opus-5") || strings.HasPrefix(model, "claude-fable-5") ||
		model == "claude-sonnet-5-5" {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	resp, err := client.Beta.Messages.New(a.ctx, params)
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) && apiErr.StatusCode == 401 {
			return "", fmt.Errorf("Claude API: the key or sign-in was refused; check it under Connections\n%w", err)
		}
		if strings.Contains(err.Error(), "no Anthropic credentials") {
			return "", errors.New("the Claude API is not set up: open Connections to paste an API key, or pick Gemini or Claude Code there")
		}
		return "", fmt.Errorf("Claude API: %w", err)
	}
	switch resp.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return "", fmt.Errorf("Claude declined this batch (%s); try a smaller ai.batch_size", resp.StopDetails.Category)
	case anthropic.BetaStopReasonMaxTokens:
		return "", errors.New("Claude's answer was cut off; lower ai.batch_size in config.yaml")
	}
	var b strings.Builder
	for _, block := range resp.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String(), nil
}

// askClaudeCLI uses the locally installed Claude Code ("claude -p").
func (a *App) askClaudeCLI(system, user string) (string, error) {
	args := []string{"-p", "--output-format", "text", "--append-system-prompt", system}
	if m := a.aiModel(); m != "" {
		args = append(args, "--model", m)
	}
	cmd := exec.CommandContext(a.ctx, "claude", args...)
	cmd.Stdin = strings.NewReader(user)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = a.out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("claude -p failed: %w", err)
	}
	return out.String(), nil
}

// extractJSON returns the outermost {...} in s (the CLI may wrap it in prose or a code fence).
func extractJSON(s string) string {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return s
	}
	return s[i : j+1]
}

// askGemini uses the Gemini API with a key from Google AI Studio.
func (a *App) askGemini(system, user string) (string, error) {
	key := a.secret(secretGemini)
	if key == "" {
		return "", errors.New("no Gemini API key yet: open Connections and paste one (free at aistudio.google.com)")
	}
	client, err := genai.NewClient(a.ctx, &genai.ClientConfig{APIKey: key, Backend: genai.BackendGeminiAPI})
	if err != nil {
		return "", err
	}
	resp, err := client.Models.GenerateContent(a.ctx, a.aiModel(), genai.Text(user), &genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: system}}},
		ResponseMIMEType:  "application/json",
	})
	if err != nil {
		return "", fmt.Errorf("Gemini: %w", err)
	}
	text := resp.Text()
	if text == "" {
		return "", errors.New("Gemini returned no answer (it may have blocked the request); try again or lower ai.batch_size")
	}
	return text, nil
}

// aiKey identifies the category settings an answer was given for, so that
// videos are asked about again after the categories change.
func (a *App) aiKey() string {
	c := a.cfg.AI
	h := sha256.Sum256([]byte(strings.Join(c.Categories, "\n") + "\x00" + c.Instructions + "\x00" +
		fmt.Sprint(c.AllowNewCategories, c.ExtraTopics, c.EventPlaylists, c.CertPlaylists)))
	return hex.EncodeToString(h[:6])
}

var catSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"categories": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":   map[string]any{"type": "string"},
					"videos": map[string]any{"type": "integer"},
				},
				"required":             []string{"name", "videos"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"categories"},
	"additionalProperties": false,
}

type catSuggestion struct {
	Name   string `json:"name"`
	Videos int    `json:"videos"`
}

// suggestCategories asks the AI for a category list that fits the videos in src.
func (a *App) suggestCategories(src string) ([]catSuggestion, error) {
	var lines []string
	for _, v := range a.state.inSource(src) {
		if v.Unavailable || v.Title == "" {
			continue
		}
		lines = append(lines, "- "+clean(v.Title)+" ("+clean(v.Channel)+")")
		if len(lines) == 1500 {
			break
		}
	}
	if len(lines) == 0 {
		return nil, errors.New("import some videos first")
	}
	system := `You help a person split their YouTube "Watch later" list into playlists that are easy to browse on a TV.
Read the video titles and propose the playlist categories.
- Be specific where many videos share a subject. Technology especially: one category per programming language (e.g. "Go", "Python", "Rust"), per cloud provider ("AWS", "GCP", "Azure"), and per major tool or field ("Kubernetes", "Terraform", "Linux", "Security", "Databases").
- Use broader categories for subjects with few videos, and for non-technical subjects.
- Every category should fit at least 3 videos; fold rarer subjects into a broader category.
- Between 12 and 40 categories. Names of 1 to 4 words that read well as playlist names. No dates.
- For each category, estimate how many of the videos fit it.
`
	if g := strings.TrimSpace(a.cfg.AI.Instructions); g != "" {
		system += "\nThe person's own guidance:\n" + g + "\n"
	}
	a.logf("Asking %s to propose categories from %d video titles...\n", a.aiLabel(), len(lines))
	text, err := a.askAI(system, "Videos:\n"+strings.Join(lines, "\n"), catSchema, `{"categories":[{"name":"...","videos":12}]}`)
	if err != nil {
		return nil, err
	}
	var res struct {
		Categories []catSuggestion `json:"categories"`
	}
	if err := json.Unmarshal([]byte(extractJSON(text)), &res); err != nil {
		return nil, fmt.Errorf("could not read the AI's answer as JSON: %w\n%s", err, truncate(text, 500))
	}
	var out []catSuggestion
	for _, c := range res.Categories {
		if c.Name = clean(c.Name); c.Name != "" {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Videos > out[j].Videos })
	for _, c := range out {
		a.logf("  %4d  %s\n", c.Videos, c.Name)
	}
	return out, nil
}

// knownEvents lists the event names the AI has given so far, so that it
// reuses the same spelling in later batches.
func (a *App) knownEvents() []string {
	seen := map[string]bool{}
	for _, v := range a.state.Videos {
		if v.AIEvent != "" {
			seen[v.AIEvent] = true
		}
	}
	out := make([]string, 0, len(seen))
	for e := range seen {
		out = append(out, e)
	}
	sort.Strings(out)
	return out
}

// knownCerts lists the certification names the AI has given so far.
func (a *App) knownCerts() []string {
	seen := map[string]bool{}
	for _, v := range a.state.Videos {
		if v.AICert != "" {
			seen[v.AICert] = true
		}
	}
	out := make([]string, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

package indexer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Chat calls that work with the interfaces of OpenAI, Claude and Gemini, for
// jobs without a user waiting at the keyboard: organizing memories and
// splitting rule documents. Which thinking efforts a model takes, and how it
// wants them asked for, is learned from its answers instead of a list of
// models that would be out of date with the next release.

// Interfaces a chat service may speak.
const (
	FormatOpenAI = "openai"
	FormatClaude = "claude"
	FormatGemini = "gemini"
)

var ChatFormats = []string{FormatOpenAI, FormatClaude, FormatGemini}

// ChatEfforts are the thinking efforts to choose from; "" leaves it to the
// model.
var ChatEfforts = []string{"", "off", "low", "medium", "high", "xhigh"}

const (
	effortAuto    = "auto"
	effortOff     = "off"
	effortMinimal = "minimal"
)

// Settings of the model that organizes memories.
const (
	OrganizerEnabledKey  = "organizer_enabled"
	DefaultOrganizeText  = 4000
	DefaultOrganizeDaily = 5
	organizeTTL          = 5 * time.Minute
)

// thinkingRoom is what a request allows on top of the answer, because the
// services count thinking as output.
var thinkingRoom = map[string]int{effortAuto: 8192, effortOff: 1024, effortMinimal: 2048, "low": 4096, "medium": 10000, "high": 20000, "xhigh": 32000}

// ChatModel is one configured chat service.
type ChatModel struct {
	Format, URL, Model string
	APIKeys            []string
	Effort             string // one of ChatEfforts
	MaxTokens          int    // of the answer, thinking not included
	kind               string // for the low balance notice
	providers          []string
	overrides          ChatOverrides
	balance            balanceHook
	log                *callLog
	learn              bool
}

func (m ChatModel) enabled() bool { return m.URL != "" && m.Model != "" }

// ChatAnswer is what the model said. Effort is the one it was asked for in the
// end, which differs from the configured one when the model does not take it.
type ChatAnswer struct {
	Text, Effort string
	Thinking     int  // tokens, 0 when not reported
	Cut          bool // the token limit was reached
	Refused      bool
}

// organizer is the model for organizing memories and splitting documents.
// Unless it has a service of its own it is the language model.
func (s *Service) organizer(ctx context.Context) ChatModel {
	values := s.cachedSettings(ctx)
	if values[OrganizerEnabledKey] == "false" {
		return ChatModel{}
	}
	m := ChatModel{Effort: values["organizer_effort"], Model: values["organizer_model"], log: s.calls, balance: s.balanceHook(ctx), learn: true}
	m.MaxTokens = OrganizerNumber(values["organizer_output_tokens"], DefaultOrganizeText)
	if separate, _ := strconv.ParseBool(values["organizer_separate"]); separate {
		m.Format, m.URL, m.kind = cmp.Or(values["organizer_format"], FormatOpenAI), values["organizer_url"], "organizer"
		m.APIKeys = SplitAPIKeys(values["organizer_api_key"])
		return m
	}
	m.shareLanguageModel(s.enhanceConfig(ctx))
	return m
}

// OrganizerNumber reads a stored count, falling back when there is none.
func OrganizerNumber(raw string, fallback int) int {
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	return fallback
}

func (m *ChatModel) shareLanguageModel(cfg EnhanceConfig) {
	m.Format, m.URL, m.APIKeys, m.kind, m.providers = FormatOpenAI, cfg.URL, cfg.APIKeys, "language", cfg.Providers
	if m.Model != "" && m.Model != cfg.Model {
		return
	}
	m.Model = cfg.Model
	// What the administrator had to change for this model holds here too,
	// except its limits for prompt enhancement.
	overrides, _ := ParseChatOverrides(cfg.EnhancerOverrides)
	for name := range overrides {
		if name == "max_tokens" || name == "max_completion_tokens" || m.Effort != "" && (ChatOverrides{name: overrides[name]}).controlsThinking() {
			delete(overrides, name)
		}
	}
	m.overrides = overrides
}

// OrganizerModel tells whether organizing is possible, and with which model.
func (s *Service) OrganizerModel(ctx context.Context) (name string, ok bool) {
	m := s.organizer(ctx)
	return m.Model, m.enabled()
}

// ---- thinking ----

// thinkingStep is one way to ask for a thinking effort.
type thinkingStep struct {
	effort string
	room   int
	// set adds the request fields; limit is the request's token limit.
	set func(body map[string]any, limit int)
}

// steps lists the ways to ask for the effort, best first: the effort itself,
// the next lower ones, the next higher ones, and saying nothing.
func (m ChatModel) steps() []thinkingStep {
	efforts := map[string][]string{
		"":       {effortAuto},
		"off":    {effortOff, effortMinimal, "low", effortAuto},
		"low":    {"low", "medium", effortAuto},
		"medium": {"medium", "low", "high", effortAuto},
		"high":   {"high", "medium", "low", effortAuto},
		"xhigh":  {"xhigh", "high", "medium", "low", effortAuto},
	}[m.Effort]
	var out []thinkingStep
	for _, effort := range efforts {
		add := func(set func(map[string]any, int)) {
			out = append(out, thinkingStep{effort, thinkingRoom[effort], set})
		}
		if effort == effortAuto {
			add(func(map[string]any, int) {})
			continue
		}
		switch m.Format {
		case FormatClaude:
			claudeThinking(effort, add)
		case FormatGemini:
			geminiThinking(effort, add)
		default:
			m.openAIThinking(effort, add)
		}
	}
	return out
}

// thinkingBudget leaves at least half of a small limit to the answer.
func thinkingBudget(effort string, limit int) int {
	return max(1024, min(thinkingRoom[effort], limit/2, 24576))
}

func claudeThinking(effort string, add func(func(map[string]any, int))) {
	switch effort {
	case effortOff:
		add(func(body map[string]any, _ int) { body["thinking"] = map[string]any{"type": "disabled"} })
	case effortMinimal: // Claude starts at low
	default:
		add(func(body map[string]any, _ int) {
			body["thinking"] = map[string]any{"type": "adaptive"}
			body["output_config"] = map[string]any{"effort": effort}
		})
		// Models before Claude 4.6 think within a budget.
		add(func(body map[string]any, limit int) {
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": thinkingBudget(effort, limit)}
		})
	}
}

func geminiThinking(effort string, add func(func(map[string]any, int))) {
	config := func(body map[string]any, name string, v any) {
		body["generationConfig"].(map[string]any)["thinkingConfig"] = map[string]any{name: v}
	}
	if effort != effortOff {
		add(func(body map[string]any, _ int) { config(body, "thinkingLevel", strings.ToUpper(effort)) })
	}
	// Gemini 2.5 takes a budget instead of a level.
	if effort != effortMinimal {
		add(func(body map[string]any, limit int) {
			budget := 0
			if effort != effortOff {
				budget = thinkingBudget(effort, limit)
			}
			config(body, "thinkingBudget", budget)
		})
	}
}

func (m ChatModel) openAIThinking(effort string, add func(func(map[string]any, int))) {
	if isOpenRouter(m.URL) {
		add(func(body map[string]any, _ int) {
			if effort == effortOff {
				body["reasoning"] = map[string]any{"enabled": false}
			} else {
				body["reasoning"] = map[string]any{"effort": effort, "exclude": true}
			}
		})
		return
	}
	if effort == effortOff {
		add(func(body map[string]any, _ int) { disableThinking(body, m.URL, reasoningOff) })
		effort = "none"
	}
	add(func(body map[string]any, _ int) { body["reasoning_effort"] = effort })
}

// ---- requests ----

// chatPlan is what a model turned out to accept.
type chatPlan struct {
	step int
	// completion: it wants max_completion_tokens instead of max_tokens.
	completion bool
	// tight: it does not allow the room for thinking on top of the answer.
	tight bool
}

// chatPlans holds what was learned, by service, model and effort.
var chatPlans sync.Map

// ChatBaseURL is the address below which the requests of a format go.
func ChatBaseURL(format, raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	switch format {
	case FormatClaude:
		return strings.TrimSuffix(base, "/v1") + "/v1"
	case FormatGemini:
		return strings.TrimSuffix(strings.TrimSuffix(base, "/v1beta"), "/v1") + "/v1beta"
	}
	return strings.TrimSuffix(base, "/v1") + "/v1"
}

func (m ChatModel) request(system, user string, step thinkingStep, plan chatPlan) (address string, body map[string]any) {
	limit := m.MaxTokens
	if !plan.tight {
		limit += step.room
	}
	base := ChatBaseURL(m.Format, m.URL)
	switch m.Format {
	case FormatClaude:
		address = base + "/messages"
		body = map[string]any{"model": m.Model, "max_tokens": limit, "system": system, "messages": []map[string]string{{"role": "user", "content": user}}}
	case FormatGemini:
		address = base + "/models/" + url.PathEscape(strings.TrimPrefix(m.Model, "models/")) + ":generateContent"
		parts := func(text string) map[string]any { return map[string]any{"parts": []map[string]string{{"text": text}}} }
		content := parts(user)
		content["role"] = "user"
		body = map[string]any{"systemInstruction": parts(system), "contents": []any{content}, "generationConfig": map[string]any{"maxOutputTokens": limit}}
	default:
		address = base + "/chat/completions"
		body = map[string]any{"model": m.Model, "stream": false, "messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}}}
		if plan.completion {
			body["max_completion_tokens"] = limit
		} else {
			body["max_tokens"] = limit
		}
		if isOpenRouter(m.URL) && len(m.providers) > 0 {
			body["provider"] = map[string]any{"order": m.providers, "allow_fallbacks": true}
		}
	}
	step.set(body, limit)
	m.overrides.apply(body)
	return address, body
}

func (m ChatModel) auth() func(http.Header, string) {
	switch m.Format {
	case FormatClaude:
		return func(h http.Header, key string) {
			h.Set("anthropic-version", "2023-06-01")
			if key != "" {
				h.Set("x-api-key", key)
			}
		}
	case FormatGemini:
		return func(h http.Header, key string) {
			if key != "" {
				h.Set("x-goog-api-key", key)
			}
		}
	}
	return nil
}

// chatHTTP gives a thinking model time. It follows no redirects, which would
// carry the key along.
var chatHTTP = &http.Client{Timeout: organizeTTL, Transport: embedHTTP.Transport, CheckRedirect: probeHTTP.CheckRedirect}

var (
	thinkingErrorRE = regexp.MustCompile(`(?i)thinking|reasoning|effort|budget`)
	limitErrorRE    = regexp.MustCompile(`(?i)max_?(?:completion_?|output_?)?tokens|maximum.{0,40}tokens`)
	contextErrorRE  = regexp.MustCompile(`(?i)context|prompt|input`)
)

// ask sends one request, in the ways the model may accept until it does.
func (m ChatModel) ask(ctx context.Context, purpose, system, user string) (ChatAnswer, error) {
	client, ok := ctx.Value(httpClientKey{}).(*http.Client)
	if !ok {
		client = chatHTTP
	}
	steps := m.steps()
	id := strings.Join([]string{m.Format, m.URL, m.Model, m.Effort}, "\x00")
	var plan chatPlan
	if known, ok := chatPlans.Load(id); ok {
		plan = known.(chatPlan)
	}
	long := false // it is this request that leaves no room for thinking
	call := callMeta{log: m.log, kind: callLLM, purpose: purpose, model: m.Model, auth: m.auth()}
	key := pickAPIKey(m.APIKeys)
	for {
		step := steps[plan.step]
		address, body := m.request(system, user, step, plan)
		var response chatResponse
		call.attempt++
		err := postJSONWithClient(ctx, client, call, address, key, body, &response)
		m.balance.check(err, m.kind, m.URL, m.Model, key)
		if err == nil {
			answer := response.answer()
			switch {
			case plan.tight && answer.Cut:
				// Thinking used up the answer's room. Perhaps there is more now.
				chatPlans.Delete(id)
			case m.learn:
				learned := plan
				learned.tight = plan.tight && !long
				chatPlans.Store(id, learned)
			}
			answer.Effort = step.effort
			return answer, nil
		}
		var refused *modelHTTPError
		if !errors.As(err, &refused) || refused.StatusCode != http.StatusBadRequest && refused.StatusCode != http.StatusUnprocessableEntity {
			return ChatAnswer{}, err
		}
		_, reason := errorTexts(refused.Body)
		switch {
		case m.Format == FormatOpenAI && !plan.completion && strings.Contains(reason, "max_completion_tokens"):
			plan.completion = true
		case !plan.tight && limitErrorRE.MatchString(reason):
			plan.tight, long = true, contextErrorRE.MatchString(reason)
		case thinkingErrorRE.MatchString(reason) && plan.step+1 < len(steps):
			plan.step++
		default:
			// What was learned may no longer hold.
			chatPlans.Delete(id)
			return ChatAnswer{}, err
		}
	}
}

// chatResponse has the fields of all three formats; each service fills its own.
type chatResponse struct {
	// OpenAI
	Choices []struct {
		Message struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	// Claude
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	// Gemini
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`

	Usage struct {
		CompletionTokensDetails struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
		OutputTokensDetails struct {
			ThinkingTokens int `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	UsageMetadata struct {
		ThoughtsTokenCount int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

func (r chatResponse) answer() ChatAnswer {
	var text strings.Builder
	finish := r.StopReason
	refused := r.PromptFeedback.BlockReason != ""
	if len(r.Choices) > 0 {
		c := r.Choices[0]
		text.WriteString(c.Message.Content)
		finish = c.FinishReason
		refused = c.Message.Refusal != ""
	}
	for _, part := range r.Content {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	if len(r.Candidates) > 0 {
		for _, part := range r.Candidates[0].Content.Parts {
			if !part.Thought {
				text.WriteString(part.Text)
			}
		}
		finish = r.Candidates[0].FinishReason
	}
	finish = strings.ToLower(finish)
	return ChatAnswer{
		Text:     strings.TrimSpace(stripThinkBlocks(text.String())),
		Thinking: r.Usage.CompletionTokensDetails.ReasoningTokens + r.Usage.OutputTokensDetails.ThinkingTokens + r.UsageMetadata.ThoughtsTokenCount,
		Cut:      slices.Contains([]string{"length", "max_tokens", "model_context_window_exceeded"}, finish),
		Refused:  refused || slices.Contains([]string{"refusal", "content_filter", "safety", "recitation", "prohibited_content", "blocklist", "spii"}, finish),
	}
}

// ---- connection test ----

// organizerProbe describes the organizing model as the form has it.
func (s *Service) organizerProbe(ctx context.Context, rs domain.RetrievalSettings) (ChatModel, error) {
	m := ChatModel{Effort: rs.OrganizerEffort, Model: strings.TrimSpace(rs.OrganizerModel), log: s.calls, MaxTokens: 256}
	if !rs.OrganizerSeparate {
		cfg := s.languageProbeConfig(ctx, rs)
		cfg.EnhancerOverrides = rs.EnhancerOverrides
		m.shareLanguageModel(cfg)
	} else {
		m.Format, m.URL = cmp.Or(rs.OrganizerFormat, FormatOpenAI), strings.TrimSpace(rs.OrganizerURL)
		m.APIKeys = s.separateProbeKeys(ctx, rs.OrganizerAPIKey, m.URL, "organizer")
	}
	if m.URL == "" {
		return m, errors.New("service URL is not configured")
	}
	return m, validateProbeURL(m.URL)
}

// TestOrganizer sends the organizing model one small request and tells which
// thinking effort it really gets.
func (s *Service) TestOrganizer(ctx context.Context, rs domain.RetrievalSettings) []ModelCheck {
	m, err := s.organizerProbe(ctx, rs)
	if err != nil {
		return []ModelCheck{{Name: "organizer", Model: m.Model, Detail: err.Error()}}
	}
	effort := ""
	check := runCheckWith(ctx, slowProbeHTTP, "organizer", m.Model, func(ctx context.Context) (string, error) {
		answer, err := m.ask(ctx, purposeTest, "Answer with one JSON object and nothing else.", `Two notes say: "retries: at most 5" and "payment retries stop after five attempts". Do they say the same? Answer {"same":true} or {"same":false}.`)
		if err != nil {
			return "", err
		}
		effort = answer.Effort
		if answer.Text == "" {
			return "", errors.New("the model returned no text")
		}
		detail := fmt.Sprintf("replied %q", truncateRunes(answer.Text, 60))
		if answer.Thinking > 0 {
			detail += fmt.Sprintf(", %d thinking tokens", answer.Thinking)
		}
		return detail, nil
	})
	check.Effort = effort
	return []ModelCheck{check}
}

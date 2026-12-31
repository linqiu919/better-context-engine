package indexer

import (
	"bytes"
	"cmp"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// EmbeddingConfig is resolved per call from admin retrieval settings, falling
// back to environment defaults, so the console can switch models at runtime.
type EmbeddingConfig struct {
	Provider string
	URL      string
	Model    string
	// APIKeys holds one or more credentials for the embedding/rerank provider.
	// Multiple keys (newline/comma-separated in settings) are round-robined
	// per HTTP request so heavy backfill embedding and search-time rerank
	// spread across the accounts' separate TPM pools instead of exhausting one.
	APIKeys []string
	// Dimensions is optional (0 = the model's default width). When set it is
	// requested from OpenAI-compatible providers using DimensionsField and
	// enforced on the result.
	Dimensions      int
	InputType       bool
	DimensionsField string
	// limiter is the service-wide concurrency control; nil runs without one
	// (trials, connection tests).
	limiter *embedLimiter
	// share avoids embedding one text twice at the same time; nil like limiter.
	share *embedShare
	// search marks document embeds a search is waiting for: they skip the
	// line of background work.
	search  bool
	balance balanceHook
	log     *callLog
	attempt int    // of the request being sent, for the log
	purpose string // for the log, when the kind of texts does not tell it
}

// EmbeddingDimensionsFields lists the accepted JSON field names for requesting
// a custom embedding width from OpenAI-compatible endpoints.
var EmbeddingDimensionsFields = []string{"dimensions", "output_dimension"}

// NormalizeEmbeddingDimensionsField returns a valid dimensions parameter name,
// defaulting to the standard OpenAI "dimensions" field.
func NormalizeEmbeddingDimensionsField(raw string) string {
	switch strings.TrimSpace(raw) {
	case "output_dimension":
		return "output_dimension"
	default:
		return "dimensions"
	}
}

// requestDimensions is the width to ask for and enforce; 0 keeps the
// model's default width. The ollama path has no such request field.
func (c EmbeddingConfig) requestDimensions() int {
	if c.Dimensions > 0 && !strings.EqualFold(c.Provider, "ollama") {
		return c.Dimensions
	}
	return 0
}

func (c EmbeddingConfig) enabled() bool { return c.URL != "" && c.Model != "" }

// keyCursor is the global round-robin position over multi-key credential
// lists. One counter for both embedding and rerank requests: each Voyage-style
// account meters embed and rerank against the same TPM pool, so interleaving
// the two paths across keys is exactly the point.
var keyCursor atomic.Uint64

func pickAPIKey(keys []string) string {
	switch len(keys) {
	case 0:
		return ""
	case 1:
		return keys[0]
	}
	return keys[keyCursor.Add(1)%uint64(len(keys))]
}

// SplitAPIKeys parses a settings value holding one or more API keys separated
// by newlines, commas or whitespace (keys never contain any of those).
func SplitAPIKeys(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func (s *Service) embeddingConfig(ctx context.Context) EmbeddingConfig {
	values := s.cachedSettings(ctx)
	get := func(key, fallback string) string {
		if v := values[key]; v != "" {
			return v
		}
		return fallback
	}
	cfg := EmbeddingConfig{
		Provider: get("embedding_provider", s.defaults.EmbeddingProvider),
		URL:      get("embedding_url", s.defaults.EmbeddingURL),
		Model:    get("embedding_model", s.defaults.EmbeddingModel),
		APIKeys:  SplitAPIKeys(get("model_api_key", s.defaults.ModelAPIKey)),
	}
	// Dedicated credential(s) for the embedding/rerank provider (both paths
	// share them — see rerankConfig); empty keeps the shared model key.
	if keys := SplitAPIKeys(values["embedding_api_key"]); len(keys) > 0 {
		cfg.APIKeys = keys
	}
	cfg.Dimensions = s.defaults.EmbeddingDimensions
	// A stored "0" means "model default" and must not fall back to the env.
	if dims, err := strconv.Atoi(strings.TrimSpace(values["embedding_dimensions"])); err == nil && dims >= 0 {
		cfg.Dimensions = dims
	}
	if v := strings.TrimSpace(values["embedding_input_type"]); v != "" {
		cfg.InputType, _ = strconv.ParseBool(v)
	}
	cfg.DimensionsField = NormalizeEmbeddingDimensionsField(values["embedding_dimensions_field"])
	if !isTrial(ctx) {
		cfg.limiter, cfg.share = &s.embedLimiter, &s.embedShare
	}
	cfg.balance, cfg.log = s.balanceHook(ctx), s.calls
	return cfg
}

const (
	embedBatchSize = 16
	embedMaxChars  = 24000
	// Texts the provider refuses as too long are halved down to this size.
	embedMinInputBytes = 512
	// Batches within one embedInputs call fly in parallel up to this cap: all
	// of the first-search inline backfill (syncEmbedLimit) at once.
	embedBatchConcurrency = 16
	// Backfill commit granularity: vectors persist per group of this many
	// chunks. A worker keeps this many groups going, enough to fill
	// embedLimitMax on its own; embedLimiter decides how many requests are
	// really in flight.
	embedCommitSize        = 64
	embedCommitConcurrency = 16
	// Vector writes at once, over all workers and searches, so a fast provider
	// cannot take the database connections searches need.
	embedWriteConcurrency = 4
	// Chunks per "which already have a vector" query of the backfill.
	embedLookupBatch = 2000
	// Cap model API response bodies so a misbehaving or hostile upstream
	// cannot exhaust process memory while decoding JSON.
	maxModelResponseBytes = 32 << 20
)

// Shared client for all three model paths (embed / rerank / chat). Broad mode
// fans out up to 5 parallel rerank calls plus embedding batches against the
// same model host; the default transport keeps only 2 idle connections per
// host, so every burst paid fresh TLS handshakes to the cloud endpoint.
var embedHTTP = &http.Client{
	Timeout: 120 * time.Second,
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	},
}

// embedTextsKind returns one L2-normalized vector per input, preserving order,
// or an error when any input has none.
func embedTextsKind(ctx context.Context, cfg EmbeddingConfig, inputs []string, kind string) ([][]float32, error) {
	vectors, rejected, err := embedInputs(ctx, cfg, inputs, kind, true)
	if err != nil {
		return nil, err
	}
	if slices.Contains(rejected, true) {
		return nil, errors.New("embedding server refused an input as too long")
	}
	return vectors, nil
}

// embedInputs returns one L2-normalized vector per input, preserving order; an
// input without one is nil. rejected marks inputs the provider refuses even
// shortened, so retrying them is pointless; err is the first other failure.
// With failFast one failed batch aborts the rest, otherwise the other batches
// finish and their vectors are returned along with err.
func embedInputs(ctx context.Context, cfg EmbeddingConfig, inputs []string, kind string, failFast bool) ([][]float32, []bool, error) {
	out := make([][]float32, len(inputs))
	rejected := make([]bool, len(inputs))
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, embedBatchConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for start := 0; start < len(inputs) && cctx.Err() == nil; start += embedBatchSize {
		end := min(start+embedBatchSize, len(inputs))
		batch := make([]string, 0, end-start)
		for _, text := range inputs[start:end] {
			text = truncateUTF8(text, embedMaxChars)
			if strings.TrimSpace(text) == "" {
				text = " "
			}
			batch = append(batch, text)
		}
		select {
		case sem <- struct{}{}:
		case <-cctx.Done():
			continue
		}
		wg.Add(1)
		go func(start int, batch []string) {
			defer wg.Done()
			defer func() { <-sem }()
			vectors, refused, err := embedSplitting(cctx, cfg, batch, kind)
			copy(out[start:], vectors)
			copy(rejected[start:], refused)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				if failFast {
					cancel()
				}
			}
		}(start, batch)
	}
	wg.Wait()
	if firstErr == nil {
		firstErr = ctx.Err()
	}
	for _, v := range out {
		normalize(v)
	}
	return out, rejected, firstErr
}

// embedSplitting embeds one batch. When the provider refuses it for its size
// the batch is halved, and a single refused text is shortened, so one oversized
// chunk costs neither its neighbours nor its own vector.
func embedSplitting(ctx context.Context, cfg EmbeddingConfig, inputs []string, kind string) ([][]float32, []bool, error) {
	vectors, err := embedBatch(ctx, cfg, inputs, kind)
	if err == nil {
		return vectors, make([]bool, len(inputs)), nil
	}
	if !isInputTooLong(err) {
		return make([][]float32, len(inputs)), make([]bool, len(inputs)), err
	}
	if len(inputs) == 1 {
		if len(inputs[0]) <= embedMinInputBytes {
			return make([][]float32, 1), []bool{true}, nil
		}
		return embedSplitting(ctx, cfg, []string{truncateUTF8(inputs[0], max(embedMinInputBytes, len(inputs[0])/2))}, kind)
	}
	mid := len(inputs) / 2
	left, leftRejected, err := embedSplitting(ctx, cfg, inputs[:mid], kind)
	right, rightRejected, rightErr := embedSplitting(ctx, cfg, inputs[mid:], kind)
	if err == nil {
		err = rightErr
	}
	return slices.Concat(left, right), slices.Concat(leftRejected, rightRejected), err
}

// checkVectors validates the response shape. The width is enforced only when
// one is configured (and thus requested): otherwise the model's default width
// stands (vector reads filter by dims=len(query)), and only empty vectors are
// rejected.
func checkVectors(cfg EmbeddingConfig, vectors [][]float32, inputs int) error {
	if len(vectors) != inputs {
		return fmt.Errorf("embedding server returned %d vectors for %d inputs", len(vectors), inputs)
	}
	want := cfg.requestDimensions()
	for _, v := range vectors {
		if len(v) == 0 {
			return fmt.Errorf("embedding server returned an empty vector")
		}
		if want > 0 && len(v) != want {
			return fmt.Errorf("embedding server returned %d dimensions, requested %d", len(v), want)
		}
	}
	return nil
}

// embedQuery embeds the search query. Instruction-aware embedding models take
// a task prefix on the query side only (documents embed bare), and skipping it
// costs real recall — the Nomic code embedders were trained with it mandatory.
func embedQuery(ctx context.Context, cfg EmbeddingConfig, query string) ([]float32, error) {
	model := strings.ToLower(cfg.Model)
	switch {
	case strings.Contains(model, "qwen3-embedding"):
		query = "Instruct: Given a natural language question about a codebase, retrieve the most relevant source code snippets\nQuery: " + query
	case strings.Contains(model, "nomic-embed-code") || strings.Contains(model, "coderankembed"):
		query = "Represent this query for searching relevant code: " + query
	}
	// Providers using input_type for query/document asymmetry opt in via the
	// embedding_input_type setting rather than a text prefix (see embedOpenAI).
	vectors, err := embedTextsKind(ctx, cfg, []string{query}, "query")
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

const (
	queryCacheMax = 2048
	queryCacheTTL = 6 * time.Hour
)

type queryCacheEntry[T any] struct {
	key   string
	value T
	exp   time.Time
}

// Independent, bounded caches for query vectors, term expansions and enhanced
// prompts. The first two can be reused across snapshots because neither depends
// on file contents; enhanced prompts carry the snapshot in their key.
type queryLRU[T any] struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	lru     *list.List
}

func queryEmbedCacheKey(cfg EmbeddingConfig, query string) string {
	return fmt.Sprintf("%s|%s|%s|%d|%t|%s|%s", cfg.Provider, cfg.URL, cfg.Model, cfg.requestDimensions(), cfg.InputType, NormalizeEmbeddingDimensionsField(cfg.DimensionsField), query)
}

func (c *queryLRU[T]) get(key string) (T, bool) {
	var zero T
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return zero, false
	}
	el, ok := c.entries[key]
	if !ok {
		return zero, false
	}
	e := el.Value.(*queryCacheEntry[T])
	if time.Now().After(e.exp) {
		c.lru.Remove(el)
		delete(c.entries, key)
		return zero, false
	}
	c.lru.MoveToFront(el)
	return e.value, true
}

func (c *queryLRU[T]) put(key string, value T) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]*list.Element{}
		c.lru = list.New()
	}
	exp := time.Now().Add(queryCacheTTL)
	if el, ok := c.entries[key]; ok {
		e := el.Value.(*queryCacheEntry[T])
		e.value = value
		e.exp = exp
		c.lru.MoveToFront(el)
		return
	}
	el := c.lru.PushFront(&queryCacheEntry[T]{key: key, value: value, exp: exp})
	c.entries[key] = el
	for len(c.entries) > queryCacheMax {
		back := c.lru.Back()
		if back == nil {
			break
		}
		ev := back.Value.(*queryCacheEntry[T])
		c.lru.Remove(back)
		delete(c.entries, ev.key)
	}
}

func (c *queryLRU[T]) flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.lru = nil
}

// embedBatch sends one request, without the texts another one is embedding. A
// background batch refused by a rate limit or an overloaded provider gets back
// in line, so that costs it time and not its vectors; searches cannot wait and
// get the error.
func embedBatch(ctx context.Context, cfg EmbeddingConfig, inputs []string, kind string) ([][]float32, error) {
	search := cfg.search || kind == "query"
	share := cfg.share
	if kind == "query" {
		share = nil // startQueryEmbed has its own cache
	}
	for try := 1; ; try++ {
		grant, err := cfg.limiter.acquire(ctx, cfg, search)
		if err != nil {
			return nil, err
		}
		// The slot goes back before waiting for texts others are embedding.
		cfg.attempt = try
		vectors, missing, err := share.request(ctx, cfg, inputs, search, func(ctx context.Context, texts []string) (vectors [][]float32, err error) {
			switch {
			case len(texts) == 0:
				cfg.limiter.release(cfg, grant, nil, true)
				return nil, nil
			case strings.EqualFold(cfg.Provider, "ollama"):
				vectors, err = embedOllama(ctx, cfg, grant.key, texts, kind)
			default:
				vectors, err = embedOpenAI(ctx, cfg, grant.key, texts, kind)
			}
			if err == nil {
				err = checkVectors(cfg, vectors, len(texts))
			}
			cfg.limiter.release(cfg, grant, err, ctx.Err() != nil)
			if err != nil {
				return nil, err
			}
			return vectors, nil
		})
		if len(missing) > 0 {
			rest := make([]string, len(missing))
			for j, i := range missing {
				rest[j] = inputs[i]
			}
			again, err := embedBatch(ctx, cfg, rest, kind)
			if err != nil {
				return nil, err
			}
			for j, i := range missing {
				vectors[i] = again[j]
			}
		}
		if retry := isRateLimited(err) || isOverloaded(err); !retry || search || cfg.limiter == nil || try == embedMaxTries {
			return vectors, err
		}
	}
}

// embedCall describes an embedding request to the call log.
func embedCall(cfg EmbeddingConfig, inputs int, kind string, dims func() int) callMeta {
	purpose := purposeCode
	if kind == "query" {
		purpose = purposeQuery
	}
	purpose = cmp.Or(cfg.purpose, purpose)
	return callMeta{log: cfg.log, kind: callEmbedding, purpose: purpose, model: cfg.Model, attempt: cfg.attempt, items: inputs, dims: dims}
}

func embedOllama(ctx context.Context, cfg EmbeddingConfig, key string, inputs []string, kind string) ([][]float32, error) {
	var response struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	url := strings.TrimSuffix(cfg.URL, "/") + "/api/embed"
	call := embedCall(cfg, len(inputs), kind, func() int {
		if len(response.Embeddings) == 0 {
			return 0
		}
		return len(response.Embeddings[0])
	})
	err := postJSON(ctx, call, url, key, map[string]any{"model": cfg.Model, "input": inputs}, &response)
	cfg.balance.check(err, "embedding", cfg.URL, cfg.Model, key)
	if err != nil {
		return nil, err
	}
	return response.Embeddings, nil
}

func embedOpenAI(ctx context.Context, cfg EmbeddingConfig, key string, inputs []string, kind string) ([][]float32, error) {
	var response struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	url := strings.TrimSuffix(cfg.URL, "/")
	if !strings.HasSuffix(url, "/v1") {
		url += "/v1"
	}
	body := map[string]any{"model": cfg.Model, "input": inputs}
	// Asymmetric retrieval providers can opt in to receiving input_type
	// ("query" / "document") via settings; off by default because strict
	// OpenAI-compatible gateways may reject unknown fields.
	if kind != "" && cfg.InputType {
		body["input_type"] = kind
	}
	// Only when a width is configured: fixed-width models may reject the
	// field. Field name is configurable ("dimensions" or "output_dimension").
	if d := cfg.requestDimensions(); d > 0 {
		body[NormalizeEmbeddingDimensionsField(cfg.DimensionsField)] = d
	}
	call := embedCall(cfg, len(inputs), kind, func() int {
		if len(response.Data) == 0 {
			return 0
		}
		return len(response.Data[0].Embedding)
	})
	err := postJSON(ctx, call, url+"/embeddings", key, body, &response)
	cfg.balance.check(err, "embedding", cfg.URL, cfg.Model, key)
	if err != nil {
		return nil, err
	}
	if len(response.Data) != len(inputs) {
		return nil, fmt.Errorf("embedding server returned %d vectors for %d inputs", len(response.Data), len(inputs))
	}
	out := make([][]float32, len(inputs))
	seen := make([]bool, len(inputs))
	for i, d := range response.Data {
		idx := i
		if d.Index != nil {
			idx = *d.Index
		}
		if idx < 0 || idx >= len(inputs) || seen[idx] {
			return nil, fmt.Errorf("embedding server returned invalid or duplicate index %d", idx)
		}
		seen[idx] = true
		out[idx] = d.Embedding
	}
	return out, nil
}

// disableThinking suppresses hybrid-model reasoning in every provider
// dialect the chat calls may hit. enable_thinking is the SiliconFlow/Qwen
// field, ignored where unknown. OpenRouter does NOT forward it upstream and
// instead honors a unified "reasoning" object — without it, Qwen hybrid
// models there burn the whole max_tokens budget on reasoning and return null
// content, which silently kills expansion/decomposition/summaries. The
// reasoning field is gated to OpenRouter because strict OpenAI-compatible
// gateways (vLLM) can reject unknown top-level parameters outright.
//
// Some models (e.g. Gemini 3.x on OpenRouter) cannot turn reasoning off and
// reject the request with 400. postChatWithPolicy learns those from the error and
// marks the model in mandatoryReasoning; from then on it gets the smallest
// reasoning effort instead, with r.Headroom extra output tokens so the
// thinking does not eat the caller's max_tokens budget for content. An
// explicit r.Effort (admin-configured, prompt enhance only) skips all that
// and asks for that effort directly.
func disableThinking(body map[string]any, url string, r Reasoning) {
	body["enable_thinking"] = false
	// Workers AI reasoning models (GLM, Kimi) read the toggle from their chat
	// template kwargs and ignore the top-level flag; other servers may reject
	// the unknown field, so it is sent to Cloudflare only (direct, or via AI
	// Gateway's /compat endpoint, which names the model workers-ai/...).
	model, _ := body["model"].(string)
	if isCloudflareAI(url) || strings.HasPrefix(strings.ToLower(model), "workers-ai/") {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}
	if !isOpenRouter(url) {
		return
	}
	effort := r.Effort
	if effort == "" {
		if _, ok := mandatoryReasoning.Load(model); !ok {
			body["reasoning"] = map[string]any{"enabled": false}
			return
		}
		effort = "minimal"
	}
	body["reasoning"] = map[string]any{"effort": effort, "exclude": true}
	if n, ok := body["max_tokens"].(int); ok {
		body["max_tokens"] = n + r.Headroom
	}
}

const reasoningHeadroom = 512

// Reasoning is the thinking policy of one chat call. An empty Effort keeps
// thinking off (minimal only when the model refuses off); an explicit one
// is sent as-is on OpenRouter. Headroom is added to max_tokens whenever the
// model thinks, so reasoning does not eat the content budget.
type Reasoning struct {
	Effort   string
	Headroom int
}

// reasoningOff is the policy of every latency-bound enhancer-side call.
var reasoningOff = Reasoning{Headroom: reasoningHeadroom}

// ReasoningEfforts are the accepted enhancer_reasoning_effort values; ""
// means auto (off, minimal when mandatory).
var ReasoningEfforts = []string{"", "minimal", "low", "medium", "high"}

// mandatoryReasoning holds model IDs whose endpoint refused reasoning off,
// learned at runtime so no model list is hard-coded.
var mandatoryReasoning sync.Map

func isOpenRouter(url string) bool { return strings.Contains(strings.ToLower(url), "openrouter") }

// isCloudflareAI matches Workers AI's OpenAI-compatible endpoint, directly or
// through AI Gateway.
func isCloudflareAI(url string) bool {
	u := strings.ToLower(url)
	return (strings.Contains(u, "api.cloudflare.com") && strings.Contains(u, "/ai/")) ||
		(strings.Contains(u, "gateway.ai.cloudflare.com") && strings.Contains(u, "workers-ai"))
}

// applyChatOptions is the single hook every enhancer-side chat call passes
// its body through: the thinking policy, plus OpenRouter provider routing.
// Every enhancer-side call is latency-bound and its time is dominated by
// output tokens, so routing sorts by throughput instead of OpenRouter's
// default price-weighted balance. Admin-pinned providers still come first
// (order wins over sort; sort ranks the fallbacks), and fallbacks stay
// allowed so OpenRouter still serves the request when all of them are
// down. The field is gated to OpenRouter like "reasoning" above.
func (c EnhanceConfig) applyChatOptions(body map[string]any, url string, r Reasoning, overrides ChatOverrides) {
	if !overrides.controlsThinking() {
		disableThinking(body, url, r)
	}
	if isOpenRouter(url) {
		provider := map[string]any{"sort": "throughput", "allow_fallbacks": true}
		if len(c.Providers) > 0 {
			provider["order"] = c.Providers
		}
		body["provider"] = provider
	}
	overrides.apply(body)
}

// postQuery serves the search-time helpers (query expansion and
// decomposition). They keep their own overrides, independent of the enhancer
// and summary ones. url is the /v1 base.
func (c EnhanceConfig) postQuery(ctx context.Context, purpose, url string, body map[string]any, output any, persistMandatory bool) error {
	return c.postChatWithPolicy(ctx, purpose, url, body, output, reasoningOff, c.QueryOverrides, persistMandatory)
}

type httpClientKey struct{}

func withHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return context.WithValue(ctx, httpClientKey{}, client)
}

func httpClientFrom(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(httpClientKey{}).(*http.Client); ok && c != nil {
		return c
	}
	return embedHTTP
}

func (c EnhanceConfig) postEnhance(ctx context.Context, url string, body map[string]any, output any) error {
	return c.postChatWithPolicy(ctx, purposeEnhance, url, body, output, c.Reasoning, c.EnhancerOverrides, true)
}

func (c EnhanceConfig) postChatWithPolicy(ctx context.Context, purpose, url string, body map[string]any, output any, r Reasoning, rawOverrides string, persistMandatory bool) error {
	overrides, err := ParseChatOverrides(rawOverrides)
	if err != nil {
		return err
	}
	model, _ := body["model"].(string)
	call := callMeta{log: c.log, kind: callLLM, purpose: purpose, model: model}
	post := func() error {
		key := c.apiKey()
		call.attempt++
		err := postJSON(ctx, call, url+"/chat/completions", key, body, output)
		c.balance.check(err, "language", c.URL, model, key)
		return err
	}
	c.applyChatOptions(body, url, r, overrides)
	err = post()
	if err == nil || overrides.controlsThinking() || r.Effort != "" || !isOpenRouter(url) || !strings.Contains(strings.ToLower(err.Error()), "reasoning is mandatory") {
		return err
	}
	// The refusal only happens with reasoning off, so the retry (now minimal
	// effort) runs at most once per call, also for requests already in flight
	// when another one learned the model.
	if persistMandatory {
		mandatoryReasoning.Store(model, true)
		c.applyChatOptions(body, url, r, overrides)
	} else {
		// Probe paths must not mutate process-wide runtime state: retry
		// locally with minimal effort without recording into mandatoryReasoning.
		retry := r
		retry.Effort = "minimal"
		c.applyChatOptions(body, url, retry, overrides)
	}
	return post()
}

// ParseProviderList splits a stored provider list (comma/newline/space
// separated, same grammar as API key lists) and drops duplicates while
// keeping order. Never returns nil so the settings API serializes [].
func ParseProviderList(raw string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range SplitAPIKeys(raw) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// postJSON is the shared HTTP client for all model backends (embedding,
// reranker, enhancer). A non-empty apiKey is sent as a Bearer token so cloud
// platforms (SiliconFlow, OpenAI, ...) work, or as call.auth puts it; local
// servers ignore the header.
// Every request it sends goes to the call log, described by call.
func postJSON(ctx context.Context, call callMeta, url, apiKey string, input, output any) error {
	return postJSONWithClient(ctx, httpClientFrom(ctx), call, url, apiKey, input, output)
}

func postJSONWithClient(ctx context.Context, client *http.Client, call callMeta, url, apiKey string, input, output any) (err error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if call.auth != nil {
		call.auth(req.Header, apiKey)
	} else if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	record, status := call.begin(ctx, url, apiKey, raw), 0
	defer func() { record.finish(status, err) }()
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	status = res.StatusCode
	if res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, errorBodyBytes))
		record.refused(body)
		return &modelHTTPError{StatusCode: res.StatusCode, Status: res.Status, Body: strings.TrimSpace(string(body)), RetryAfter: parseRetryAfter(res.Header.Get("Retry-After"))}
	}
	var head bodyHead
	var seen io.Writer = &head
	if record != nil {
		seen = io.MultiWriter(&head, record)
	}
	if err := json.NewDecoder(io.TeeReader(io.LimitReader(res.Body, maxModelResponseBytes), seen)).Decode(output); err != nil {
		return err
	}
	return head.refusal(res)
}

// truncateUTF8 clips s to at most maxBytes bytes without splitting a
// multi-byte UTF-8 sequence (PostgreSQL rejects invalid UTF-8 with 22021).
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:i])
		if r != utf8.RuneError || size != 1 {
			break
		}
		i--
	}
	return s[:i]
}

func normalize(v []float32) {
	var sum float64
	for _, f := range v {
		sum += float64(f) * float64(f)
	}
	if sum == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}

func dot(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

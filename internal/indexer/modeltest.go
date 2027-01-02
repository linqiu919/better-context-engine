package indexer

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Model connectivity probes behind the console "Test" buttons. They take the
// admin's unsaved form values and exercise the same wire protocol the live
// paths use, with two extra guards:
//   - stored credentials are never sent to a different scheme/host than the
//     saved configuration (so changing the URL with an empty key field cannot
//     exfiltrate the server's MODEL_API_KEY);
//   - probes use an isolated HTTP client that blocks redirects and cloud
//     metadata / link-local endpoints, and never mutates global runtime state.

// ModelCheck is one probed capability (embedding, reranker, enhancer, ...).
type ModelCheck struct {
	Name   string `json:"name"`
	Model  string `json:"model"`
	OK     bool   `json:"ok"`
	Ms     int64  `json:"ms"`
	Detail string `json:"detail"`
	// Output is what the model actually answered to a realistic sample; only
	// SampleModels fills it.
	Output string `json:"output,omitempty"`
	// Effort is the thinking effort the model accepted, see TestOrganizer.
	Effort string `json:"effort,omitempty"`
}

const (
	modelTestTTL = 20 * time.Second
	slowTestTTL  = time.Minute // for a model that thinks before it answers
)

// blockedProbePrefixes blocks cloud metadata and link-local/unspecified
// addresses while still allowing loopback and RFC1918 hosts for self-hosted
// ollama/vLLM deployments.
var blockedProbePrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

func isBlockedProbeIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range blockedProbePrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func validateProbeURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid service URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("service URL must use http or https")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return fmt.Errorf("service URL must include a host")
	}
	if host == "metadata.google.internal" || host == "metadata.goog" {
		return fmt.Errorf("target host is not allowed")
	}
	if ip, err := netip.ParseAddr(host); err == nil && isBlockedProbeIP(ip) {
		return fmt.Errorf("target address is not allowed")
	}
	return nil
}

// normalizedOrigin compares scheme + host + effective port so credentials are
// only reused when probing the same configured endpoint.
func normalizedOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if (scheme != "http" && scheme != "https") || host == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}

func sameProbeOrigin(targetURL, savedURL string) bool {
	a, okA := normalizedOrigin(targetURL)
	b, okB := normalizedOrigin(savedURL)
	return okA && okB && a == b
}

// SameServiceOrigin reports whether two service URLs share scheme, host and
// port, so a key entered for one may be sent to the other.
func SameServiceOrigin(a, b string) bool { return sameProbeOrigin(a, b) }

// ServiceHTTP is the client for addresses an administrator entered: it follows
// no redirects, which could carry a secret elsewhere, and refuses cloud
// metadata addresses.
func ServiceHTTP() *http.Client { return probeHTTP }

// CheckServiceURL rejects what ServiceHTTP must not call.
func CheckServiceURL(raw string) error { return validateProbeURL(raw) }

var probeDialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

var probeHTTP = &http.Client{
	Timeout: modelTestTTL,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ipAddr := range ips {
				parsed, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok || isBlockedProbeIP(parsed) {
					return nil, fmt.Errorf("target address is not allowed")
				}
				conn, err := probeDialer.DialContext(ctx, network, net.JoinHostPort(parsed.Unmap().String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("no dialable address for %s", host)
		},
	},
}

var slowProbeHTTP = &http.Client{Timeout: slowTestTTL, CheckRedirect: probeHTTP.CheckRedirect, Transport: probeHTTP.Transport}

type probeSettingsKey struct{}

// WithProbeSettings makes connectivity tests under ctx take values as the
// saved settings, so unsaved edits of the stored key lists are tested too.
func WithProbeSettings(ctx context.Context, values map[string]string) context.Context {
	return context.WithValue(ctx, probeSettingsKey{}, values)
}

func (s *Service) probeSettings(ctx context.Context) map[string]string {
	if values, ok := ctx.Value(probeSettingsKey{}).(map[string]string); ok {
		return values
	}
	values, _ := s.store.GetSettings(ctx)
	return values
}

// probeKeys resolves credentials for a connectivity test. An explicit key in
// the form always wins; stored/env credentials are only reused when the tested
// URL matches the currently saved endpoint's origin, preventing an unsaved URL
// from receiving the server's MODEL_API_KEY.
func (s *Service) probeKeys(ctx context.Context, dedicated, targetURL, savedKeySetting, savedURLSetting, defaultURL string) []string {
	if keys := SplitAPIKeys(dedicated); len(keys) > 0 {
		return keys
	}
	values := s.probeSettings(ctx)
	savedURL := values[savedURLSetting]
	if savedURL == "" {
		savedURL = defaultURL
	}
	if !sameProbeOrigin(targetURL, savedURL) {
		return nil
	}
	if v := values[savedKeySetting]; v != "" {
		return SplitAPIKeys(v)
	}
	if v := values["model_api_key"]; v != "" {
		return SplitAPIKeys(v)
	}
	return SplitAPIKeys(s.defaults.ModelAPIKey)
}

// separateProbeKeys resolves the test credentials of a separate "reranker" or
// "organizer": the form's key wins; otherwise the stored key is reused only for
// the saved origin. Unlike probeKeys there is no fallback to the shared model
// key — the runtime never sends it to these services either.
func (s *Service) separateProbeKeys(ctx context.Context, dedicated, targetURL, service string) []string {
	if keys := SplitAPIKeys(dedicated); len(keys) > 0 {
		return keys
	}
	values := s.probeSettings(ctx)
	if saved := strings.TrimSpace(values[service+"_url"]); saved != "" && sameProbeOrigin(targetURL, saved) {
		return SplitAPIKeys(values[service+"_api_key"])
	}
	return nil
}

func runCheck(ctx context.Context, name, model string, probe func(context.Context) (string, error)) ModelCheck {
	return runCheckWith(ctx, probeHTTP, name, model, probe)
}

func runCheckWith(ctx context.Context, client *http.Client, name, model string, probe func(context.Context) (string, error)) ModelCheck {
	check := ModelCheck{Name: name, Model: model}
	if strings.TrimSpace(model) == "" {
		check.Detail = "model is not configured"
		return check
	}
	cctx, cancel := context.WithTimeout(withHTTPClient(testOperation(ctx), client), client.Timeout)
	defer cancel()
	started := time.Now()
	detail, err := probe(cctx)
	check.Ms = time.Since(started).Milliseconds()
	if err != nil {
		check.Detail = err.Error()
		return check
	}
	check.OK, check.Detail = true, detail
	return check
}

// TestSemanticModels probes the embedding model and, when enabled, the
// reranker — on the embedding endpoint and key, or on its own when separate.
func (s *Service) TestSemanticModels(ctx context.Context, rs domain.RetrievalSettings) []ModelCheck {
	if strings.TrimSpace(rs.EmbeddingURL) == "" {
		return []ModelCheck{{Name: "embedding", Model: rs.EmbeddingModel, Detail: "service URL is not configured"}}
	}
	if err := validateProbeURL(rs.EmbeddingURL); err != nil {
		return []ModelCheck{{Name: "embedding", Model: rs.EmbeddingModel, Detail: err.Error()}}
	}
	keys := s.probeKeys(ctx, rs.EmbeddingAPIKey, rs.EmbeddingURL, "embedding_api_key", "embedding_url", s.defaults.EmbeddingURL)
	ecfg := EmbeddingConfig{
		Provider:        rs.EmbeddingProvider,
		URL:             rs.EmbeddingURL,
		Model:           rs.EmbeddingModel,
		APIKeys:         keys,
		Dimensions:      rs.EmbeddingDimensions,
		InputType:       rs.EmbeddingInputType,
		DimensionsField: rs.EmbeddingDimensionsField,
		log:             s.calls,
	}
	checks := []ModelCheck{runCheck(ctx, "embedding", rs.EmbeddingModel, func(ctx context.Context) (string, error) {
		vector, err := embedQuery(ctx, ecfg, "where is the http request handler")
		if err != nil {
			return "", err
		}
		if len(vector) == 0 {
			return "", fmt.Errorf("model returned an empty embedding vector")
		}
		// Vectors land in a fixed-width pgvector column, so a dimension
		// mismatch is a broken config even though the API call succeeded.
		if rs.EmbeddingDimensions > 0 && len(vector) != rs.EmbeddingDimensions {
			return "", fmt.Errorf("model returned %d dimensions, configured %d", len(vector), rs.EmbeddingDimensions)
		}
		return fmt.Sprintf("%d dimensions", len(vector)), nil
	})}
	if rs.RerankerEnabled {
		rcfg := RerankConfig{Enabled: true, URL: rs.EmbeddingURL, Model: rs.RerankerModel, APIKeys: keys, log: s.calls}
		if rs.RerankerSeparate {
			url := strings.TrimSpace(rs.RerankerURL)
			if url == "" {
				return append(checks, ModelCheck{Name: "reranker", Model: rs.RerankerModel, Detail: "separate reranker service URL is not configured"})
			}
			if err := validateProbeURL(url); err != nil {
				return append(checks, ModelCheck{Name: "reranker", Model: rs.RerankerModel, Detail: err.Error()})
			}
			rcfg.URL, rcfg.APIKeys = url, s.separateProbeKeys(ctx, rs.RerankerAPIKey, url, "reranker")
		}
		checks = append(checks, runCheck(ctx, "reranker", rs.RerankerModel, func(ctx context.Context) (string, error) {
			scores, err := rerankDocuments(ctx, rcfg, "parse json request body", []string{
				"func decode(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }",
				"body { margin: 0; font-family: sans-serif; }",
			})
			if err != nil {
				return "", err
			}
			if len(scores) != 2 {
				return "", fmt.Errorf("expected 2 scores, got %d", len(scores))
			}
			return fmt.Sprintf("scores %.3f / %.3f", scores[0], scores[1]), nil
		}))
	}
	return checks
}

// TestLanguageModels sends one tiny chat completion to the enhancer model and
// the summary model (when the model or overrides differ), with the same thinking
// and OpenRouter provider options the live calls carry.
func (s *Service) TestLanguageModels(ctx context.Context, rs domain.RetrievalSettings) []ModelCheck {
	if strings.TrimSpace(rs.EnhancerURL) == "" {
		return []ModelCheck{{Name: "enhancer", Model: rs.EnhancerModel, Detail: "service URL is not configured"}}
	}
	if err := validateProbeURL(rs.EnhancerURL); err != nil {
		return []ModelCheck{{Name: "enhancer", Model: rs.EnhancerModel, Detail: err.Error()}}
	}
	cfg := s.languageProbeConfig(ctx, rs)
	chat := func(model string, reasoning Reasoning, overrides string) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) {
			url := ChatBaseURL(FormatOpenAI, cfg.URL)
			var response struct {
				Model   string `json:"model"`
				Choices []struct {
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
			}
			body := map[string]any{
				"model":      model,
				"messages":   []map[string]string{{"role": "user", "content": "Reply with the single word: ok"}},
				"stream":     false,
				"max_tokens": 16,
			}
			if err := cfg.postChatWithPolicy(ctx, purposeTest, url, body, &response, reasoning, overrides, false); err != nil {
				return "", err
			}
			if len(response.Choices) == 0 || strings.TrimSpace(response.Choices[0].Message.Content) == "" {
				return "", fmt.Errorf("model returned no content (is reasoning/thinking still on?)")
			}
			reply := truncateRunes(strings.TrimSpace(response.Choices[0].Message.Content), 40)
			return fmt.Sprintf("replied %q", reply), nil
		}
	}
	checks := []ModelCheck{runCheck(ctx, "enhancer", rs.EnhancerModel, chat(rs.EnhancerModel, cfg.Reasoning, rs.EnhancerOverrides))}
	summary := strings.TrimSpace(rs.SummaryModel)
	if summary == "" {
		summary = rs.EnhancerModel
	}
	if !strings.EqualFold(summary, "none") && (summary != rs.EnhancerModel || rs.SummaryOverrides != rs.EnhancerOverrides) {
		checks = append(checks, runCheck(ctx, "summary", summary, chat(summary, reasoningOff, rs.SummaryOverrides)))
	}
	return checks
}

func (s *Service) languageProbeConfig(ctx context.Context, rs domain.RetrievalSettings) EnhanceConfig {
	headroom := rs.EnhancerReasoningTokens
	if headroom < 0 || (headroom == 0 && strings.TrimSpace(rs.EnhancerReasoningEffort) == "") {
		headroom = reasoningHeadroom
	}
	return EnhanceConfig{
		URL:            rs.EnhancerURL,
		Model:          rs.EnhancerModel,
		APIKeys:        s.probeKeys(ctx, rs.EnhancerAPIKey, rs.EnhancerURL, "enhancer_api_key", "enhancer_url", s.defaults.EnhancerURL),
		QueryOverrides: rs.QueryOverrides,
		Providers:      ParseProviderList(strings.Join(rs.EnhancerProviders, ",")),
		Reasoning:      Reasoning{Effort: strings.TrimSpace(rs.EnhancerReasoningEffort), Headroom: headroom},
		log:            s.calls,
	}
}

// Sample inputs of the search-helper probes. The query is in a spaceless
// script because only such queries are expanded.
const (
	sampleQuery  = "登录失败次数过多时在哪里限制重试？"
	samplePrompt = "登录接口有时候很慢，帮我看看怎么优化"
	sampleReadme = "### 1 — README.md\n# Payment gateway\nReceives card payments over HTTP, validates them and forwards them to the acquiring bank. Run `make dev` to start it with a local Postgres.\n\n"
)

// TestQueryHelpers runs the two search-time helper calls with their real
// prompts and token limits: a one-word ping cannot reveal an answer truncated
// by thinking, which is how these calls usually fail.
func (s *Service) TestQueryHelpers(ctx context.Context, rs domain.RetrievalSettings) []ModelCheck {
	if strings.TrimSpace(rs.EnhancerURL) == "" || validateProbeURL(rs.EnhancerURL) != nil {
		return nil // TestLanguageModels already reports the URL.
	}
	cfg := s.languageProbeConfig(ctx, rs)
	return runChecks(expansionCheck(ctx, cfg, sampleQuery), decomposeCheck(ctx, cfg, sampleQuery))
}

func runChecks(checks ...func() ModelCheck) []ModelCheck {
	out := make([]ModelCheck, len(checks))
	var wg sync.WaitGroup
	for i, check := range checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = check()
		}()
	}
	wg.Wait()
	return out
}

// outputCheck is runCheck for probes that also return the model's answer.
func outputCheck(ctx context.Context, name, model string, probe func(context.Context) (detail, output string, err error)) func() ModelCheck {
	return func() ModelCheck {
		output := ""
		check := runCheck(ctx, name, model, func(ctx context.Context) (string, error) {
			detail, out, err := probe(ctx)
			output = out
			return detail, err
		})
		check.Output = output
		return check
	}
}

func finishError(finish string) error {
	if finishedCleanly(finish) {
		return nil
	}
	return fmt.Errorf("the answer is incomplete (finish_reason %s): raise max_tokens or reduce thinking in the parameter overrides", finish)
}

func expansionCheck(ctx context.Context, cfg EnhanceConfig, query string) func() ModelCheck {
	return outputCheck(ctx, "expansion", cfg.Model, func(ctx context.Context) (string, string, error) {
		started := time.Now()
		expansion, finish, _, err := callExpansion(ctx, cfg, query, false)
		if err != nil {
			return "", "", err
		}
		output := strings.TrimSpace(strings.Join(expansion.Terms, " ") + "\n" + expansion.RerankQuery)
		if err := finishError(finish); err != nil {
			return "", output, err
		}
		if len(expansion.Terms) == 0 || expansion.RerankQuery == "" {
			return "", output, fmt.Errorf("the model did not return the expected JSON with terms and an English restatement")
		}
		detail := fmt.Sprintf("%d terms and a restatement", len(expansion.Terms))
		if time.Since(started) > searchBudget {
			detail += fmt.Sprintf("; slower than the %s search budget, so searches would rarely use it", searchBudget)
		}
		return detail, output, nil
	})
}

func decomposeCheck(ctx context.Context, cfg EnhanceConfig, query string) func() ModelCheck {
	return outputCheck(ctx, "decompose", cfg.Model, func(ctx context.Context) (string, string, error) {
		started := time.Now()
		subs, finish, err := callDecompose(ctx, cfg, query, false)
		if err != nil {
			return "", "", err
		}
		output := strings.Join(subs, "\n")
		if err := finishError(finish); err != nil {
			return "", output, err
		}
		if len(subs) == 0 {
			return "", output, fmt.Errorf("the model returned no sub-queries")
		}
		detail := fmt.Sprintf("%d sub-queries", len(subs))
		if time.Since(started) > searchBudget {
			detail += fmt.Sprintf("; slower than the %s search budget, so searches would rarely use it", searchBudget)
		}
		return detail, output, nil
	})
}

// SampleModels exercises the named model paths ("embedding", "reranker",
// "enhancer", "expansion", "decompose", "summary", "organizer") on realistic inputs and
// returns what the models answered. ctx must carry WithTrialSettings, and rs
// must describe the same settings; empty query and prompt use the samples.
func (s *Service) SampleModels(ctx context.Context, rs domain.RetrievalSettings, names []string, query, prompt string) []ModelCheck {
	if query == "" {
		query = sampleQuery
	}
	if prompt == "" {
		prompt = samplePrompt
	}
	cfg := s.enhanceConfig(ctx)
	var checks []func() ModelCheck
	if slices.Contains(names, "enhancer") {
		checks = append(checks, outputCheck(ctx, "enhancer", cfg.Model, func(ctx context.Context) (string, string, error) {
			out, err := s.enhancePrompt(ctx, cfg, domain.Snapshot{}, prompt, nil)
			if err == nil {
				err = finishError(out.finish)
			}
			return "rewrote the sample prompt (without codebase context)", out.text, err
		}))
	}
	if slices.Contains(names, "expansion") {
		checks = append(checks, expansionCheck(ctx, cfg, query))
	}
	if slices.Contains(names, "decompose") {
		checks = append(checks, decomposeCheck(ctx, cfg, query))
	}
	if slices.Contains(names, "summary") && cfg.summariesEnabled() {
		checks = append(checks, outputCheck(ctx, "summary", cfg.summaryModel(), func(ctx context.Context) (string, string, error) {
			parsed, finish, err := callSummaries(ctx, cfg, sampleReadme, 1, false)
			if err != nil {
				return "", "", err
			}
			if err := finishError(finish); err != nil {
				return "", parsed[0], err
			}
			if parsed[0] == "" {
				return "", "", fmt.Errorf("the model did not return a summary in the expected format")
			}
			return "summarized the sample file", parsed[0], nil
		}))
	}
	out := runChecks(checks...)
	wantEmbedding, wantReranker := slices.Contains(names, "embedding"), slices.Contains(names, "reranker")
	if wantEmbedding || wantReranker {
		for _, c := range s.TestSemanticModels(ctx, rs) {
			if c.Name == "embedding" && wantEmbedding || c.Name == "reranker" && wantReranker {
				out = append(out, c)
			}
		}
	}
	if slices.Contains(names, "organizer") && rs.OrganizerEnabled {
		out = append(out, s.TestOrganizer(ctx, rs)...)
	}
	return out
}

func truncateRunes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

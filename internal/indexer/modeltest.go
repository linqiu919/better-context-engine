package indexer

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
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
}

const modelTestTTL = 20 * time.Second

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

// probeKeys resolves credentials for a connectivity test. An explicit key in
// the form always wins; stored/env credentials are only reused when the tested
// URL matches the currently saved endpoint's origin, preventing an unsaved URL
// from receiving the server's MODEL_API_KEY.
func (s *Service) probeKeys(ctx context.Context, dedicated, targetURL, savedKeySetting, savedURLSetting, defaultURL string) []string {
	if keys := splitAPIKeys(dedicated); len(keys) > 0 {
		return keys
	}
	values, _ := s.store.GetSettings(ctx)
	savedURL := values[savedURLSetting]
	if savedURL == "" {
		savedURL = defaultURL
	}
	if !sameProbeOrigin(targetURL, savedURL) {
		return nil
	}
	if v := values[savedKeySetting]; v != "" {
		return splitAPIKeys(v)
	}
	if v := values["model_api_key"]; v != "" {
		return splitAPIKeys(v)
	}
	return splitAPIKeys(s.defaults.ModelAPIKey)
}

// rerankProbeKeys resolves a separate reranker's test credentials: the form's
// key wins; otherwise the stored reranker key is reused only for the saved
// reranker origin. Unlike probeKeys there is no fallback to the shared model
// key — the runtime never sends it to a separate reranker either.
func (s *Service) rerankProbeKeys(ctx context.Context, dedicated, targetURL string) []string {
	if keys := splitAPIKeys(dedicated); len(keys) > 0 {
		return keys
	}
	values, _ := s.store.GetSettings(ctx)
	if saved := strings.TrimSpace(values["reranker_url"]); saved != "" && sameProbeOrigin(targetURL, saved) {
		return splitAPIKeys(values["reranker_api_key"])
	}
	return nil
}

func runCheck(ctx context.Context, name, model string, probe func(context.Context) (string, error)) ModelCheck {
	check := ModelCheck{Name: name, Model: model}
	if strings.TrimSpace(model) == "" {
		check.Detail = "model is not configured"
		return check
	}
	cctx, cancel := context.WithTimeout(withHTTPClient(ctx, probeHTTP), modelTestTTL)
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
		rcfg := RerankConfig{Enabled: true, URL: rs.EmbeddingURL, Model: rs.RerankerModel, APIKeys: keys}
		if rs.RerankerSeparate {
			url := strings.TrimSpace(rs.RerankerURL)
			if url == "" {
				return append(checks, ModelCheck{Name: "reranker", Model: rs.RerankerModel, Detail: "separate reranker service URL is not configured"})
			}
			if err := validateProbeURL(url); err != nil {
				return append(checks, ModelCheck{Name: "reranker", Model: rs.RerankerModel, Detail: err.Error()})
			}
			rcfg.URL, rcfg.APIKeys = url, s.rerankProbeKeys(ctx, rs.RerankerAPIKey, url)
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
	headroom := rs.EnhancerReasoningTokens
	if headroom < 0 || (headroom == 0 && strings.TrimSpace(rs.EnhancerReasoningEffort) == "") {
		headroom = reasoningHeadroom
	}
	cfg := EnhanceConfig{
		URL:       rs.EnhancerURL,
		Model:     rs.EnhancerModel,
		APIKeys:   s.probeKeys(ctx, rs.EnhancerAPIKey, rs.EnhancerURL, "enhancer_api_key", "enhancer_url", s.defaults.EnhancerURL),
		Providers: ParseProviderList(strings.Join(rs.EnhancerProviders, ",")),
		Reasoning: Reasoning{Effort: strings.TrimSpace(rs.EnhancerReasoningEffort), Headroom: headroom},
	}
	chat := func(model string, reasoning Reasoning, overrides string) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) {
			url := strings.TrimSuffix(cfg.URL, "/")
			if !strings.HasSuffix(url, "/v1") {
				url += "/v1"
			}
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
			probe := cfg
			probe.Overrides = overrides
			if err := probe.postChatWithPolicy(ctx, url, body, &response, reasoning, false); err != nil {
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

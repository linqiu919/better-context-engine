package indexer

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

func TestChatOverrides(t *testing.T) {
	for _, raw := range []string{"{", "[]", "null", "1", `{"model":"other"}`, `{"messages":[]}`, `{"stream":true}`} {
		if _, err := ParseChatOverrides(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{" ", "{}"} {
		p, err := ParseChatOverrides(raw)
		body := map[string]any{"enable_thinking": false, "max_tokens": 16}
		p.apply(body)
		if err != nil || len(body) != 2 || body["max_tokens"] != 16 {
			t.Fatalf("defaults changed: %v %v", body, err)
		}
	}
}

func TestIndependentTokenOverrides(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"max_completion_tokens":256}`, `{"max_completion_tokens":256,"max_tokens":16}`},
		{`{"max_completion_tokens":256,"max_tokens":32}`, `{"max_completion_tokens":256,"max_tokens":32}`},
		{`{"reasoning_effort":"none","max_completion_tokens":256,"max_tokens":null}`, `{"max_completion_tokens":256,"reasoning_effort":"none"}`},
	} {
		p, err := ParseChatOverrides(tc.raw)
		if err != nil {
			t.Errorf("%s: %v", tc.raw, err)
			continue
		}
		body := map[string]any{"max_tokens": 16}
		p.apply(body)
		got, err := json.Marshal(body)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: got %s, want %s (err %v)", tc.raw, got, tc.want, err)
		}
	}
}

func TestChatOverrideRoles(t *testing.T) {
	requests := make(chan map[string]any, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.Write([]byte(`{"choices":[{"message":{"content":"1. Project configuration"}}]}`))
	}))
	defer srv.Close()
	s := &Service{settingsExp: time.Now().Add(time.Minute), settingsCache: map[string]string{
		"enhancer_model": "shared", "summary_model": "shared", "enhancer_url": srv.URL, "summary_budget": "1",
		"enhancer_overrides": `{"reasoning_effort":"none","max_completion_tokens":256,"max_tokens":null,"temperature":0}`,
		"summary_overrides":  `{"enable_thinking":false,"max_tokens":42,"provider":null,"extra":{"nested":true}}`,
	}}
	cfg := s.enhanceConfig(t.Context())
	if err := cfg.postEnhance(t.Context(), cfg.URL+"/openrouter", map[string]any{"model": cfg.Model, "max_tokens": 16}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	got := <-requests
	if _, present := got["max_tokens"]; present || got["reasoning_effort"] != "none" || got["max_completion_tokens"] != float64(256) || got["temperature"] != float64(0) || got["reasoning"] != nil || got["enable_thinking"] != nil {
		t.Fatalf("enhancer: %v", got)
	}
	cfg.URL += "/openrouter"
	summaries := s.summarizeChunks(t.Context(), cfg, []domain.Chunk{{ID: "1", BlobName: "blob"}}, []string{"# Project"}, map[string]string{"blob": "README.md"})
	if summaries["1"] == "" {
		t.Fatal("missing summary")
	}
	got = <-requests
	nested, _ := got["extra"].(map[string]any)
	if got["model"] != "shared" || got["enable_thinking"] != false || got["max_tokens"] != float64(42) || nested["nested"] != true || got["reasoning_effort"] != nil || got["provider"] != nil {
		t.Fatalf("summary: %v", got)
	}
}

func TestExplicitThinkingOverridePreventsRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "reasoning is mandatory", 400)
	}))
	defer srv.Close()
	cfg := EnhanceConfig{EnhancerOverrides: `{"reasoning_effort":"none"}`}
	const model = "explicit-thinking-test"
	defer mandatoryReasoning.Delete(model)
	err := cfg.postEnhance(t.Context(), srv.URL+"/openrouter", map[string]any{"model": model}, &struct{}{})
	if _, learned := mandatoryReasoning.Load(model); learned || err == nil {
		t.Fatalf("unexpected fallback: learned=%v err=%v", learned, err)
	}
}

type overrideProbeTransport struct{ limits []float64 }

func (p *overrideProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var body struct {
		Limit float64 `json:"max_tokens"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return nil, err
	}
	p.limits = append(p.limits, body.Limit)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
}

func TestOverrideProbeSameModel(t *testing.T) {
	transport := &overrideProbeTransport{}
	old := probeHTTP
	probeHTTP = &http.Client{Transport: transport}
	defer func() { probeHTTP = old }()
	s := &Service{}
	checks := s.TestLanguageModels(t.Context(), domain.RetrievalSettings{EnhancerURL: "https://provider.example", EnhancerAPIKey: "test", EnhancerModel: "shared", SummaryModel: "shared", EnhancerOverrides: `{"max_tokens":12}`, SummaryOverrides: `{"max_tokens":24}`})
	if len(checks) != 2 || !checks[0].OK || !checks[1].OK || len(transport.limits) != 2 || transport.limits[0] != 12 || transport.limits[1] != 24 {
		t.Fatalf("checks=%v limits=%v", checks, transport.limits)
	}
}

func TestOverrideByteLimit(t *testing.T) {
	raw := `{"x":"` + strings.Repeat("界", 1362) + `aa"}`
	if len(raw) != 4096 {
		t.Fatal(len(raw))
	}
	if _, err := ParseChatOverrides(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseChatOverrides(raw + " "); err == nil {
		t.Fatal("accepted 4097 bytes")
	}
}

func TestRetrievalIgnoresChatOverrides(t *testing.T) {
	requests := make(chan map[string]any, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()
	s := &Service{settingsExp: time.Now().Add(time.Minute), settingsCache: map[string]string{
		"enhancer_model": "shared", "enhancer_url": srv.URL,
		"enhancer_overrides": `{"reasoning_effort":"medium","max_tokens":700,"temperature":1}`,
		"summary_overrides":  `{"enable_thinking":true,"max_tokens":42}`,
	}}
	<-s.startTermExpand(t.Context(), "查找缓存")
	<-s.startDecompose(t.Context(), "查找缓存")
	for _, limit := range []float64{256, 300} {
		select {
		case body := <-requests:
			if body["max_tokens"] != limit || body["enable_thinking"] != false || body["reasoning_effort"] != nil || body["temperature"] != nil {
				t.Errorf("want retrieval budget %v with thinking off, got %v", limit, body)
			}
		default:
			t.Fatal("missing retrieval request")
		}
	}
}

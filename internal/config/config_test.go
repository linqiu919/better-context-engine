package config

import "testing"

func TestLoadRerankerConnection(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("RERANKER_URL", " http://rerank.example/v1 ")
	t.Setenv("RERANKER_API_KEY", "dedicated-key")
	cfg := Load()
	if cfg.RerankerURL != "http://rerank.example/v1" || cfg.RerankerAPIKey != "dedicated-key" {
		t.Fatal("independent reranker environment configuration was not loaded")
	}
	t.Setenv("RERANKER_URL", "")
	t.Setenv("RERANKER_API_KEY", "")
	cfg = Load()
	if cfg.RerankerURL != "" || cfg.RerankerAPIKey != "" {
		t.Fatal("unset reranker connection must preserve legacy embedding fallback")
	}
}

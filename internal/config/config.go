package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr          string
	DatabaseURL   string
	EncryptionKey string
	// EncryptModelKeys stores the console's model API keys encrypted. Turn it on
	// only when no rollback to v0.5.2 or older is planned: those read plaintext.
	EncryptModelKeys bool
	// In-process cache budgets in MB; 0 = the storage backend's default.
	TFCacheMB              int
	BlobCacheMB            int
	CookieSecure           bool
	SessionTTL             time.Duration
	BootstrapAdminUsername string
	BootstrapAdminPassword string
	DemoData               bool
	EmbeddingProvider      string
	EmbeddingURL           string
	EmbeddingModel         string
	EmbeddingDimensions    int
	RerankerModel          string
	RerankerTopK           int
	EnhancerURL            string
	EnhancerModel          string
	ExpansionConcurrency   int
	SummaryModel           string
	ModelAPIKey            string
	RedisDB                int
	RedisAddr              string
	RedisPassword          string
	// TrustedProxies is a comma-separated list of proxy IPs/CIDRs whose
	// X-Forwarded-For header is trusted when resolving client IPs; the
	// keyword "cloudflare" expands to Cloudflare's edge ranges. Set to
	// "none" to ignore forwarded headers completely.
	TrustedProxies string
	// RetiredEnv names variables of earlier versions that are still set but no
	// longer read; the console tells administrators what replaced them.
	RetiredEnv []string
	// PublicURL is the externally reachable base URL (scheme+host), used to
	// build the OAuth redirect URI and to bind passkeys.
	PublicURL string
	// The self-service signup switch lives in the admin console's system
	// settings (default: open); SMTP below must be configured for the
	// verification mail to go out.
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
	// Turnstile protects login/registration; empty secret disables the check.
	TurnstileSiteKey   string
	TurnstileSecretKey string
	// Remote Git sync policy for cloud projects (experimental). Defaults stay
	// locked down for multi-tenant public deployments: HTTPS only, private IPs
	// blocked, admin-only unless BCE_GIT_ALLOWED_HOSTS is configured. Internal
	// self-hosted deployments can opt into HTTP and private/IP remotes via env.
	GitAllowedHosts      string
	GitAllowPrivateHosts bool
	GitAllowHTTP         bool
	GitMaxRepoMB         int
	GitSyncTimeout       time.Duration
}

// dotEnvPath returns the first .env that exists among: the working
// directory, the executable's directory, and its parent (covers a binary in
// bin/ started from inside bin/ with .env at the project root).
func dotEnvPath() string {
	candidates := []string{".env"}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, ".env"), filepath.Join(dir, "..", ".env"))
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// loadDotEnv injects variables from the nearest .env file into the process
// environment before Load reads it. Keys already present in the real
// environment always win, so exported overrides and container deployments
// (compose passes env directly) behave exactly as before.
func loadDotEnv() {
	path := dotEnvPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		value = strings.TrimSpace(value)
		// Strip one layer of matching quotes; values may legitimately
		// contain '#', so trailing comments are deliberately not parsed.
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			os.Setenv(key, value)
		}
	}
}

func retiredEnv() (set []string) {
	for _, name := range []string{"LINUXDO_CLIENT_ID", "ACE_TOKEN"} {
		if os.Getenv(name) != "" {
			set = append(set, name)
		}
	}
	return set
}

func Load() Config {
	loadDotEnv()
	return Config{
		// 连接串/密钥/地址类沿用 BCE_ 前缀：这些通用名（DATABASE_URL 等）
		// 常被托管平台自动注入，真实环境变量优先于 .env，撞名会静默覆盖配置。
		Addr:                   env("BCE_ADDR", ":18181"),
		DatabaseURL:            os.Getenv("BCE_DATABASE_URL"),
		EncryptionKey:          os.Getenv("BCE_ENCRYPTION_KEY"),
		EncryptModelKeys:       envBool("BCE_ENCRYPT_MODEL_KEYS", false),
		TFCacheMB:              envInt("BCE_TF_CACHE_MB", 0),
		BlobCacheMB:            envInt("BCE_BLOB_CACHE_MB", 0),
		CookieSecure:           envBool("COOKIE_SECURE", false),
		SessionTTL:             envDuration("SESSION_TTL", 24*time.Hour),
		BootstrapAdminUsername: env("BOOTSTRAP_ADMIN_USERNAME", "admin"),
		BootstrapAdminPassword: os.Getenv("BOOTSTRAP_ADMIN_PASSWORD"),
		DemoData:               envBool("DEMO_DATA", false),
		// Defaults target SiliconFlow (OpenAI-compatible cloud platform);
		// set MODEL_API_KEY or the three paths degrade to lexical-only.
		// Override the URLs/models via env to run fully local (ollama/vLLM).
		EmbeddingProvider:   env("EMBEDDING_PROVIDER", "openai-compatible"),
		EmbeddingURL:        env("EMBEDDING_URL", "https://api.siliconflow.cn/v1"),
		EmbeddingModel:      env("EMBEDDING_MODEL", "Qwen/Qwen3-Embedding-8B"),
		EmbeddingDimensions: envInt("EMBEDDING_DIMENSIONS", 0), // 0 = model default width
		// The reranker shares the embedding provider/URL/key; only the model
		// name (and top-K) is its own.
		RerankerModel:        env("RERANKER_MODEL", "Qwen/Qwen3-Reranker-8B"),
		RerankerTopK:         envInt("RERANKER_TOP_K", 24),
		EnhancerURL:          env("ENHANCER_URL", "https://api.siliconflow.cn/v1"),
		ExpansionConcurrency: envInt("BCE_EXPANSION_CONCURRENCY", 0),
		EnhancerModel:        env("ENHANCER_MODEL", "Qwen/Qwen3.5-9B"),
		SummaryModel:         env("SUMMARY_MODEL", "Qwen/Qwen3-8B"),
		// Shared Bearer token for cloud model platforms (SiliconFlow etc.);
		// empty for local-only deployments.
		ModelAPIKey: os.Getenv("MODEL_API_KEY"),
		// Optional Redis for cross-instance rate-limit counters and caches;
		// empty keeps every counter in-process (single-binary default).
		RedisDB:        redisDB(),
		RedisAddr:      os.Getenv("BCE_REDIS_ADDR"),
		RedisPassword:  os.Getenv("BCE_REDIS_PASSWORD"),
		TrustedProxies: env("BCE_TRUSTED_PROXIES", "127.0.0.1/32,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,cloudflare"),
		// Self-registration (email verification codes) and third-party login;
		// every entry point stays hidden until its variables are configured.
		PublicURL:            strings.TrimRight(os.Getenv("BCE_PUBLIC_URL"), "/"),
		SMTPHost:             env("SMTP_HOST", "smtp.gmail.com"),
		SMTPPort:             envInt("SMTP_PORT", 587),
		SMTPUsername:         os.Getenv("SMTP_USERNAME"),
		SMTPPassword:         os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:             env("SMTP_FROM", os.Getenv("SMTP_USERNAME")),
		TurnstileSiteKey:     os.Getenv("TURNSTILE_SITE_KEY"),
		TurnstileSecretKey:   os.Getenv("TURNSTILE_SECRET_KEY"),
		RetiredEnv:           retiredEnv(),
		GitAllowedHosts:      os.Getenv("BCE_GIT_ALLOWED_HOSTS"),
		GitAllowPrivateHosts: envBool("BCE_GIT_ALLOW_PRIVATE_HOSTS", false),
		GitAllowHTTP:         envBool("BCE_GIT_ALLOW_HTTP", false),
		GitMaxRepoMB:         envInt("BCE_GIT_MAX_REPO_MB", 200),
		GitSyncTimeout:       envDuration("BCE_GIT_SYNC_TIMEOUT", 3*time.Minute),
	}
}

// An invalid selector must not silently put shared counters in database zero.
func redisDB() int {
	if os.Getenv("BCE_REDIS_DB") == "" {
		return 0
	}
	return envInt("BCE_REDIS_DB", -1)
}

func envInt(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return parsed
}

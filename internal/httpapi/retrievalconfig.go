package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// The retrieval configuration as one set of named fields. The console form and
// the MCP configuration tools read, validate, save and record changes here.

// Who may put a field into effect.
const (
	levelDirect    = "direct"    // an agent, once the affected models pass their test
	levelEvaluated = "evaluated" // an agent, with a tuning run that shows no regression
	levelConfirm   = "confirm"   // only an administrator in the console
)

type configField struct {
	name  string
	group string // language, ranking or endpoints
	level string
	// checks names the model paths (indexer.SampleModels) the field affects.
	checks []string
	// search marks fields that change what a search over indexed code returns.
	search bool
	about  string
}

var allModelChecks = []string{"embedding", "reranker", "enhancer", "expansion", "decompose", "summary", "organizer"}

var configFields = []configField{
	{"enhancer_model", "language", levelDirect, []string{"enhancer", "expansion", "decompose"}, true, "Chat model for prompt enhancement, query expansion and question splitting."},
	{"enhancer_overrides", "language", levelDirect, []string{"enhancer"}, false, "JSON object merged into prompt-enhancement requests, e.g. {\"max_tokens\":2048}. null removes a built-in parameter; model, messages and stream are not allowed. \"\" clears it."},
	{"query_overrides", "language", levelDirect, []string{"expansion", "decompose"}, true, "Same, for query expansion and question splitting. Use it when a provider names its thinking switch differently or truncates the short answers."},
	{"enhancer_reasoning_effort", "language", levelDirect, []string{"enhancer"}, false, "Thinking effort of prompt enhancement: minimal, low, medium, high, or \"\" for automatic."},
	{"enhancer_reasoning_tokens", "language", levelDirect, []string{"enhancer"}, false, "Extra output tokens reserved for thinking, 0-8192."},
	{"enhancer_providers", "language", levelDirect, []string{"enhancer", "expansion", "decompose", "summary"}, true, "OpenRouter provider slugs tried first, in order; ignored by other services. [] clears it."},
	{"summary_model", "language", levelDirect, []string{"summary"}, false, "Chat model for file summaries at indexing time; \"none\" turns them off. Only affects newly indexed files."},
	{"summary_overrides", "language", levelDirect, []string{"summary"}, false, "Same as enhancer_overrides, for file summaries."},
	{"summary_budget", "language", levelDirect, nil, false, "Model-written file summaries per indexing round, 0-500."},
	{"organizer_model", "language", levelDirect, []string{"organizer"}, false, "Chat model that organizes project memories and splits documents into development rules. \"\" uses enhancer_model."},
	{"organizer_effort", "language", levelDirect, []string{"organizer"}, false, "How much that model thinks: \"\" for its own choice, off, low, medium, high or xhigh. An effort it does not take is replaced by the nearest one."},
	{"organizer_output_tokens", "language", levelDirect, nil, false, "Longest answer of that model without its thinking, 1000-16000 tokens."},
	{"organizer_daily_limit", "language", levelDirect, nil, false, "How often a user may have memories organized per day, 1-100."},

	{"reranker_enabled", "ranking", levelEvaluated, []string{"reranker"}, true, "Whether candidates are reranked by a model."},
	{"reranker_model", "ranking", levelEvaluated, []string{"reranker"}, true, "Rerank model name."},
	{"reranker_top_k", "ranking", levelEvaluated, nil, true, "Candidates sent to the reranker, 1-200."},
	{"rrf_weights", "ranking", levelEvaluated, nil, true, "Fusion weights {\"lexical\":1,\"structural\":1,\"semantic\":1}: non-negative, at least one positive."},
	{"vector_coarse_mode", "ranking", levelEvaluated, nil, true, "1-bit vector preselection: on or off."},
	{"vector_coarse_n", "ranking", levelEvaluated, nil, true, fmt.Sprintf("Chunks that get an exact vector score after preselection, %d-%d.", indexer.MinVectorCoarseN, indexer.MaxVectorCoarseN)},
	{"query_expansion", "ranking", levelEvaluated, nil, true, "Whether queries in Chinese and similar scripts get English search terms and a restatement from the chat model."},
	{"query_decompose", "ranking", levelEvaluated, nil, true, "Whether the chat model splits broad questions into sub-queries."},

	{"embedding_provider", "endpoints", levelConfirm, []string{"embedding"}, true, "Label of the embedding service."},
	{"embedding_url", "endpoints", levelConfirm, []string{"embedding", "reranker"}, true, "Embedding service URL, also used by the reranker unless reranker_separate is on."},
	{"embedding_model", "endpoints", levelConfirm, []string{"embedding"}, true, "Embedding model. Changing it re-embeds every project."},
	{"embedding_dimensions", "endpoints", levelConfirm, []string{"embedding"}, true, "Vector width, 0 for the model default or 128-8192. Changing it re-embeds every project."},
	{"embedding_input_type", "endpoints", levelConfirm, []string{"embedding"}, true, "Whether requests carry input_type (query or document)."},
	{"embedding_dimensions_field", "endpoints", levelConfirm, []string{"embedding"}, true, "Request field for the width: dimensions or output_dimension."},
	{"reranker_separate", "endpoints", levelConfirm, []string{"reranker"}, true, "Whether the reranker uses its own service."},
	{"reranker_url", "endpoints", levelConfirm, []string{"reranker"}, true, "Rerank service URL when reranker_separate is on."},
	{"enhancer_provider", "endpoints", levelConfirm, []string{"enhancer"}, true, "Label of the chat service."},
	{"enhancer_url", "endpoints", levelConfirm, []string{"enhancer", "expansion", "decompose", "summary"}, true, "Chat service URL."},
	{"organizer_enabled", "endpoints", levelConfirm, []string{"organizer"}, false, "Whether a model may organize project memories."},
	{"organizer_separate", "endpoints", levelConfirm, []string{"organizer"}, false, "Whether the organizing model uses its own service instead of the chat service."},
	{"organizer_format", "endpoints", levelConfirm, []string{"organizer"}, false, "Interface of that service: openai, claude or gemini."},
	{"organizer_url", "endpoints", levelConfirm, []string{"organizer"}, false, "Organizing service URL when organizer_separate is on."},
}

var configKeyFields = []string{"embedding_api_key", "reranker_api_key", "enhancer_api_key", "organizer_api_key"}

func configFieldByName(name string) (configField, bool) {
	i := slices.IndexFunc(configFields, func(f configField) bool { return f.name == name })
	if i < 0 {
		return configField{}, false
	}
	return configFields[i], true
}

// configError is a refused configuration change: the message is for the
// caller, status for the console response.
type configError struct {
	status  int
	message string
	checks  []indexer.ModelCheck
}

func (e *configError) Error() string { return e.message }

func badConfig(format string, args ...any) error {
	return &configError{status: http.StatusBadRequest, message: fmt.Sprintf(format, args...)}
}

func conflictConfig(format string, args ...any) error {
	return &configError{status: http.StatusConflict, message: fmt.Sprintf(format, args...)}
}

func writeConfigError(w http.ResponseWriter, err error) {
	var ce *configError
	if !errors.As(err, &ce) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	body := map[string]any{"error": ce.message, "code": statusErrCode(ce.status)}
	if ce.checks != nil {
		body["checks"] = ce.checks
	}
	writeJSON(w, ce.status, body)
}

// configState is one consistent read of the retrieval settings.
type configState struct {
	raw      map[string]string // every stored setting, keys included
	settings domain.RetrievalSettings
	values   map[string]string // effective values, never keys
}

func (s *Server) configState(ctx context.Context) (configState, error) {
	raw, err := s.store.GetSettings(ctx)
	if err != nil {
		return configState{}, err
	}
	return s.configStateOf(raw), nil
}

func (s *Server) configStateOf(raw map[string]string) configState {
	settings := s.retrievalSettingsFrom(raw)
	return configState{raw: raw, settings: settings, values: retrievalValues(settings)}
}

// with returns the state after writing next on top of the stored settings.
func (s *Server) configStateWith(st configState, next map[string]string) configState {
	raw := maps.Clone(st.raw)
	if raw == nil {
		raw = map[string]string{}
	}
	maps.Copy(raw, next)
	return s.configStateOf(raw)
}

// version identifies the effective configuration without its keys.
func (st configState) version() string {
	data, _ := json.Marshal(st.values) // map keys are sorted
	sum := sha256.Sum256(data)
	return "cfg_" + hex.EncodeToString(sum[:5])
}

// versioned is the settings as the console form loads them.
func (st configState) versioned() domain.RetrievalSettings {
	rs := st.settings
	rs.Version = st.version()
	return rs
}

// expected is the compare half of a save: every retrieval setting as read.
func (st configState) expected() map[string]string {
	out := map[string]string{}
	for _, f := range configFields {
		out[f.name] = st.raw[f.name]
	}
	for _, k := range configKeyFields {
		out[k] = st.raw[k]
	}
	return out
}

func configDiff(from, to map[string]string) map[string]domain.ConfigChange {
	out := map[string]domain.ConfigChange{}
	for _, f := range configFields {
		if from[f.name] != to[f.name] {
			out[f.name] = domain.ConfigChange{From: from[f.name], To: to[f.name]}
		}
	}
	return out
}

// changesLevel reports the strictest level among the changed fields.
func changesLevel(changes map[string]domain.ConfigChange) string {
	level := levelDirect
	for name := range changes {
		switch f, _ := configFieldByName(name); f.level {
		case levelConfirm:
			return levelConfirm
		case levelEvaluated:
			level = levelEvaluated
		}
	}
	return level
}

// modelChecks lists the model paths to test for the change, in a fixed order.
// Organizing goes along with the language model unless it has a service, or for
// its model a name, of its own.
func (p proposal) modelChecks() []string {
	after := p.to.settings
	shared := after.OrganizerEnabled && !after.OrganizerSeparate
	sameModel := shared && (after.OrganizerModel == "" || after.OrganizerModel == after.EnhancerModel)
	wanted := map[string]bool{}
	for name := range p.changes {
		f, _ := configFieldByName(name)
		for _, c := range f.checks {
			wanted[c] = true
		}
		switch name {
		case "enhancer_url", "enhancer_providers":
			wanted["organizer"] = wanted["organizer"] || shared
		case "enhancer_model", "enhancer_overrides":
			wanted["organizer"] = wanted["organizer"] || sameModel
		}
	}
	out := []string{}
	for _, c := range allModelChecks {
		if wanted[c] {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) retrievalSettingsFrom(values map[string]string) domain.RetrievalSettings {
	get := func(key, def string) string {
		if v := values[key]; v != "" {
			return v
		}
		return def
	}
	getInt := func(key string, def int) int {
		v, _ := strconv.Atoi(values[key])
		if v > 0 {
			return v
		}
		return def
	}
	getBool := func(key string, def bool) bool {
		if values[key] == "" {
			return def
		}
		v, _ := strconv.ParseBool(values[key])
		return v
	}
	return domain.RetrievalSettings{
		RRFWeights:               indexer.RRFWeightsValue(values["rrf_weights"]),
		EmbeddingProvider:        get("embedding_provider", s.config.EmbeddingProvider),
		EmbeddingURL:             get("embedding_url", s.config.EmbeddingURL),
		EmbeddingModel:           get("embedding_model", s.config.EmbeddingModel),
		EmbeddingDimensions:      embeddingDimensionsValue(values["embedding_dimensions"], s.config.EmbeddingDimensions),
		EmbeddingInputType:       getBool("embedding_input_type", false),
		EmbeddingDimensionsField: indexer.NormalizeEmbeddingDimensionsField(values["embedding_dimensions_field"]),
		VectorCoarseMode:         indexer.NormalizeVectorCoarseMode(values["vector_coarse_mode"]),
		VectorCoarseN:            indexer.VectorCoarseNValue(values["vector_coarse_n"]),
		QueryExpansion:           getBool("query_expansion", true),
		QueryDecompose:           getBool("query_decompose", true),
		RerankerEnabled:          getBool("reranker_enabled", true),
		RerankerModel:            get("reranker_model", s.config.RerankerModel),
		RerankerTopK:             getInt("reranker_top_k", s.config.RerankerTopK),
		RerankerSeparate:         getBool("reranker_separate", false),
		RerankerURL:              strings.TrimSpace(values["reranker_url"]),
		RerankerAPIKey:           values["reranker_api_key"],
		EnhancerProvider:         get("enhancer_provider", "openai-compatible"),
		EnhancerURL:              get("enhancer_url", s.config.EnhancerURL),
		EnhancerModel:            get("enhancer_model", s.config.EnhancerModel),
		SummaryModel:             get("summary_model", s.config.SummaryModel),
		EnhancerOverrides:        values["enhancer_overrides"],
		SummaryOverrides:         values["summary_overrides"],
		QueryOverrides:           values["query_overrides"],
		SummaryBudget:            summaryBudgetValue(values["summary_budget"]),
		EnhancerProviders:        indexer.ParseProviderList(values["enhancer_providers"]),
		EnhancerReasoningEffort:  strings.TrimSpace(values["enhancer_reasoning_effort"]),
		EnhancerReasoningTokens:  indexer.ReasoningTokensValue(values["enhancer_reasoning_tokens"]),
		OrganizerEnabled:         getBool("organizer_enabled", true),
		OrganizerSeparate:        getBool("organizer_separate", false),
		OrganizerFormat:          get("organizer_format", indexer.FormatOpenAI),
		OrganizerURL:             values["organizer_url"],
		OrganizerModel:           values["organizer_model"],
		OrganizerEffort:          values["organizer_effort"],
		OrganizerOutputTokens:    getInt("organizer_output_tokens", indexer.DefaultOrganizeText),
		OrganizerDailyLimit:      getInt("organizer_daily_limit", indexer.DefaultOrganizeDaily),
		OrganizerAPIKey:          values["organizer_api_key"],
		EmbeddingAPIKey:          values["embedding_api_key"],
		EnhancerAPIKey:           values["enhancer_api_key"],
		UpdatedAt:                time.Now(),
	}
}

// retrievalValues is the stored form of every field except the API keys.
func retrievalValues(rs domain.RetrievalSettings) map[string]string {
	weights, _ := json.Marshal(rs.RRFWeights) // three finite floats
	return map[string]string{
		"rrf_weights":                string(weights),
		"embedding_provider":         rs.EmbeddingProvider,
		"embedding_url":              rs.EmbeddingURL,
		"embedding_model":            rs.EmbeddingModel,
		"embedding_dimensions":       strconv.Itoa(rs.EmbeddingDimensions),
		"embedding_input_type":       strconv.FormatBool(rs.EmbeddingInputType),
		"embedding_dimensions_field": rs.EmbeddingDimensionsField,
		"vector_coarse_mode":         rs.VectorCoarseMode,
		"vector_coarse_n":            strconv.Itoa(rs.VectorCoarseN),
		"query_expansion":            strconv.FormatBool(rs.QueryExpansion),
		"query_decompose":            strconv.FormatBool(rs.QueryDecompose),
		"reranker_enabled":           strconv.FormatBool(rs.RerankerEnabled),
		"reranker_model":             rs.RerankerModel,
		"reranker_top_k":             strconv.Itoa(rs.RerankerTopK),
		"reranker_separate":          strconv.FormatBool(rs.RerankerSeparate),
		"reranker_url":               rs.RerankerURL,
		"enhancer_provider":          rs.EnhancerProvider,
		"enhancer_url":               rs.EnhancerURL,
		"enhancer_model":             rs.EnhancerModel,
		"summary_model":              rs.SummaryModel,
		"enhancer_overrides":         rs.EnhancerOverrides,
		"summary_overrides":          rs.SummaryOverrides,
		"query_overrides":            rs.QueryOverrides,
		"summary_budget":             strconv.Itoa(rs.SummaryBudget),
		"enhancer_providers":         strings.Join(rs.EnhancerProviders, ","),
		"enhancer_reasoning_effort":  rs.EnhancerReasoningEffort,
		"enhancer_reasoning_tokens":  strconv.Itoa(rs.EnhancerReasoningTokens),
		"organizer_enabled":          strconv.FormatBool(rs.OrganizerEnabled),
		"organizer_separate":         strconv.FormatBool(rs.OrganizerSeparate),
		"organizer_format":           rs.OrganizerFormat,
		"organizer_url":              rs.OrganizerURL,
		"organizer_model":            rs.OrganizerModel,
		"organizer_effort":           rs.OrganizerEffort,
		"organizer_output_tokens":    strconv.Itoa(rs.OrganizerOutputTokens),
		"organizer_daily_limit":      strconv.Itoa(rs.OrganizerDailyLimit),
	}
}

// retrievalPatch is a partial settings update. The pointers tell an omitted
// field from an explicit zero or empty value where that value is meaningful.
type retrievalPatch struct {
	domain.RetrievalSettings
	EnhancerOverrides *string `json:"enhancer_overrides"`
	SummaryOverrides  *string `json:"summary_overrides"`
	QueryOverrides    *string `json:"query_overrides"`
	// 0 is a meaningful value (LLM tier off).
	SummaryBudget *int `json:"summary_budget"`
	// Optional width: 0 clears it back to the model default.
	EmbeddingDimensions      *int    `json:"embedding_dimensions"`
	EmbeddingInputType       *bool   `json:"embedding_input_type"`
	EmbeddingDimensionsField *string `json:"embedding_dimensions_field"`
	VectorCoarseMode         *string `json:"vector_coarse_mode"`
	VectorCoarseN            *int    `json:"vector_coarse_n"`
	// The dedicated keys also need present/absent detection: submitting an
	// explicit empty string clears the override back to the fallback key.
	EmbeddingAPIKey *string `json:"embedding_api_key"`
	RerankerAPIKey  *string `json:"reranker_api_key"`
	// nil = omitted (keep); "" clears the separate reranker endpoint.
	RerankerURL    *string `json:"reranker_url"`
	EnhancerAPIKey *string `json:"enhancer_api_key"`
	// nil = omitted (keep), [] = clear the OpenRouter provider list.
	EnhancerProviders *[]string `json:"enhancer_providers"`
	// "" (auto) and 0 are valid values, so both need present/absent too.
	EnhancerReasoningEffort *string `json:"enhancer_reasoning_effort"`
	EnhancerReasoningTokens *int    `json:"enhancer_reasoning_tokens"`
	// Empty is valid for these: no own service, the enhancer model, automatic.
	OrganizerURL    *string `json:"organizer_url"`
	OrganizerModel  *string `json:"organizer_model"`
	OrganizerEffort *string `json:"organizer_effort"`
	OrganizerAPIKey *string `json:"organizer_api_key"`
	// KeyEdits adds or removes single keys, by key field name.
	KeyEdits map[string]apiKeyEdit `json:"key_edits"`
}

// newRetrievalPatch presets the fields without present/absent detection, so a
// patch that omits them keeps the current values.
func newRetrievalPatch(current domain.RetrievalSettings) retrievalPatch {
	var p retrievalPatch
	p.EmbeddingURL = current.EmbeddingURL
	p.EmbeddingModel = current.EmbeddingModel
	p.EnhancerURL = current.EnhancerURL
	p.EnhancerModel = current.EnhancerModel
	p.SummaryModel = current.SummaryModel
	p.RerankerModel = current.RerankerModel
	p.RerankerTopK = current.RerankerTopK
	p.QueryExpansion = current.QueryExpansion
	p.QueryDecompose = current.QueryDecompose
	p.RerankerEnabled = current.RerankerEnabled
	p.RerankerSeparate = current.RerankerSeparate
	p.OrganizerEnabled = current.OrganizerEnabled
	p.OrganizerSeparate = current.OrganizerSeparate
	p.OrganizerOutputTokens = current.OrganizerOutputTokens
	p.OrganizerDailyLimit = current.OrganizerDailyLimit
	p.RRFWeights = current.RRFWeights
	return p
}

// apply returns current with the patch on top, validated.
func (p retrievalPatch) apply(current domain.RetrievalSettings) (domain.RetrievalSettings, error) {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	setTrimmed := func(dst, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	setInt := func(dst, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	before := current
	current.RRFWeights = p.RRFWeights
	set(&current.EmbeddingProvider, p.EmbeddingProvider)
	setTrimmed(&current.EmbeddingURL, &p.EmbeddingURL)
	setTrimmed(&current.EmbeddingModel, &p.EmbeddingModel)
	setInt(&current.EmbeddingDimensions, p.EmbeddingDimensions)
	if p.EmbeddingInputType != nil {
		current.EmbeddingInputType = *p.EmbeddingInputType
	}
	setTrimmed(&current.EmbeddingDimensionsField, p.EmbeddingDimensionsField)
	setTrimmed(&current.VectorCoarseMode, p.VectorCoarseMode)
	setInt(&current.VectorCoarseN, p.VectorCoarseN)
	current.QueryExpansion = p.QueryExpansion
	current.QueryDecompose = p.QueryDecompose
	current.RerankerEnabled = p.RerankerEnabled
	current.RerankerSeparate = p.RerankerSeparate
	setTrimmed(&current.RerankerURL, p.RerankerURL)
	// The model of a reranker that is off is not needed, so an empty one only
	// leaves the stored name as it is.
	if name := strings.TrimSpace(p.RerankerModel); name != "" || p.RerankerEnabled {
		current.RerankerModel = name
	}
	current.RerankerTopK = p.RerankerTopK
	set(&current.EnhancerProvider, p.EnhancerProvider)
	setTrimmed(&current.EnhancerURL, &p.EnhancerURL)
	setTrimmed(&current.EnhancerModel, &p.EnhancerModel)
	setTrimmed(&current.SummaryModel, &p.SummaryModel)
	setTrimmed(&current.EnhancerOverrides, p.EnhancerOverrides)
	setTrimmed(&current.SummaryOverrides, p.SummaryOverrides)
	setTrimmed(&current.QueryOverrides, p.QueryOverrides)
	setInt(&current.SummaryBudget, p.SummaryBudget)
	if p.EmbeddingAPIKey != nil {
		current.EmbeddingAPIKey = *p.EmbeddingAPIKey
	}
	if p.RerankerAPIKey != nil {
		current.RerankerAPIKey = *p.RerankerAPIKey
	}
	if p.EnhancerAPIKey != nil {
		current.EnhancerAPIKey = *p.EnhancerAPIKey
	}
	if p.EnhancerProviders != nil {
		current.EnhancerProviders = indexer.ParseProviderList(strings.Join(*p.EnhancerProviders, ","))
	}
	setTrimmed(&current.EnhancerReasoningEffort, p.EnhancerReasoningEffort)
	setInt(&current.EnhancerReasoningTokens, p.EnhancerReasoningTokens)
	current.OrganizerEnabled = p.OrganizerEnabled
	current.OrganizerSeparate = p.OrganizerSeparate
	set(&current.OrganizerFormat, p.OrganizerFormat)
	setTrimmed(&current.OrganizerURL, p.OrganizerURL)
	setTrimmed(&current.OrganizerModel, p.OrganizerModel)
	setTrimmed(&current.OrganizerEffort, p.OrganizerEffort)
	current.OrganizerOutputTokens = p.OrganizerOutputTokens
	current.OrganizerDailyLimit = p.OrganizerDailyLimit
	if p.OrganizerAPIKey != nil {
		current.OrganizerAPIKey = *p.OrganizerAPIKey
	}
	if err := validateServices(before, current); err != nil {
		return current, err
	}
	return current, validateRetrievalSettings(current)
}

// validateServices refuses to empty the address or model of a service, which
// would silently fall back to the default of the deployment, and a new address
// that cannot be called. Addresses already stored do not block other changes.
func validateServices(before, after domain.RetrievalSettings) error {
	for _, v := range []struct{ old, value, problem string }{
		{before.EmbeddingURL, after.EmbeddingURL, "enter the service address of the embedding model"},
		{before.EmbeddingModel, after.EmbeddingModel, "enter the embedding model"},
		{before.RerankerModel, after.RerankerModel, "enter the reranker model"},
		{before.EnhancerURL, after.EnhancerURL, "enter the service address of the language model"},
		{before.EnhancerModel, after.EnhancerModel, "enter the enhancement model"},
		{before.SummaryModel, after.SummaryModel, "enter the summary model"},
	} {
		if v.old != "" && v.value == "" {
			return badConfig("%s", v.problem)
		}
	}
	for _, v := range [][2]string{
		{before.EmbeddingURL, after.EmbeddingURL}, {before.RerankerURL, after.RerankerURL},
		{before.EnhancerURL, after.EnhancerURL}, {before.OrganizerURL, after.OrganizerURL},
	} {
		if v[1] != "" && v[1] != v[0] && indexer.CheckServiceURL(v[1]) != nil {
			return badConfig("service addresses must be complete http:// or https:// addresses")
		}
	}
	return nil
}

func validateRetrievalSettings(rs domain.RetrievalSettings) error {
	if !rs.RRFWeights.Valid() {
		return badConfig("RRF weights must be non-negative and at least one must be positive")
	}
	if err := validateOverrides(rs); err != nil {
		return badConfig("%s", err.Error())
	}
	if (rs.EmbeddingDimensions != 0 && (rs.EmbeddingDimensions < 128 || rs.EmbeddingDimensions > 8192)) || rs.RerankerTopK < 1 || rs.RerankerTopK > 200 {
		return badConfig("invalid model dimensions or reranker top-k")
	}
	if !slices.Contains(indexer.EmbeddingDimensionsFields, rs.EmbeddingDimensionsField) {
		return badConfig("embedding dimensions field must be dimensions or output_dimension")
	}
	if !slices.Contains(indexer.VectorCoarseModes, rs.VectorCoarseMode) {
		return badConfig("vector coarse mode must be on or off")
	}
	if rs.VectorCoarseN < indexer.MinVectorCoarseN || rs.VectorCoarseN > indexer.MaxVectorCoarseN {
		return badConfig("vector coarse candidates must be between %d and %d", indexer.MinVectorCoarseN, indexer.MaxVectorCoarseN)
	}
	if rs.RerankerEnabled && rs.RerankerSeparate && rs.RerankerURL == "" {
		return badConfig("a separate reranker needs its own service URL")
	}
	if rs.SummaryBudget < 0 || rs.SummaryBudget > 500 {
		return badConfig("summary budget must be between 0 and 500")
	}
	if !slices.Contains(indexer.ReasoningEfforts, rs.EnhancerReasoningEffort) {
		return badConfig("reasoning effort must be one of minimal, low, medium, high or empty (auto)")
	}
	if rs.EnhancerReasoningTokens < 0 || rs.EnhancerReasoningTokens > 8192 {
		return badConfig("reasoning tokens must be between 0 and 8192")
	}
	if err := validateOrganizer(rs); err != nil {
		return err
	}
	if rs.OrganizerOutputTokens < 1000 || rs.OrganizerOutputTokens > 16000 {
		return badConfig("the longest answer of the organizing model must be between 1000 and 16000 tokens")
	}
	if rs.OrganizerDailyLimit < 1 || rs.OrganizerDailyLimit > 100 {
		return badConfig("organizing must be allowed 1 to 100 times a day")
	}
	if rs.OrganizerEnabled && rs.OrganizerSeparate && (rs.OrganizerURL == "" || rs.OrganizerModel == "") {
		return badConfig("an organizing model of its own needs a service URL and a model")
	}
	return nil
}

func validateOrganizer(rs domain.RetrievalSettings) error {
	if !slices.Contains(indexer.ChatFormats, rs.OrganizerFormat) {
		return badConfig("the interface of the organizing model must be openai, claude or gemini")
	}
	if !slices.Contains(indexer.ChatEfforts, rs.OrganizerEffort) {
		return badConfig("the thinking effort of the organizing model must be off, low, medium, high, xhigh or empty (auto)")
	}
	return nil
}

func validateOverrides(rs domain.RetrievalSettings) error {
	for _, o := range []struct{ name, raw string }{
		{"enhancer_overrides", rs.EnhancerOverrides},
		{"summary_overrides", rs.SummaryOverrides},
		{"query_overrides", rs.QueryOverrides},
	} {
		if _, err := indexer.ParseChatOverrides(o.raw); err != nil {
			return fmt.Errorf("%s: %w", o.name, err)
		}
	}
	return nil
}

// proposedValues turns an agent's typed changes into the stored values they
// would write, dropping fields that already have that value.
func proposedValues(st configState, changes map[string]any) (map[string]string, error) {
	if len(changes) == 0 {
		return nil, badConfig("changes is empty")
	}
	typed := map[string]any{}
	for name, v := range changes {
		if slices.Contains(configKeyFields, name) {
			return nil, badConfig("%s: API keys can only be changed by an administrator in the console", name)
		}
		if _, ok := configFieldByName(name); !ok {
			return nil, badConfig("unknown field %q; config_get lists the fields", name)
		}
		if v == nil {
			return nil, badConfig("%s: null is not a value; use config_reset to return to the default", name)
		}
		if strings.HasSuffix(name, "_overrides") {
			if obj, ok := v.(map[string]any); ok {
				data, err := json.Marshal(obj)
				if err != nil {
					return nil, err
				}
				v = string(data)
			}
		}
		if name == "rrf_weights" {
			// Weights left out of the object keep their current value, as in
			// the console patch.
			if _, ok := v.(map[string]any); !ok {
				return nil, badConfig("rrf_weights: expected an object with lexical, structural and semantic")
			}
		}
		// These fields treat "" or 0 as "keep", which would hide a mistake.
		switch name {
		case "embedding_provider", "embedding_url", "embedding_model", "reranker_model", "enhancer_provider", "enhancer_url", "enhancer_model", "summary_model":
			str, ok := v.(string)
			if !ok || strings.TrimSpace(str) == "" {
				return nil, badConfig("%s: expected a non-empty string; use config_reset to return to the default", name)
			}
			v = strings.TrimSpace(str)
		case "reranker_top_k":
			if n, ok := v.(float64); ok && n < 1 {
				return nil, badConfig("reranker_top_k must be between 1 and 200")
			}
		}
		typed[name] = v
	}
	data, err := json.Marshal(typed)
	if err != nil {
		return nil, err
	}
	patch := newRetrievalPatch(st.settings)
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil {
		return nil, badConfig("invalid changes: %s", err.Error())
	}
	settings, err := patch.apply(st.settings)
	if err != nil {
		return nil, err
	}
	next := retrievalValues(settings)
	out := map[string]string{}
	for name := range typed {
		if next[name] != st.values[name] {
			out[name] = next[name]
		}
	}
	return out, nil
}

// proposal is a change ready to be checked and saved.
type proposal struct {
	from, to configState
	next     map[string]string // raw settings to write
	changes  map[string]domain.ConfigChange
}

func (s *Server) propose(st configState, next map[string]string) (proposal, error) {
	p := proposal{from: st, to: s.configStateWith(st, next), next: next}
	p.changes = configDiff(st.values, p.to.values)
	return p, validateRetrievalSettings(p.to.settings)
}

func (p proposal) keysChanged() []string {
	var out []string
	for _, k := range configKeyFields {
		if p.from.raw[k] != p.to.raw[k] {
			out = append(out, k)
		}
	}
	return out
}

// testProposal exercises the models a change affects under the settings it
// would produce. It returns a configError when any of them fails.
func (s *Server) testProposal(ctx context.Context, p proposal) ([]indexer.ModelCheck, error) {
	names := p.modelChecks()
	if len(names) == 0 {
		return nil, nil
	}
	checks := s.indexer.SampleModels(indexer.WithTrialSettings(ctx, p.to.raw), p.to.settings, names, "", "")
	var failed []string
	for _, c := range checks {
		if !c.OK {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	if len(failed) > 0 {
		return checks, &configError{status: http.StatusUnprocessableEntity, message: "nothing was saved, the model test failed: " + strings.Join(failed, "; "), checks: checks}
	}
	return checks, nil
}

// saveProposal writes the change and its history record in one transaction,
// refusing when the settings moved since p.from was read. rev carries the
// record's source, action, actor and reason; a non-zero ID settles that
// pending revision.
func (s *Server) saveProposal(ctx context.Context, p proposal, rev domain.ConfigRevision) (domain.ConfigRevision, error) {
	if err := s.ensureConfigBaseline(ctx, p.from); err != nil {
		return rev, err
	}
	now := time.Now()
	if rev.ID == 0 {
		rev.CreatedAt = now
	}
	rev.Status, rev.AppliedAt = domain.ConfigApplied, &now
	rev.Changes, rev.KeysChanged = p.changes, p.keysChanged()
	rev.Snapshot, rev.Values = p.to.values, nil
	if err := s.store.SaveConfigRevision(ctx, &rev, p.from.expected(), p.next); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return rev, conflictConfig("the configuration changed in the meantime; read it again and retry")
		}
		return rev, err
	}
	s.indexer.InvalidateSettingsCache()
	return rev, nil
}

// ensureConfigBaseline records the settings found when they do not match the
// latest applied revision: before the first recorded change, or after a
// change made outside BCE (environment or database).
func (s *Server) ensureConfigBaseline(ctx context.Context, st configState) error {
	applied, err := s.appliedConfigRevisions(ctx)
	if err != nil {
		return err
	}
	// Fields added since that revision are not in its snapshot; they are no change.
	if len(applied) > 0 && len(snapshotValues(st, applied[0].Snapshot, configFieldNames())) == 0 {
		return nil
	}
	now := time.Now()
	rev := domain.ConfigRevision{Status: domain.ConfigApplied, Source: "baseline", Action: "baseline", Changes: map[string]domain.ConfigChange{}, Snapshot: st.values, CreatedAt: now, AppliedAt: &now}
	return s.store.SaveConfigRevision(ctx, &rev, nil, nil)
}

const configHistoryLimit = 200

// appliedConfigRevisions lists revisions that took effect, latest first. A
// confirmed proposal counts from its confirmation, not from its ID.
func (s *Server) appliedConfigRevisions(ctx context.Context) ([]domain.ConfigRevision, error) {
	revs, err := s.store.ListConfigRevisions(ctx, domain.ConfigApplied, configHistoryLimit)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(revs, func(a, b domain.ConfigRevision) int {
		if a.AppliedAt == nil || b.AppliedAt == nil {
			return 0
		}
		return b.AppliedAt.Compare(*a.AppliedAt)
	})
	return revs, nil
}

const stableConfigKey = "retrieval_config_stable"

func stableConfigID(raw map[string]string) int64 {
	id, _ := strconv.ParseInt(raw[stableConfigKey], 10, 64)
	return id
}

// snapshotValues picks the fields of an earlier configuration that differ now.
// Fields the snapshot predates are left alone.
func snapshotValues(st configState, snapshot map[string]string, names []string) map[string]string {
	out := map[string]string{}
	for _, name := range names {
		if v, ok := snapshot[name]; ok && v != st.values[name] {
			out[name] = v
		}
	}
	return out
}

func configFieldNames() []string {
	out := make([]string, len(configFields))
	for i, f := range configFields {
		out[i] = f.name
	}
	return out
}

// keysNeeded lists the API keys that must be entered again because the change
// points their service at a different origin: a stored key is never sent to an
// address it was not entered for.
func keysNeeded(from, to domain.RetrievalSettings) []string {
	moved := func(a, b string) bool { return a != b && !indexer.SameServiceOrigin(a, b) }
	var out []string
	if moved(from.EmbeddingURL, to.EmbeddingURL) {
		out = append(out, "embedding_api_key")
	}
	// Even while the separate service is off: turning it on later would send
	// the stored key to the new address.
	if (to.RerankerSeparate || from.RerankerAPIKey != "") && to.RerankerURL != "" && moved(from.RerankerURL, to.RerankerURL) {
		out = append(out, "reranker_api_key")
	}
	if moved(from.EnhancerURL, to.EnhancerURL) {
		out = append(out, "enhancer_api_key")
	}
	if (to.OrganizerSeparate || from.OrganizerAPIKey != "") && to.OrganizerURL != "" && moved(from.OrganizerURL, to.OrganizerURL) {
		out = append(out, "organizer_api_key")
	}
	return out
}

// publicConfigValue hides credentials embedded in a service URL.
func publicConfigValue(name, value string) string {
	if !strings.HasSuffix(name, "_url") {
		return value
	}
	u, err := url.Parse(value)
	if err != nil {
		return "(invalid URL)"
	}
	if u.User == nil && u.RawQuery == "" {
		return value
	}
	u.User, u.RawQuery = nil, ""
	return u.String() + " (credentials hidden)"
}

func publicConfigChanges(changes map[string]domain.ConfigChange) map[string]domain.ConfigChange {
	out := make(map[string]domain.ConfigChange, len(changes))
	for name, c := range changes {
		out[name] = domain.ConfigChange{From: publicConfigValue(name, c.From), To: publicConfigValue(name, c.To)}
	}
	return out
}

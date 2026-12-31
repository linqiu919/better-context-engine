package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/indexer"
)

// Stored provider keys are write-only: the console lists them masked and edits
// the list by key ID, and nothing returns the plaintext. For the same reason a
// stored key is never sent to an address it was not entered for.

// apiKeyEdit changes one stored key list without the client holding it.
type apiKeyEdit struct {
	Remove []string `json:"remove"` // MaskedAPIKey IDs
	Add    []string `json:"add"`
}

// apiKeyID is keyed with the server secret so an ID says nothing about its key.
func (s *Server) apiKeyID(key string) string {
	mac := hmac.New(sha256.New, []byte(s.config.EncryptionKey))
	mac.Write([]byte("provider-key-id\x00" + key))
	return "key_" + hex.EncodeToString(mac.Sum(nil)[:8])
}

func maskAPIKey(key string) string {
	r := []rune(key)
	if len(r) <= 12 {
		return "••••••••"
	}
	return string(r[:4]) + "••••••••" + string(r[len(r)-4:])
}

func (s *Server) maskedAPIKeys(raw string) []domain.MaskedAPIKey {
	var out []domain.MaskedAPIKey
	for _, key := range indexer.SplitAPIKeys(raw) {
		id := s.apiKeyID(key)
		if !slices.ContainsFunc(out, func(k domain.MaskedAPIKey) bool { return k.ID == id }) {
			out = append(out, domain.MaskedAPIKey{ID: id, Masked: maskAPIKey(key)})
		}
	}
	return out
}

// redactRetrievalSettings replaces the plaintext API keys with masked entries,
// so ordinary settings responses never carry secrets.
func (s *Server) redactRetrievalSettings(cfg domain.RetrievalSettings) domain.RetrievalSettings {
	cfg.EmbeddingAPIKeys = s.maskedAPIKeys(cfg.EmbeddingAPIKey)
	cfg.RerankerAPIKeys = s.maskedAPIKeys(cfg.RerankerAPIKey)
	cfg.EnhancerAPIKeys = s.maskedAPIKeys(cfg.EnhancerAPIKey)
	cfg.OrganizerAPIKeys = s.maskedAPIKeys(cfg.OrganizerAPIKey)
	cfg.EmbeddingAPIKey, cfg.RerankerAPIKey, cfg.EnhancerAPIKey, cfg.OrganizerAPIKey = "", "", "", ""
	return cfg
}

func apiKeyField(rs *domain.RetrievalSettings, name string) *string {
	switch name {
	case "embedding_api_key":
		return &rs.EmbeddingAPIKey
	case "reranker_api_key":
		return &rs.RerankerAPIKey
	case "enhancer_api_key":
		return &rs.EnhancerAPIKey
	case "organizer_api_key":
		return &rs.OrganizerAPIKey
	}
	return nil
}

// applyKeyEdits edits the plaintext key lists in rs. Removing a key that is no
// longer stored is a conflict: the list changed since the page was loaded.
func (s *Server) applyKeyEdits(rs *domain.RetrievalSettings, edits map[string]apiKeyEdit) error {
	for name, edit := range edits {
		field := apiKeyField(rs, name)
		if field == nil {
			return badConfig("unknown API key field %q", name)
		}
		added := indexer.SplitAPIKeys(strings.Join(edit.Add, "\n"))
		for _, key := range added {
			if strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
				return badConfig("an API key contains characters that are not allowed; paste the original key")
			}
		}
		if len(edit.Remove) == 0 && len(added) == 0 {
			continue
		}
		keys := indexer.SplitAPIKeys(*field)
		for _, id := range edit.Remove {
			before := len(keys)
			keys = slices.DeleteFunc(keys, func(key string) bool { return s.apiKeyID(key) == id })
			if len(keys) == before {
				return conflictConfig("the stored API keys changed since this page was loaded; reload the page and make your changes again")
			}
		}
		for _, key := range added {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
		*field = strings.Join(keys, "\n")
	}
	return nil
}

// withKeyEdits prepares a connection test of unsaved key edits. A service
// still at its saved address is tested with the edited list; one moved to
// another address gets only the newly entered keys.
func (s *Server) withKeyEdits(ctx context.Context, form *domain.RetrievalSettings, edits map[string]apiKeyEdit) (context.Context, error) {
	st, err := s.configState(ctx)
	if err != nil {
		return ctx, err
	}
	edited := st.settings
	if err := s.applyKeyEdits(&edited, edits); err != nil {
		return ctx, err
	}
	values := maps.Clone(st.raw)
	if values == nil {
		values = map[string]string{}
	}
	urls := map[string][2]string{
		"embedding_api_key": {st.settings.EmbeddingURL, form.EmbeddingURL},
		"reranker_api_key":  {st.settings.RerankerURL, form.RerankerURL},
		"enhancer_api_key":  {st.settings.EnhancerURL, form.EnhancerURL},
		"organizer_api_key": {st.settings.OrganizerURL, form.OrganizerURL},
	}
	for name, edit := range edits {
		values[name] = *apiKeyField(&edited, name)
		if len(edit.Remove) > 0 && s.exposesSharedKey(edited, st.raw, name) {
			return ctx, errSharedKeyExposed
		}
		if u := urls[name]; !indexer.SameServiceOrigin(u[0], u[1]) {
			*apiKeyField(form, name) = strings.Join(edit.Add, "\n")
		}
	}
	return indexer.WithProbeSettings(ctx, values), nil
}

var (
	errKeyReentry       = badConfig("a service address changes to another host; enter its API key again (any text for a service without keys)")
	errSharedKeyExposed = badConfig("without a key of its own this service would receive the server's shared MODEL_API_KEY; add another key first (any text for a service without keys)")
)

// exposesSharedKey reports whether a service left without its own key would
// send the shared model key to an address other than the server's default one.
func (s *Server) exposesSharedKey(rs domain.RetrievalSettings, raw map[string]string, name string) bool {
	var target, def string
	switch name {
	case "embedding_api_key":
		target, def = rs.EmbeddingURL, s.config.EmbeddingURL
	case "enhancer_api_key":
		target, def = rs.EnhancerURL, s.config.EnhancerURL
	default:
		return false // the others never fall back to the shared key
	}
	return len(indexer.SplitAPIKeys(*apiKeyField(&rs, name))) == 0 &&
		len(indexer.SplitAPIKeys(raw["model_api_key"]+"\n"+s.config.ModelAPIKey)) > 0 &&
		!indexer.SameServiceOrigin(target, def)
}

// settleKeys applies the write-only rule to a console save. A service that
// moves to another origin keeps only the keys entered with this request, and
// one that loses its last key must not fall back to the shared key elsewhere.
func (s *Server) settleKeys(st configState, to *domain.RetrievalSettings, req retrievalPatch) error {
	from := st.settings
	for _, svc := range []struct {
		name, from, to string
		replaced       *string
	}{
		{"embedding_api_key", from.EmbeddingURL, to.EmbeddingURL, req.EmbeddingAPIKey},
		{"reranker_api_key", from.RerankerURL, to.RerankerURL, req.RerankerAPIKey},
		{"enhancer_api_key", from.EnhancerURL, to.EnhancerURL, req.EnhancerAPIKey},
		{"organizer_api_key", from.OrganizerURL, to.OrganizerURL, req.OrganizerAPIKey},
	} {
		field := apiKeyField(to, svc.name)
		moved := svc.to != "" && svc.from != svc.to && !indexer.SameServiceOrigin(svc.from, svc.to)
		if moved {
			raw := strings.Join(req.KeyEdits[svc.name].Add, "\n")
			if svc.replaced != nil {
				raw += "\n" + *svc.replaced
			}
			entered := indexer.SplitAPIKeys(raw)
			if len(entered) == 0 && len(indexer.SplitAPIKeys(*field)) > 0 {
				return errKeyReentry
			}
			*field = strings.Join(entered, "\n")
		}
		if (moved || *field != *apiKeyField(&from, svc.name)) && s.exposesSharedKey(*to, st.raw, svc.name) {
			if moved {
				return errKeyReentry
			}
			return errSharedKeyExposed
		}
	}
	return nil
}

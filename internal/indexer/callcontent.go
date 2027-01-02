package indexer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// What the call log stores of a request and its answer. Unless the
// administrator wants it in full, code becomes a reference to the file, lines
// and fingerprint: indexing sends whole repositories.

// callContentBytes bounds each stored text.
const callContentBytes = 512 << 10

// content prepares the stored request and answer. It runs on the log writer,
// not on the request.
func (r *callRecord) content() *domain.ModelCallContent {
	out := &domain.ModelCallContent{}
	hide := &secretFilter{key: r.key}
	// The longest first: replacing a piece would break a longer one around it.
	sent := slices.Clone(r.code)
	slices.SortStableFunc(sent, func(a, b sentCode) int { return len(b.text) - len(a.text) })
	code := &codeFilter{sent: sent, whole: map[string]int{}, out: out, off: r.fullCode, purpose: r.call.Purpose}
	for i, piece := range sent {
		code.whole[piece.text] = i
	}
	clean := func(s string) string { return hide.text(code.text(s)) }

	var request any
	if json.Unmarshal(r.sent, &request) == nil {
		out.Request = jsonText(mapStrings(request, code.request, clean))
	}
	switch {
	case len(r.answer) == 0:
		if r.call.Kind == callEmbedding && r.call.Status == domain.ModelCallOK {
			out.Response = jsonText(map[string]any{"vectors": r.call.Items, "dimensions": r.call.Dimensions})
		}
	default:
		var answer any
		if !r.cut && isJSON(r.answer) && json.Unmarshal(r.answer, &answer) == nil {
			dropThoughts(answer)
			out.Response = jsonText(mapStrings(answer, code.answer, clean))
		} else if r.fullCode || len(r.code) == 0 {
			out.Response = hide.text(string(r.answer))
		} else {
			// Cut off, so code in it cannot be told apart.
			_, text := errorTexts(string(r.answer))
			if r.call.Status == domain.ModelCallOK {
				text = ""
			}
			out.Response = hide.text(text)
			out.Truncated = true
		}
		out.Truncated = out.Truncated || r.cut
	}
	for _, text := range []*string{&out.Request, &out.Response} {
		*text = storableText(*text)
		if len(*text) > callContentBytes {
			*text = truncateUTF8(*text, callContentBytes)
			out.Truncated = true
		}
	}
	out.Redacted = hide.found
	return out
}

func textHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func jsonText(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimSpace(buf.String())
}

// mapStrings rewrites the strings in a decoded JSON value. field may replace a
// member of an object as a whole.
func mapStrings(v any, field func(name string, v any) (any, bool), text func(string) string) any {
	switch v := v.(type) {
	case string:
		return text(v)
	case []any:
		for i := range v {
			v[i] = mapStrings(v[i], field, text)
		}
	case map[string]any:
		for name, member := range v {
			if with, ok := field(name, member); ok {
				v[name] = with
				continue
			}
			v[name] = mapStrings(member, field, text)
		}
	}
	return v
}

// dropThoughts empties what the model thought before it answered: long, often
// signed, and not part of the answer.
func dropThoughts(v any) {
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			dropThoughts(item)
		}
	case map[string]any:
		for _, name := range []string{"thinking", "signature", "reasoning", "reasoning_content", "reasoning_details", "thoughtSignature"} {
			delete(v, name)
		}
		if thought, _ := v["thought"].(bool); thought {
			delete(v, "text")
		}
		for _, member := range v {
			dropThoughts(member)
		}
	}
}

// codeFilter replaces the code in a request, and lists it.
type codeFilter struct {
	sent    []sentCode
	whole   map[string]int // text of a piece -> index
	listed  map[domain.CodeRef]bool
	out     *domain.ModelCallContent
	off     bool // keep code as it is
	purpose string
}

func (f *codeFilter) refer(refs []domain.CodeRef) string {
	names := make([]string, len(refs))
	for i, ref := range refs {
		if f.listed == nil {
			f.listed = map[domain.CodeRef]bool{}
		}
		if !f.listed[ref] {
			f.listed[ref] = true
			f.out.Code = append(f.out.Code, ref)
		}
		names[i] = "[code " + ref.Path
		if ref.StartLine > 0 {
			names[i] += fmt.Sprintf(":%d-%d", ref.StartLine, ref.EndLine)
		}
		names[i] += "]"
	}
	return strings.Join(names, "\n")
}

func (f *codeFilter) text(s string) string {
	if i, ok := f.whole[s]; ok {
		return f.put(s, s, f.sent[i])
	}
	for _, piece := range f.sent {
		if piece.text != "" && strings.Contains(s, piece.text) {
			s = f.put(s, piece.text, piece)
		}
	}
	return s
}

func (f *codeFilter) put(s, part string, piece sentCode) string {
	with := f.refer(piece.refs)
	if f.off {
		return s
	}
	return strings.ReplaceAll(s, part, with)
}

// request handles the members that hold nothing but code: whatever is not
// known by its text is still replaced.
func (f *codeFilter) request(name string, v any) (any, bool) {
	list, ok := v.([]any)
	if f.off || !ok || !(name == "input" && f.purpose == purposeCode || name == "documents" && f.purpose == purposeRerank) {
		return nil, false
	}
	for i, item := range list {
		s, _ := item.(string)
		if strings.TrimSpace(s) == "" {
			continue
		}
		if with := f.text(s); with != s {
			list[i] = with
			continue
		}
		// Long texts are shortened for the model.
		if at := slices.IndexFunc(f.sent, func(piece sentCode) bool { return strings.HasPrefix(piece.text, s) }); at >= 0 {
			list[i] = f.refer(f.sent[at].refs)
			continue
		}
		path, _, _ := strings.Cut(s, "\n")
		path, _, _ = strings.Cut(path, " — ")
		list[i] = f.refer([]domain.CodeRef{{Path: path, Hash: textHash(s)}})
	}
	return list, true
}

// answer drops the documents some rerankers repeat next to the scores.
func (f *codeFilter) answer(name string, _ any) (any, bool) {
	return nil, !f.off && name == "document" && f.purpose == purposeRerank
}

// secretFilter hides the API key of the request and whatever looks like a
// credential.
type secretFilter struct {
	key   string
	found int
}

const hiddenSecret = "[hidden]"

var (
	secretRE = regexp.MustCompile(strings.Join([]string{
		`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`,
		`\bAKIA[0-9A-Z]{16}\b`,
		`\bAIza[0-9A-Za-z_-]{35}\b`,
		`\bgh[pousr]_[0-9A-Za-z]{30,}\b`,
		`\bgithub_pat_[0-9A-Za-z_]{40,}\b`,
		`\bglpat-[0-9A-Za-z_-]{20,}`,
		`\bxox[abeoprs]-[0-9A-Za-z-]{10,}`,
		`\b(?:sk|pk|rk|bcek|ace|bce|npm|hf)[-_][0-9A-Za-z_-]{20,}`,
		`\beyJ[0-9A-Za-z_-]{8,}\.eyJ[0-9A-Za-z_-]{8,}\.[0-9A-Za-z_-]{8,}`,
	}, "|"))
	// A credential by its name: the value is group 2.
	namedSecretRE = regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api_?key|access_?key|private_?key|credentials?)["']?\s*(?::=|=>|[:=])\s*["'` + "`" + `]?)([^\s"'` + "`" + `,;(){}<>\[\]$]{8,})`)
	// A password need not have a digit; in quotes it is no identifier either.
	quotedPasswordRE = regexp.MustCompile(`(?i)^(?:password|passwd|pwd|secret).*["'` + "`" + `]$`)
	bearerRE         = regexp.MustCompile(`(?i)(\b(?:bearer|basic)\s+)([0-9A-Za-z._~+/=-]{16,})`)
	urlLoginRE       = regexp.MustCompile(`(://[^\s:/@"']*:)([^\s/@"']{3,})(@)`)
)

func (f *secretFilter) text(s string) string {
	if len(f.key) >= 6 {
		if n := strings.Count(s, f.key); n > 0 {
			f.found += n
			s = strings.ReplaceAll(s, f.key, hiddenSecret)
		}
	}
	s = secretRE.ReplaceAllStringFunc(s, func(match string) string {
		if match[0] != '-' && !strings.ContainsAny(match, "0123456789") {
			return match // an identifier
		}
		f.found++
		return hiddenSecret
	})
	for _, re := range []*regexp.Regexp{namedSecretRE, bearerRE, urlLoginRE} {
		s = re.ReplaceAllStringFunc(s, func(match string) string {
			m := re.FindStringSubmatch(match)
			if m[2] == hiddenSecret || re == namedSecretRE && !strings.ContainsAny(m[2], "0123456789") && !quotedPasswordRE.MatchString(m[1]) {
				return match // code that names a credential without holding one
			}
			f.found++
			if len(m) > 3 {
				return m[1] + hiddenSecret + m[3]
			}
			return m[1] + hiddenSecret
		})
	}
	return s
}

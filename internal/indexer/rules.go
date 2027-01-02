package indexer

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linqiu919/better-context-engine/internal/domain"
)

// Which development rules go with a task, and how they are written out for an
// agent. Nothing here touches retrieval: rules are added next to its results.

const (
	// Token budgets of the rules that go with every task and of those picked
	// for this one. What does not fit is listed by title, never dropped.
	RuleAlwaysTokens = 600
	ruleTaskTokens   = 1200
	ruleTaskMax      = 5
	// The same when the agent asks for the rules, as it does before it changes
	// code: nothing else shares the answer then.
	askedAlwaysTokens = 1500
	askedTaskTokens   = 3000
	askedTaskMax      = 12

	// ruleTopicTTL bounds the wait for the embedding service; without an
	// answer topics are matched by their words alone.
	ruleTopicTTL = 1500 * time.Millisecond
	// ruleTopicMin is how much closer than an unrelated task a topic must be,
	// on a scale from 0 (as an unrelated one) to 1 (the same text).
	ruleTopicMin = 0.35
	// ruleSimilarMin is the same measure for two rules saying the same.
	ruleSimilarMin = 0.7
	// ruleWordsMin is the share of a topic's words that must occur in a task.
	ruleWordsMin = 0.75
)

// ruleBaseline are unrelated tasks. How similar an embedding model finds any
// two texts differs a lot between models, so a topic counts as matching by how
// much closer it is than these.
var ruleBaseline = []string{
	"Fix a typo in the documentation", "调整按钮的颜色和间距", "Upgrade a dependency to its latest version",
	"给列表页加一个搜索框", "Rename a variable", "整理一下目录结构", "Explain how this function works", "把图片换成新的",
}

// RuleMatch is a rule that goes with a task. Reason is the trigger that
// matched and Detail what matched it, a path or a topic. Full tells whether the
// agent gets the text or, for lack of room, only the title; Given that it got
// the text earlier in its session.
type RuleMatch struct {
	Rule   domain.DevRule
	Reason string
	Detail string
	Full   bool
	Given  bool
}

// RuleTask is what an agent is about to do.
type RuleTask struct {
	Text  string
	Files []string
	IDs   []string // rules asked for by ID
	Asked bool     // the agent asked for the rules; otherwise they come along
	// Topics is the answer of MatchRuleTopics.
	Topics map[string]string
	// Given reports the rules the session already has the text of.
	Given func(domain.DevRule) bool
}

// MatchRuleTopics finds the rules whose topic the task is about: rule ID ->
// the topic that matched.
func (s *Service) MatchRuleTopics(ctx context.Context, rules []domain.DevRule, task string) map[string]string {
	task = strings.TrimSpace(task)
	out := map[string]string{}
	if task == "" {
		return out
	}
	var topics []string
	lower, words := strings.ToLower(task), wordSet(task)
	for _, r := range rules {
		if r.Trigger != domain.RuleTopic {
			continue
		}
		for _, topic := range r.Topics {
			if mentions(lower, strings.ToLower(topic)) || wordShare(topic, words) >= ruleWordsMin {
				out[r.ID] = topic
				break
			}
		}
		if _, ok := out[r.ID]; !ok {
			topics = append(topics, r.Topics...)
		}
	}
	if len(topics) == 0 {
		return out
	}
	parts := taskParts(task)
	vectors := s.ruleVectors(ctx, purposeRuleMatch, slices.Concat(parts, topics))
	if vectors == nil {
		return out
	}
	for _, r := range rules {
		if _, ok := out[r.ID]; ok || r.Trigger != domain.RuleTopic {
			continue
		}
		best := ruleTopicMin
		for _, topic := range r.Topics {
			for _, part := range parts {
				if v := vectors.closeness(part, topic); v >= best {
					best, out[r.ID] = v, topic
				}
			}
		}
	}
	return out
}

// SimilarRules returns those of others that say about the same as r.
func (s *Service) SimilarRules(ctx context.Context, r domain.RuleSettings, others []domain.DevRule) []domain.DevRule {
	out := []domain.DevRule{}
	text := func(v domain.RuleSettings) string { return truncateUTF8(v.Title+"\n"+v.Body, 1200) }
	texts := []string{text(r)}
	for _, o := range others {
		texts = append(texts, text(o.RuleSettings))
	}
	vectors := s.ruleVectors(ctx, purposeRuleMatch, texts)
	for _, o := range others {
		if ruleTitleKey(o.Title) == ruleTitleKey(r.Title) || vectors != nil && vectors.closeness(texts[0], text(o.RuleSettings)) >= ruleSimilarMin {
			out = append(out, o)
		}
	}
	return out
}

// mentions reports whether a text contains a phrase, both in lower case. Where
// the phrase begins or ends with an ASCII letter or digit it must be a word of
// its own there: "ci" is not in "special".
func mentions(text, phrase string) bool {
	word := func(s string, i int) bool {
		return i >= 0 && i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= '0' && s[i] <= '9')
	}
	for from := 0; phrase != ""; {
		i := strings.Index(text[from:], phrase)
		if i < 0 {
			return false
		}
		at, end := from+i, from+i+len(phrase)
		if !(word(phrase, 0) && word(text, at-1)) && !(word(phrase, len(phrase)-1) && word(text, end)) {
			return true
		}
		from = at + 1
	}
	return false
}

func ruleTitleKey(title string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, title)
}

type ruleVectorSet map[string][]float32

// closeness places the similarity of a and b between that of unrelated texts
// (0) and that of a text with itself (1).
func (v ruleVectorSet) closeness(a, b string) float64 {
	base := 0.0
	for _, other := range ruleBaseline {
		base += dot(v[a], v[other])
	}
	base /= float64(len(ruleBaseline))
	if base >= 1 {
		return 0
	}
	return (dot(v[a], v[b]) - base) / (1 - base)
}

// ruleVectors embeds texts and the baseline, reusing what it embedded before.
// It is nil when there is no embedding service or it does not answer in time.
func (s *Service) ruleVectors(ctx context.Context, purpose string, texts []string) ruleVectorSet {
	cfg := s.embeddingConfig(ctx)
	if !cfg.enabled() {
		return nil
	}
	cfg.purpose = purpose
	s.embedMu.Lock()
	down := time.Now().Before(s.embedDownUntil)
	s.embedMu.Unlock()
	out := ruleVectorSet{}
	var missing []string
	for _, text := range slices.Concat(texts, ruleBaseline) {
		if _, seen := out[text]; seen {
			continue
		}
		vec, ok := s.ruleVectorCache.get(queryEmbedCacheKey(cfg, text))
		out[text] = vec
		if !ok {
			missing = append(missing, text)
		}
	}
	if len(missing) == 0 {
		return out
	}
	if down {
		return nil
	}
	ctx, cancel := context.WithTimeout(startOperation(ctx), ruleTopicTTL)
	defer cancel()
	// What did come back is kept, so that the next time less is missing.
	vectors, _, err := embedInputs(ctx, cfg, missing, "query", false)
	for i, text := range missing {
		if vectors[i] == nil {
			continue
		}
		out[text] = vectors[i]
		s.ruleVectorCache.put(queryEmbedCacheKey(cfg, text), vectors[i])
	}
	if err != nil {
		slog.Warn("matching rules or memories: embedding failed, matching by words", "err", err)
		return nil
	}
	return out
}

// taskParts is the task and, when it is longer than a sentence, its sentences:
// one of them may be what a rule is about.
func taskParts(task string) []string {
	parts := []string{truncateUTF8(task, 2000)}
	sentences := strings.FieldsFunc(task, func(r rune) bool { return strings.ContainsRune("\n。！？；!?;", r) })
	if len(sentences) > 1 {
		for _, sentence := range sentences {
			if sentence = strings.TrimSpace(sentence); utf8.RuneCountInString(sentence) >= 4 && len(parts) <= 8 {
				parts = append(parts, truncateUTF8(sentence, 500))
			}
		}
	}
	return parts
}

func wordSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, token := range codeTokens(text) {
		out[token] = true
	}
	return out
}

func wordShare(topic string, words map[string]bool) float64 {
	tokens := codeTokens(topic)
	if len(tokens) == 0 {
		return 0
	}
	found := 0
	for _, token := range tokens {
		if words[token] {
			found++
		}
	}
	return float64(found) / float64(len(tokens))
}

var ruleRank = map[string]int{domain.RuleUser: 0, domain.RuleProject: 1, domain.RuleTeam: 2, domain.RuleOrg: 3}

// SelectRules picks the rules that go with a task, in the order an agent should
// read them: those for every task first, then those that must be followed, then
// the most specific ones.
func SelectRules(rules []domain.DevRule, task RuleTask) []RuleMatch {
	var always, picked []RuleMatch
	lower := strings.ToLower(task.Text)
	for _, r := range rules {
		m := RuleMatch{Rule: r, Reason: r.Trigger, Given: task.Given != nil && task.Given(r)}
		switch {
		case slices.Contains(task.IDs, r.ID):
			m.Reason, m.Full, m.Given = domain.RuleManual, true, false
			picked = append(picked, m)
		case r.Trigger == domain.RuleAlways:
			always = append(always, m)
		case r.Trigger == domain.RuleFiles:
			if m.Detail = matchRuleFiles(r.Paths, task.Files); m.Detail != "" {
				picked = append(picked, m)
			}
		case r.Trigger == domain.RuleTopic:
			if topic, ok := task.Topics[r.ID]; ok {
				m.Detail = topic
				picked = append(picked, m)
			}
		case r.Trigger == domain.RuleManual:
			if lower != "" && (mentions(lower, strings.ToLower(r.Title)) || strings.Contains(lower, r.ID)) {
				picked = append(picked, m)
			}
		}
	}
	if task.Asked {
		fitRules(always, askedAlwaysTokens, len(always))
		fitRules(picked, askedTaskTokens, askedTaskMax)
	} else {
		fitRules(always, RuleAlwaysTokens, len(always))
		fitRules(picked, ruleTaskTokens, ruleTaskMax)
	}
	return append(always, picked...)
}

// fitRules sorts matches and marks the ones there is room for. The first one
// always fits, however long it is.
func fitRules(matches []RuleMatch, budget, limit int) {
	slices.SortStableFunc(matches, func(a, b RuleMatch) int {
		if a.Rule.Must != b.Rule.Must {
			if a.Rule.Must {
				return -1
			}
			return 1
		}
		return ruleRank[a.Rule.Scope] - ruleRank[b.Rule.Scope]
	})
	used, count := 0, 0
	for i := range matches {
		m := &matches[i]
		if m.Given || m.Full {
			continue
		}
		cost := RuleTokens(m.Rule.RuleSettings)
		if count < limit && (count == 0 || used+cost <= budget) {
			m.Full = true
			used, count = used+cost, count+1
		}
	}
}

// RuleTokens estimates what a rule costs in an agent's context.
func RuleTokens(r domain.RuleSettings) int {
	ascii, other := 0, 0
	for _, c := range r.Title + r.Body + r.Reason {
		if c < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
	}
	return 12 + ascii/4 + other*3/4
}

var ruleScopeNames = map[string]string{domain.RuleOrg: "company", domain.RuleTeam: "team", domain.RuleProject: "project", domain.RuleUser: "personal"}

// RuleScopeName says in the text for agents whose rules those of a scope are.
func RuleScopeName(scope string) string { return ruleScopeNames[scope] }

func ruleLevel(r domain.DevRule) string {
	if r.Must {
		return "must"
	}
	return "should"
}

// RenderRules writes the matches out for an agent, empty when there are none.
// named are rules that only apply when somebody asks for them.
func RenderRules(matches []RuleMatch, named []domain.DevRule) string {
	if len(matches) == 0 && len(named) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<development_rules>\n")
	if slices.ContainsFunc(matches, func(m RuleMatch) bool { return !m.Given }) {
		b.WriteString("Rules the user, their team or company set for this work. Follow every [must] rule; if one conflicts with what the user asks for, tell the user. [should] rules are recommended: where they disagree, the more specific one wins, in the order personal, project, team, company. A rule that says what it is for does not apply to anything else.\n")
	}
	line := func(r domain.DevRule) string {
		return fmt.Sprintf("- [%s] %s (%s)\n", ruleLevel(r), r.Title, r.ID)
	}
	var given, left string
	for _, m := range matches {
		r := m.Rule
		switch {
		case m.Full:
			fmt.Fprintf(&b, "\n[%s] %s (%s, %s", ruleLevel(r), r.Title, r.ID, ruleScopeNames[r.Scope])
			switch m.Reason {
			case domain.RuleFiles:
				fmt.Fprintf(&b, "; for the files %s", strings.Join(r.Paths, ", "))
			case domain.RuleTopic:
				fmt.Fprintf(&b, "; for tasks about %s", strings.Join(r.Topics, ", "))
			}
			b.WriteString(")\n")
			if r.Body != "" && r.Body != r.Title {
				b.WriteString(r.Body + "\n")
			}
			if r.Reason != "" {
				b.WriteString("Why: " + r.Reason + "\n")
			}
		case m.Given:
			given += line(r)
		default:
			left += line(r)
		}
	}
	if given != "" {
		b.WriteString("\nThese still apply. You got their text earlier in this session; if you no longer have it, read it with load_rules, passing their IDs:\n" + given)
	}
	if left != "" {
		b.WriteString("\nThese apply as well. Read them with load_rules, passing their IDs:\n" + left)
	}
	if len(named) > 0 {
		b.WriteString("\nUse these only when the user asks for them, and read them with load_rules first:\n")
		for _, r := range named {
			b.WriteString(line(r))
		}
	}
	b.WriteString("</development_rules>")
	return b.String()
}

// maxListedRules is how many rules ListRules names.
const maxListedRules = 100

// ListRules names the rules in force for an agent that looks for one to change
// or turn off, the ones it may change first.
func ListRules(rules []domain.DevRule) string {
	if len(rules) == 0 {
		return ""
	}
	var b strings.Builder
	left := maxListedRules
	list := func(intro string, own bool) {
		first := true
		for _, r := range rules {
			if own != (r.UserID != "") || left == 0 {
				continue
			}
			if first {
				b.WriteString("\n" + intro + "\n")
				first = false
			}
			fmt.Fprintf(&b, "- [%s] %s (%s, %s)\n", ruleLevel(r), r.Title, r.ID, ruleScopeNames[r.Scope])
			left--
		}
	}
	b.WriteString("<development_rules>")
	list("The user's own rules. To change one, pass its ID to save_rule, and to turn one off, enabled false as well:", true)
	list("These apply to other people as well and can only be changed in the BCE console:", false)
	if more := len(rules) - maxListedRules; more > 0 {
		fmt.Fprintf(&b, "%d more are on the Rules page of the BCE console.\n", more)
	}
	b.WriteString("</development_rules>")
	return b.String()
}

type ruleTextKey struct{}

// WithRules hands EnhancePrompt the rules the rewritten prompt has to respect.
func WithRules(ctx context.Context, text string) context.Context {
	return context.WithValue(ctx, ruleTextKey{}, text)
}

func rulesFrom(ctx context.Context) string {
	text, _ := ctx.Value(ruleTextKey{}).(string)
	return text
}

// ---- paths ----

// matchRuleFiles returns the first file one of the patterns matches.
func matchRuleFiles(patterns, files []string) string {
	for _, file := range files {
		for _, pattern := range patterns {
			if MatchRulePath(pattern, file) {
				return file
			}
		}
	}
	return ""
}

// MatchRulePath matches a path relative to the project against a glob: * stays
// within a folder, ** spans folders, {a,b} lists alternatives, a pattern
// without a slash matches the name in any folder and one that ends in a slash
// everything in that folder. Of an absolute path any trailing part may match,
// because the project's own folder is not known.
func MatchRulePath(pattern, file string) bool {
	file = strings.ReplaceAll(file, `\`, "/")
	absolute := strings.HasPrefix(file, "/") || len(file) > 2 && file[1] == ':'
	parts := strings.Split(strings.TrimPrefix(strings.TrimPrefix(file, "./"), "/"), "/")
	for _, p := range expandBraces(pattern, 0) {
		p = strings.TrimPrefix(strings.TrimPrefix(strings.ReplaceAll(p, `\`, "/"), "./"), "/")
		if strings.HasSuffix(p, "/") {
			p += "**"
		}
		if !strings.Contains(p, "/") {
			p = "**/" + p
		}
		segments := strings.Split(p, "/")
		if matchSegments(segments, parts) {
			return true
		}
		for i := 1; absolute && i < len(parts); i++ {
			if matchSegments(segments, parts[i:]) {
				return true
			}
		}
	}
	return false
}

// ValidRulePath reports whether the pattern can match anything.
func ValidRulePath(pattern string) bool {
	if strings.TrimSpace(pattern) == "" || strings.Count(pattern, "**") > 4 || len(expandBraces(pattern, 0)) > maxBraceChoices {
		return false
	}
	for _, p := range expandBraces(pattern, 0) {
		if _, err := path.Match(p, ""); err != nil {
			return false
		}
	}
	return true
}

func matchSegments(pattern, parts []string) bool {
	// fits[i] tells whether the pattern so far matches the first i parts.
	fits := make([]bool, len(parts)+1)
	fits[0] = true
	for at, segment := range pattern {
		next := make([]bool, len(parts)+1)
		for i := range next {
			switch {
			case segment == "**":
				next[i] = fits[i] || i > 0 && next[i-1]
			case i > 0 && fits[i-1]:
				ok, err := path.Match(segment, parts[i-1])
				next[i] = err == nil && ok
			}
		}
		if segment == "**" && at == len(pattern)-1 {
			// "folder/**" is what is in the folder, not the folder itself.
			for i := len(next) - 1; i >= 0; i-- {
				next[i] = i > 0 && next[i-1]
			}
		}
		fits = next
	}
	return fits[len(parts)]
}

// maxBraceChoices bounds what the groups of one pattern multiply to.
const maxBraceChoices = 64

// expandBraces resolves the {a,b} groups of a pattern, up to three of them.
func expandBraces(pattern string, depth int) []string {
	open := strings.IndexByte(pattern, '{')
	if open < 0 || depth == 3 {
		return []string{pattern}
	}
	end := strings.IndexByte(pattern[open:], '}')
	if end < 0 {
		return []string{pattern}
	}
	var out []string
	for _, choice := range strings.Split(pattern[open+1:open+end], ",") {
		out = append(out, expandBraces(pattern[:open]+strings.TrimSpace(choice)+pattern[open+end+1:], depth+1)...)
	}
	return out
}

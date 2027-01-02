package indexer

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linqiu919/better-context-engine/internal/domain"
	"github.com/linqiu919/better-context-engine/internal/identity"
	"github.com/linqiu919/better-context-engine/internal/store"
)

// The model call log: postJSONWithClient records every request it sends, and
// one writer stores the records in batches. Recording changes nothing about
// the request. When the database cannot keep up, callers wait instead of
// losing records; when it fails, the records are counted as missing and
// searches go on.

// Kinds and purposes of model calls.
const (
	callEmbedding = "embedding"
	callRerank    = "rerank"
	callLLM       = "llm"

	purposeQuery      = "query_embedding"
	purposeCode       = "code_embedding"
	purposeRerank     = "rerank"
	purposeEnhance    = "enhance"
	purposeExpand     = "expand"
	purposeDecompose  = "decompose"
	purposeSummary    = "summary"
	purposeRuleMatch  = "rule_match"
	purposeRuleImport = "rule_import"
	purposeMemory     = "memory_match"
	purposeOrganize   = "memory_organize"
	purposeTest       = "model_test"
)

// CallKinds are the values of domain.ModelCall.Kind.
var CallKinds = []string{callEmbedding, callRerank, callLLM}

// Settings of the call log.
const (
	// CallLogContentKey is "true" to store what was sent and answered. Unset,
	// as after an upgrade, only the calls themselves are stored.
	CallLogContentKey = "model_log_content"
	// CallLogCodeKey is "full" to store code as sent instead of references.
	CallLogCodeKey        = "model_log_code"
	CallLogCodeFull       = "full"
	CallLogDaysKey        = "model_log_days"
	CallLogContentDaysKey = "model_log_content_days"
	// Records that could not be stored, and when that last happened.
	CallLogMissingKey   = "model_log_missing"
	CallLogMissingAtKey = "model_log_missing_at"

	callLogDays        = 180
	callLogContentDays = 30
)

const (
	callBatch = 200
	// callFlushEvery is also how much a power failure can lose.
	callFlushEvery   = time.Second
	callWriteTimeout = 10 * time.Second
	// callWriteFor is how long a batch is tried again: longer than a restart
	// of the database takes.
	callWriteFor = time.Minute
	// Records waiting to be stored, before callers have to wait.
	callQueueMax   = 5000
	callQueueBytes = 32 << 20
	// callUsageBytes of the end of an answer are searched for token counts.
	callUsageBytes  = 4 << 10
	callAnswerBytes = 256 << 10
)

// CallLogRetention resolves how long calls and their contents are kept.
func CallLogRetention(values map[string]string) (calls, contents time.Duration) {
	days := func(key string, fallback int) int {
		if n, err := strconv.Atoi(values[key]); err == nil && n > 0 {
			return n
		}
		return fallback
	}
	kept := days(CallLogDaysKey, callLogDays)
	const day = 24 * time.Hour
	return time.Duration(kept) * day, time.Duration(min(kept, days(CallLogContentDaysKey, callLogContentDays))) * day
}

// ---- who a call is for ----

// Operation ties the model calls of one search, enhancement or indexing pass
// together.
type Operation struct {
	id, user, project string
	test              bool
	parent            *Operation
	mu                sync.Mutex
	shared            []string
}

// NewOperation starts an operation; an empty userID means background work.
func NewOperation(userID, project string) *Operation {
	return &Operation{id: identity.NewID("op"), user: userID, project: ClipName(project)}
}

// Share notes that userID also gets the result, because an identical request
// was already under way. Calls stored by then stay as they are.
func (o *Operation) Share(userID string) {
	if o == nil || userID == "" || userID == o.user {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !slices.Contains(o.shared, userID) {
		o.shared = append(o.shared, userID)
	}
}

// part is a piece of the operation that can be shared on its own.
func (o *Operation) part() *Operation {
	if o == nil {
		return nil
	}
	return &Operation{id: o.id, user: o.user, project: o.project, test: o.test, parent: o}
}

func (o *Operation) userID() string {
	if o == nil {
		return ""
	}
	return o.user
}

func (o *Operation) projectName() string {
	if o == nil {
		return ""
	}
	return o.project
}

func (o *Operation) sharedWith() []string {
	var out []string
	for ; o != nil; o = o.parent {
		o.mu.Lock()
		out = append(out, o.shared...)
		o.mu.Unlock()
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type (
	operationKey   struct{}
	callProjectKey struct{}
	callCodeKey    struct{}
)

// WithOperation attributes the model calls under ctx to o.
func WithOperation(ctx context.Context, o *Operation) context.Context {
	return context.WithValue(ctx, operationKey{}, o)
}

// WithCallProject names the project that operations started under ctx work on.
func WithCallProject(ctx context.Context, project string) context.Context {
	return context.WithValue(ctx, callProjectKey{}, project)
}

func operationFrom(ctx context.Context) *Operation {
	o, _ := ctx.Value(operationKey{}).(*Operation)
	return o
}

// startOperation begins an operation unless ctx is already part of one.
func startOperation(ctx context.Context) context.Context {
	if operationFrom(ctx) != nil {
		return ctx
	}
	project, _ := ctx.Value(callProjectKey{}).(string)
	return WithOperation(ctx, NewOperation(metricUser(ctx), project))
}

// testOperation marks the calls under ctx as connection tests.
func testOperation(ctx context.Context) context.Context {
	o := operationFrom(startOperation(ctx)).part()
	o.test = true
	return WithOperation(ctx, o)
}

// sentCode is a piece of a request that consists of code, and where the code
// is from.
type sentCode struct {
	text string
	refs []domain.CodeRef
}

func withSentCode(ctx context.Context, code []sentCode) context.Context {
	return context.WithValue(ctx, callCodeKey{}, code)
}

func chunkRef(path string, c domain.Chunk) domain.CodeRef {
	return domain.CodeRef{Path: logicalPath(path), StartLine: c.StartLine, EndLine: c.EndLine, Hash: c.ContentHash}
}

// ---- recording ----

// callMeta describes a request to the call log. attempt counts from 1; 0 is a
// first attempt too.
type callMeta struct {
	log                  *callLog
	kind, purpose, model string
	attempt, items       int
	// dims is the width of the vectors in the decoded answer.
	dims func() int
	// auth puts the API key into the headers, nil for a Bearer token.
	auth func(http.Header, string)
}

// callRecord is one request on its way to the log.
type callRecord struct {
	log     *callLog
	call    domain.ModelCall
	op      *Operation
	dims    func() int
	key     string
	started time.Time
	gone    <-chan struct{} // closed when nobody waits for the request

	keep, fullCode bool // keep the content, with the code in full
	sent           []byte
	code           []sentCode
	head, tail     []byte
	answer         []byte
	cut            bool // answer is not complete
}

// begin is nil, which records nothing, when there is no log.
func (m callMeta) begin(ctx context.Context, address, key string, sent []byte) *callRecord {
	if m.log == nil {
		return nil
	}
	op := operationFrom(ctx)
	if op == nil {
		op = operationFrom(startOperation(ctx))
	}
	purpose := m.purpose
	if op.test {
		purpose = purposeTest
	}
	host := ""
	if u, err := url.Parse(address); err == nil {
		host = u.Host
	}
	r := &callRecord{log: m.log, op: op, dims: m.dims, key: key, started: time.Now(), gone: ctx.Done(), call: domain.ModelCall{
		ID: identity.NewID("req"), OperationID: op.id, Attempt: max(1, m.attempt), Kind: m.kind, Purpose: purpose,
		Model: m.model, Host: host, UserID: op.user, Project: op.project, Items: m.items,
	}}
	r.call.CreatedAt = r.started.Truncate(time.Microsecond)
	if values := m.log.settings(ctx); values[CallLogContentKey] == "true" {
		r.keep, r.fullCode = true, values[CallLogCodeKey] == CallLogCodeFull
		r.sent = sent
		r.code, _ = ctx.Value(callCodeKey{}).([]sentCode)
	}
	m.log.mu.Lock()
	defer m.log.mu.Unlock()
	if m.log.active == nil {
		m.log.active = map[*callRecord]domain.ModelCall{}
	}
	m.log.active[r] = r.call
	return r
}

// Write sees the answer while it is decoded and keeps what the log needs: the
// ends, for the token counts, and the text unless it is made of vectors.
func (r *callRecord) Write(p []byte) (int, error) {
	r.head = append(r.head, p[:min(len(p), callUsageBytes-len(r.head))]...)
	if len(p) >= callUsageBytes {
		r.tail = append(r.tail[:0], p[len(p)-callUsageBytes:]...)
	} else {
		r.tail = append(r.tail[max(0, len(r.tail)+len(p)-callUsageBytes):], p...)
	}
	if r.keep && r.call.Kind != callEmbedding {
		n := min(len(p), callAnswerBytes-len(r.answer))
		r.answer = append(r.answer, p[:n]...)
		r.cut = r.cut || n < len(p)
	}
	return len(p), nil
}

// refused keeps the body of an error answer.
func (r *callRecord) refused(body []byte) {
	if r != nil && r.keep {
		r.answer = body
	}
}

// finish queues the record. err is what the caller gets.
func (r *callRecord) finish(status int, err error) {
	if r == nil {
		return
	}
	r.call.DurationMS = time.Since(r.started).Milliseconds()
	r.call.HTTPStatus = status
	answer := r.tail
	if r.call.InputTokens, r.call.OutputTokens, r.call.ReasoningTokens, r.call.CachedTokens = tokenUsage(answer); r.call.InputTokens == 0 && r.call.OutputTokens == 0 {
		answer = r.head
		r.call.InputTokens, r.call.OutputTokens, r.call.ReasoningTokens, r.call.CachedTokens = tokenUsage(answer)
	}
	if isOpenRouter(r.call.Host) {
		r.call.Cost = openRouterCost(answer)
	}
	r.call.Status, r.call.Error = callOutcome(err)
	if err == nil && r.dims != nil {
		r.call.Dimensions = r.dims()
	}
	r.log.add(r)
}

func callOutcome(err error) (status, message string) {
	if err == nil {
		return domain.ModelCallOK, ""
	}
	var refused *modelHTTPError
	var transport *url.Error
	switch {
	case errors.As(err, &refused):
		_, text := errorTexts(refused.Body)
		message = strings.TrimSpace(refused.Status + " " + strings.Join(strings.Fields(text), " "))
	case errors.As(err, &transport):
		message = transport.Err.Error() // without the address
	default:
		message = err.Error()
	}
	message = truncateRunes(message, 300)
	var slow interface{ Timeout() bool }
	switch {
	case isRateLimited(err):
		status = domain.ModelCallRateLimited
	case errors.Is(err, context.Canceled):
		status = domain.ModelCallCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &slow) && slow.Timeout():
		status = domain.ModelCallTimeout
	default:
		status = domain.ModelCallFailed
	}
	return status, message
}

var tokenRE = regexp.MustCompile(`"(prompt_tokens|input_tokens|prompt_eval_count|completion_tokens|output_tokens|eval_count|total_tokens|reasoning_tokens|thinking_tokens|promptTokenCount|candidatesTokenCount|thoughtsTokenCount|totalTokenCount|cached_tokens|prompt_cache_hit_tokens|cachedContentTokenCount|cache_read_input_tokens|cache_creation_input_tokens)"\s*:\s*(\d+)`)

// tokenUsage reads the token counts every provider dialect puts next to its
// result. Embedding and rerank services often report only a total. reasoning
// is the part of output spent on thinking, which Gemini counts next to it.
// cached is the part of input read from a cache; Claude counts that, and what
// it writes to the cache, next to its input.
func tokenUsage(answer []byte) (input, output, reasoning, cached int) {
	total, apart, read, written := 0, 0, 0, 0
	for _, m := range tokenRE.FindAllSubmatch(answer, -1) {
		n, _ := strconv.Atoi(string(m[2]))
		if n == 0 {
			continue // some relays add the names of the other dialect with zeros
		}
		switch string(m[1]) {
		case "prompt_tokens", "input_tokens", "prompt_eval_count", "promptTokenCount":
			input = n
		case "total_tokens", "totalTokenCount":
			total = n
		case "reasoning_tokens", "thinking_tokens":
			reasoning = n
		case "thoughtsTokenCount":
			reasoning, apart = n, n
		case "cached_tokens", "prompt_cache_hit_tokens", "cachedContentTokenCount":
			cached = n
		case "cache_read_input_tokens":
			read = n
		case "cache_creation_input_tokens":
			written = n
		default:
			output = n
		}
	}
	output += apart
	input += read + written
	return cmp.Or(input, max(0, total-output)), output, reasoning, cmp.Or(read, cached)
}

var (
	costRE     = regexp.MustCompile(`"cost"\s*:\s*(\d[\d.eE+-]*)`)
	upstreamRE = regexp.MustCompile(`"upstream_inference_cost"\s*:\s*(\d[\d.eE+-]*)`)
	ownKeyRE   = regexp.MustCompile(`"is_byok"\s*:\s*true`)
)

// openRouterCost reads what OpenRouter charged in US dollars. For a request with
// the account's own provider key that is only the fee, so what the provider
// charged is added. Other services do not return money, or not in which currency.
func openRouterCost(answer []byte) *float64 {
	read := func(re *regexp.Regexp) (float64, bool) {
		m := re.FindSubmatch(answer)
		if m == nil {
			return 0, false
		}
		n, err := strconv.ParseFloat(string(m[1]), 64)
		return n, err == nil
	}
	cost, ok := read(costRE)
	if !ok {
		return nil
	}
	if ownKeyRE.Match(answer) {
		upstream, _ := read(upstreamRE)
		cost += upstream
	}
	return &cost
}

// ---- writing ----

type callLog struct {
	store  store.Store
	values func(context.Context) map[string]string // the live settings

	mu      sync.Mutex
	pending []*callRecord
	held    int           // records queued or being written
	bytes   int           // what they take
	room    chan struct{} // closed when records were written
	started bool
	closed  bool
	failing bool // the last batch could not be stored
	missing int  // not stored, and not yet counted in the settings
	// Requests without an answer yet.
	active map[*callRecord]domain.ModelCall

	wake chan struct{} // there is something to write
	full chan struct{} // there is a whole batch
	stop chan struct{}
	done chan struct{}
}

func newCallLog(st store.Store, values func(context.Context) map[string]string) *callLog {
	return &callLog{store: st, values: values, room: make(chan struct{}), wake: make(chan struct{}, 1), full: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
}

func (l *callLog) settings(ctx context.Context) map[string]string {
	// Never a trial's settings, which may be anything.
	return l.values(context.WithValue(ctx, trialSettingsKey{}, nil))
}

func (r *callRecord) size() int {
	n := 1024 + len(r.answer)
	if r.keep {
		n += 2 * len(r.sent) // the code it refers to is about as large
	}
	return n
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// add queues a record. A full queue holds the request up, unless the database
// does not take records anyway or the request is over: then the record is lost.
func (l *callLog) add(r *callRecord) {
	size := r.size()
	l.mu.Lock()
	lost := false
	for !l.closed && !lost && l.held > 0 && (l.held >= callQueueMax || l.bytes+size > callQueueBytes) {
		if l.failing {
			lost = true
			break
		}
		room := l.room
		l.mu.Unlock()
		select {
		case <-room:
		case <-r.gone:
			lost = true
		}
		l.mu.Lock()
	}
	delete(l.active, r)
	if lost && !l.closed {
		l.missing++
		l.mu.Unlock()
		return
	}
	if l.closed { // close recorded it as interrupted
		l.mu.Unlock()
		return
	}
	l.queue(r, size)
	batch := len(l.pending) >= callBatch || l.bytes > callQueueBytes/2
	l.mu.Unlock()
	signal(l.wake)
	if batch {
		signal(l.full)
	}
}

func (l *callLog) queue(r *callRecord, size int) {
	if !l.started {
		l.started = true
		go l.run()
	}
	l.pending = append(l.pending, r)
	l.held++
	l.bytes += size
}

func (l *callLog) run() {
	defer close(l.done)
	timer := time.NewTimer(callFlushEvery)
	defer timer.Stop()
	for {
		select {
		case <-l.wake:
		case <-l.stop:
		}
		timer.Reset(callFlushEvery)
		select {
		case <-timer.C:
		case <-l.full:
		case <-l.stop:
		}
		for l.writeBatch() {
		}
		l.mu.Lock()
		finished := l.closed && len(l.pending) == 0
		l.mu.Unlock()
		if finished {
			return
		}
	}
}

// writeBatch stores the oldest records; false means there were none.
func (l *callLog) writeBatch() bool {
	l.mu.Lock()
	batch := l.pending[:min(len(l.pending), callBatch)]
	l.pending = l.pending[len(batch):]
	if len(l.pending) == 0 {
		l.pending = nil
	}
	l.mu.Unlock()
	if len(batch) == 0 {
		return false
	}
	calls, size := make([]domain.ModelCall, len(batch)), 0
	for i, r := range batch {
		size += r.size()
		calls[i] = r.finished()
	}
	err := l.write(calls)
	l.mu.Lock()
	if l.failing = err != nil; l.failing {
		l.missing += len(calls)
	}
	missing := l.missing
	l.held -= len(batch)
	l.bytes -= size
	close(l.room)
	l.room = make(chan struct{})
	l.mu.Unlock()
	if err != nil {
		slog.Error("model call log: records lost", "count", len(calls), "error", err)
	} else if missing > 0 {
		l.countMissing(missing)
	}
	return true
}

func (l *callLog) write(calls []domain.ModelCall) (err error) {
	for start := time.Now(); ; time.Sleep(callFlushEvery) {
		ctx, cancel := context.WithTimeout(context.Background(), callWriteTimeout)
		err = l.store.RecordModelCalls(ctx, calls)
		cancel()
		if err == nil || time.Since(start) > callWriteFor {
			return err
		}
	}
}

// countMissing adds lost records to the settings, where administrators see
// them, once the database works again.
func (l *callLog) countMissing(n int) {
	ctx, cancel := context.WithTimeout(context.Background(), callWriteTimeout)
	defer cancel()
	values, err := l.store.GetSettings(ctx)
	if err != nil {
		return
	}
	before, _ := strconv.Atoi(values[CallLogMissingKey])
	if l.store.SetSettings(ctx, map[string]string{CallLogMissingKey: strconv.Itoa(before + n), CallLogMissingAtKey: time.Now().UTC().Format(time.RFC3339)}) != nil {
		return
	}
	l.mu.Lock()
	l.missing -= n
	l.mu.Unlock()
}

// close stores what is queued, and the requests still under way as interrupted.
func (l *callLog) close(ctx context.Context) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	for r, call := range l.active {
		call.Status, call.Error = domain.ModelCallCanceled, "BCE stopped before the answer arrived"
		call.DurationMS = time.Since(r.started).Milliseconds()
		cut := &callRecord{log: l, call: call, op: r.op, key: r.key}
		l.queue(cut, cut.size())
	}
	l.active = nil
	l.closed = true
	started := l.started
	close(l.stop)
	l.mu.Unlock()
	if !started {
		return
	}
	select {
	case <-l.done:
	case <-ctx.Done():
	}
}

// ReloadCallLogSettings makes changed settings of the call log count at once.
// They do not affect results, so no other cache has to go.
func (s *Service) ReloadCallLogSettings() {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.settingsExp = time.Time{}
}

// UnsavedModelCalls is how many calls are missing from the log on top of the
// number in the settings.
func (s *Service) UnsavedModelCalls() int {
	s.calls.mu.Lock()
	defer s.calls.mu.Unlock()
	return s.calls.missing
}

// finished completes the record as it is stored.
func (r *callRecord) finished() domain.ModelCall {
	c := r.call
	c.SharedWith = slices.DeleteFunc(r.op.sharedWith(), func(id string) bool { return id == c.UserID })
	hide := &secretFilter{key: r.key}
	c.Error = hide.text(c.Error)
	for _, field := range []*string{&c.Model, &c.Project, &c.Error} {
		*field = storableText(*field)
	}
	if r.keep {
		c.Content = r.content()
	}
	return c
}

// storableText drops what Postgres refuses in text.
func storableText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

func isJSON(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && (raw[0] == '{' || raw[0] == '[')
}

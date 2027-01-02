package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// errEmbedCooling is returned without calling the provider while every
// configured key waits out a rate limit longer than embedPatience.
var errEmbedCooling = errors.New("embedding provider rate limited; waiting for the cooldown")

const (
	// Document requests in flight per API key: where it starts, and the most
	// it grows to while the provider keeps up.
	embedLimitStart = 12
	embedLimitMax   = 64
	// Background work keeps one in this many of its slots while a search waits
	// for its own vectors.
	embedYieldShare = 4
	// Pause after a refusal; doubles while the key keeps being refused.
	embedPauseBase = time.Second
	embedPauseMax  = 5 * time.Minute
	// Requests wait in line through pauses up to this long. Past it workers
	// give up and leave the rest to the backfill, instead of holding file
	// contents in memory for minutes.
	embedPatience = 30 * time.Second
	// Tries of one refused document batch before its worker moves on.
	embedMaxTries = 8
)

// modelHTTPError is a non-2xx answer of a model server.
type modelHTTPError struct {
	StatusCode int
	Status     string
	Body       string
	RetryAfter time.Duration // 0 when the server did not say
}

func (e *modelHTTPError) Error() string {
	return fmt.Sprintf("model server %s: %s", e.Status, e.Body)
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil {
		return max(0, min(time.Duration(min(seconds, 3600))*time.Second, embedPauseMax))
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, min(time.Until(at), embedPauseMax))
	}
	return 0
}

// isRateLimited reports whether err means "try again later", from the provider
// or from our own cooldown. Some gateways wrap a rate limit in another status,
// so the body counts too.
func isRateLimited(err error) bool {
	if errors.Is(err, errEmbedCooling) {
		return true
	}
	var status *modelHTTPError
	if !errors.As(err, &status) {
		return false
	}
	if status.StatusCode == http.StatusTooManyRequests {
		return true
	}
	body := strings.ToLower(status.Body)
	return strings.Contains(body, "rate limit") || strings.Contains(body, "rate_limit") || strings.Contains(body, "too many requests")
}

// isOverloaded reports a provider that failed under load without naming a rate
// limit: a server error or a timeout.
func isOverloaded(err error) bool {
	var status *modelHTTPError
	if errors.As(err, &status) {
		return status.StatusCode >= 500
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// isConnectionError reports that no complete answer arrived.
func isConnectionError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF)
}

// isInputTooLong reports whether the provider refused a request for its size,
// which a smaller batch or a shorter text can fix.
func isInputTooLong(err error) bool {
	var status *modelHTTPError
	if !errors.As(err, &status) || isRateLimited(err) {
		return false
	}
	switch status.StatusCode {
	case http.StatusRequestEntityTooLarge:
		return true
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
	default:
		return false
	}
	body := strings.ToLower(status.Body)
	for _, hint := range []string{
		"20015", // SiliconFlow: input exceeds the model's token limit
		"too long", "too large", "too many tokens", "token limit",
		"context length", "context_length", "maximum input", "max input",
	} {
		if strings.Contains(body, hint) {
			return true
		}
	}
	return false
}

// embedLimiter decides how many document embedding requests run at once,
// across all background workers. The limit adapts per API key, because each key
// usually has a quota of its own: it grows while requests succeed, and halves
// after a rate limit, a server error or a timeout, which also pause the key
// briefly. Searches (the query vector and the inline backfill) are counted but
// never wait in line, and background work slows down while one waits for its
// vectors. All methods accept a nil receiver (trial and connection-test
// configurations).
type embedLimiter struct {
	mu      sync.Mutex
	keys    map[string]*embedKeyState
	waiters []chan struct{}
	// searches embedding their candidates now
	searches int
}

type embedKeyState struct {
	limit    int
	inflight int
	streak   int  // successes since the limit last grew
	cut      bool // was limited before, so grow slowly
	cutAt    time.Time
	until    time.Time // paused until then
	strikes  int       // refusals in a row
}

// embedGrant is the permission to send one request.
type embedGrant struct {
	key     string
	state   *embedKeyState
	started time.Time
	search  bool
}

func (l *embedLimiter) stateLocked(cfg EmbeddingConfig, key string) *embedKeyState {
	id := cfg.URL + "\x00" + key
	state := l.keys[id]
	if state == nil {
		state = &embedKeyState{limit: embedLimitStart}
		if l.keys == nil {
			l.keys = map[string]*embedKeyState{}
		}
		l.keys[id] = state
	}
	return state
}

// pickLocked returns the next key in round-robin order that may send now, or
// how long to wait before asking again.
func (l *embedLimiter) pickLocked(cfg EmbeddingConfig, first string, search bool) (string, *embedKeyState, time.Duration) {
	keys := cfg.APIKeys
	if len(keys) == 0 {
		keys = []string{""}
	}
	now := time.Now()
	offset := max(0, slices.Index(keys, first))
	wait := embedPauseMax
	for i := range keys {
		key := keys[(offset+i)%len(keys)]
		state := l.stateLocked(cfg, key)
		if pause := state.until.Sub(now); pause > 0 {
			wait = min(wait, pause)
			continue
		}
		if search || state.inflight < l.roomLocked(state) {
			return key, state, 0
		}
		wait = min(wait, time.Second) // a finished request wakes us earlier
	}
	if search {
		return first, l.stateLocked(cfg, first), 0
	}
	return "", nil, wait
}

// acquire waits for a free slot. Every grant must be given back with release.
func (l *embedLimiter) acquire(ctx context.Context, cfg EmbeddingConfig, search bool) (embedGrant, error) {
	first := pickAPIKey(cfg.APIKeys)
	if l == nil {
		return embedGrant{key: first}, nil
	}
	for {
		l.mu.Lock()
		key, state, wait := l.pickLocked(cfg, first, search)
		if wait == 0 {
			state.inflight++
			l.mu.Unlock()
			return embedGrant{key: key, state: state, started: time.Now(), search: search}, nil
		}
		if wait > embedPatience {
			l.mu.Unlock()
			return embedGrant{}, errEmbedCooling
		}
		turn := make(chan struct{})
		l.waiters = append(l.waiters, turn)
		l.mu.Unlock()

		// The one-second cap also covers wakeups that went to a waiter with
		// other keys (the settings just changed).
		timer := time.NewTimer(min(wait, time.Second))
		select {
		case <-turn:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		l.mu.Lock()
		if i := slices.Index(l.waiters, turn); i >= 0 {
			l.waiters = slices.Delete(l.waiters, i, i+1)
		} else if ctx.Err() != nil {
			l.wakeLocked(1) // it was our turn; pass it on
		}
		l.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return embedGrant{}, err
		}
	}
}

// roomLocked is how many requests background work may have in flight. It keeps
// a quarter while a search waits, so a stream of first searches cannot stop it.
func (l *embedLimiter) roomLocked(state *embedKeyState) int {
	if l.searches > 0 {
		return max(1, state.limit/embedYieldShare)
	}
	return state.limit
}

// yield makes background work step back for a search until the returned
// function is called.
func (l *embedLimiter) yield() (done func()) {
	if l == nil {
		return func() {}
	}
	l.mu.Lock()
	l.searches++
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.searches--
		free := 0
		for _, state := range l.keys {
			free += max(0, l.roomLocked(state)-state.inflight)
		}
		l.wakeLocked(free)
	}
}

func (l *embedLimiter) wakeLocked(n int) {
	n = max(0, min(n, len(l.waiters)))
	for _, turn := range l.waiters[:n] {
		close(turn)
	}
	l.waiters = slices.Delete(l.waiters, 0, n)
}

// release gives the slot back and adapts the key's limit to the outcome.
// aborted marks requests the caller cancelled, which say nothing about the
// provider.
func (l *embedLimiter) release(cfg EmbeddingConfig, grant embedGrant, err error, aborted bool) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	state, now := grant.state, time.Now()
	busy := state.inflight*2 > state.limit
	state.inflight--
	switch {
	case aborted, now.Before(state.until), grant.started.Before(state.cutAt):
		// Cancelled, or the rest of the burst that caused the last cut.
	case err == nil:
		if grant.search {
			break
		}
		state.strikes = 0
		if !busy {
			break // an idle key does not prove that more would work
		}
		// Double per round trip until the first limit, then one step per
		// round trip.
		state.streak++
		if !state.cut || state.streak >= state.limit {
			state.limit = max(state.limit, min(state.limit+1, embedLimitCap(cfg)))
			state.streak = 0
		}
	case isRateLimited(err), isOverloaded(err):
		pause := min(embedPauseBase<<min(state.strikes, 10), embedPauseMax)
		if !isRateLimited(err) {
			// It may be this one input the provider fails on, so never pause
			// long enough to turn other work away.
			pause = min(pause, embedPatience)
		}
		var status *modelHTTPError
		if errors.As(err, &status) && status.RetryAfter > 0 {
			pause = status.RetryAfter
		}
		state.strikes++
		state.until = now.Add(pause)
		state.lower(now)
		slog.Info("embedding refused: lowering concurrency", "limit", state.limit, "pause", pause.Round(time.Millisecond).String(), "rate_limited", isRateLimited(err))
	}
	if !now.Before(state.until) {
		l.wakeLocked(l.roomLocked(state) - state.inflight)
	}
}

func (s *embedKeyState) lower(now time.Time) {
	s.limit = max(1, s.limit/2)
	s.cut, s.cutAt, s.streak = true, now, 0
}

// embedLimitCap is the highest limit a key may reach here: decoding vectors
// costs CPU, so small machines stop earlier, and a local ollama gains nothing
// from a longer queue.
func embedLimitCap(cfg EmbeddingConfig) int {
	if strings.EqualFold(cfg.Provider, "ollama") {
		return embedLimitStart
	}
	return min(embedLimitMax, 16*runtime.GOMAXPROCS(0))
}

// stalled is how long documents cannot be embedded because every key is paused
// beyond embedPatience; 0 = go ahead (shorter pauses are waited out in line).
func (l *embedLimiter) stalled(cfg EmbeddingConfig) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, _, wait := l.pickLocked(cfg, pickAPIKey(cfg.APIKeys), false); wait > embedPatience {
		return wait
	}
	return 0
}

// reset forgets everything learned; requests in flight finish on the old state.
func (l *embedLimiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keys = nil
	l.wakeLocked(len(l.waiters))
}

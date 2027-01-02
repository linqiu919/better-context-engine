package indexer

import (
	"context"
	"crypto/sha256"
	"slices"
	"sync"
)

// embedShare keeps a document text from being paid for twice: a search embeds
// its best candidates while the background works through the same files. The
// background waits for texts already on their way to the provider, and what
// searches embedded is kept for it to store. A search only waits for other
// searches: the few texts it shares with a background request are not worth
// the time that one may take. The nil share sends everything.
type embedShare struct {
	mu      sync.Mutex
	flights map[string]*embedFlight
	recent  queryLRU[[]float32] // embedded by searches
}

// embedFlight is one text on its way. vec is set before ready closes and stays
// nil when the request failed.
type embedFlight struct {
	ready  chan struct{}
	vec    []float32
	search bool
	op     *Operation // of the request, for the call log
}

func embedShareKey(cfg EmbeddingConfig, text string) string {
	sum := sha256.Sum256([]byte(queryEmbedCacheKey(cfg, text)))
	return string(sum[:])
}

// claim splits texts into those the caller must send and those somebody else
// has or is getting: known vectors go to out, the others to waits, both by
// position. Every text to send must be settled.
func (e *embedShare) claim(op *Operation, keys []string, search bool, out [][]float32, waits []*embedFlight) (send []int, claimed []*embedFlight) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, key := range keys {
		if vec, ok := e.recent.get(key); ok {
			out[i] = slices.Clone(vec)
			continue
		}
		if other := e.flights[key]; other != nil && (other.search || !search) {
			other.op.Share(op.userID())
			waits[i] = other
			continue
		}
		if e.flights == nil {
			e.flights = map[string]*embedFlight{}
		}
		flight := &embedFlight{ready: make(chan struct{}), search: search, op: op}
		e.flights[key] = flight
		send, claimed = append(send, i), append(claimed, flight)
	}
	return send, claimed
}

// settle hands the outcome of claimed texts to whoever waits for them; vectors
// is nil after a failure. keep remembers them for the background.
func (e *embedShare) settle(keys []string, claimed []*embedFlight, vectors [][]float32, keep bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, flight := range claimed {
		key := keys[i]
		if vectors != nil {
			flight.vec = slices.Clone(vectors[i]) // the caller goes on to change its own
			if keep {
				e.recent.put(key, flight.vec)
			}
		}
		if e.flights[key] == flight { // a search may have taken its place
			delete(e.flights, key)
		}
		close(flight.ready)
	}
}

// request calls send, once, with the texts nobody else is embedding (maybe
// none) and collects the rest. missing lists the texts whose other request
// failed.
func (e *embedShare) request(ctx context.Context, cfg EmbeddingConfig, inputs []string, search bool, send func(context.Context, []string) ([][]float32, error)) (out [][]float32, missing []int, err error) {
	if e == nil {
		out, err = send(ctx, inputs)
		return out, nil, err
	}
	keys := make([]string, len(inputs))
	for i, text := range inputs {
		keys[i] = embedShareKey(cfg, text)
	}
	out = make([][]float32, len(inputs))
	waits := make([]*embedFlight, len(inputs))
	op := operationFrom(ctx).part()
	mine, claimed := e.claim(op, keys, search, out, waits)
	texts, mineKeys := make([]string, len(mine)), make([]string, len(mine))
	for j, i := range mine {
		texts[j], mineKeys[j] = inputs[i], keys[i]
	}
	vectors, err := send(WithOperation(ctx, op), texts)
	e.settle(mineKeys, claimed, vectors, search)
	if err != nil {
		return nil, nil, err
	}
	for j, i := range mine {
		out[i] = vectors[j]
	}
	for i, flight := range waits {
		if flight == nil {
			continue
		}
		select {
		case <-flight.ready:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		if flight.vec == nil {
			missing = append(missing, i)
			continue
		}
		out[i] = slices.Clone(flight.vec)
	}
	return out, missing, nil
}

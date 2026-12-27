package indexer

import "context"

// A trial search or model call runs against candidate settings that are not
// saved. It must leave no trace on live traffic: cachedSettings answers from
// the given values, no latency/degraded metrics are recorded, provider
// cooldowns are neither consulted nor armed, and the shared expansion pool is
// bypassed. The query-vector cache stays shared because its key covers the
// whole embedding configuration.

type trialSettingsKey struct{}

// WithTrialSettings pins every setting read under ctx to values, which must be
// a complete settings map; the caller must not modify it afterwards.
func WithTrialSettings(ctx context.Context, values map[string]string) context.Context {
	return context.WithValue(ctx, trialSettingsKey{}, values)
}

func trialSettings(ctx context.Context) (map[string]string, bool) {
	values, ok := ctx.Value(trialSettingsKey{}).(map[string]string)
	return values, ok
}

func isTrial(ctx context.Context) bool {
	_, ok := trialSettings(ctx)
	return ok
}

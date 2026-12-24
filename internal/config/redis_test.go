package config

import "testing"

func TestRedisDB(t *testing.T) {
	for raw, want := range map[string]int{"": 0, "0": 0, "2": 2, "invalid": -1, "-1": -1} {
		t.Setenv("BCE_REDIS_DB", raw)
		if got := redisDB(); got != want {
			t.Errorf("BCE_REDIS_DB=%q: got %d, want %d", raw, got, want)
		}
	}
}

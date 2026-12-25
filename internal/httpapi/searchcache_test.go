package httpapi

import (
	"bytes"
	"testing"
)

func TestSharedCacheIsolation(t *testing.T) {
	client := newRedisClient("localhost:6379", "", 2)
	defer client.Close()
	if client.Options().DB != 2 {
		t.Fatal("wrong db")
	}
	if searchCacheCipher("") != nil {
		t.Fatal("missing encryption key must disable result caching")
	}
	a := searchCacheCipher("test-only-secret")
	msg := []byte("private document")
	key := []byte("one")
	raw := a.Seal(nil, nil, msg, key)
	if bytes.Contains(raw, msg) {
		t.Fatal("plaintext")
	}
	if _, err := a.Open(nil, nil, raw, []byte("two")); err == nil {
		t.Fatal("wrong cache key accepted")
	}
	if _, err := a.Open(nil, nil, msg, key); err == nil {
		t.Fatal("accepted plaintext")
	}
	if plain, err := a.Open(nil, nil, raw, key); err != nil || !bytes.Equal(plain, msg) {
		t.Fatal(err)
	}
}

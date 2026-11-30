package config

import "testing"

func TestGitSyncIsDisabledWithoutExplicitOptIn(t *testing.T) {
	t.Setenv("BCE_GIT_ENABLED", "false")
	if Load().GitEnabled {
		t.Fatal("Git synchronization must require explicit opt-in")
	}
	t.Setenv("BCE_GIT_ENABLED", "true")
	if !Load().GitEnabled {
		t.Fatal("explicit Git opt-in was ignored")
	}
}

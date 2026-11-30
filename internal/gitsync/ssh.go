package gitsync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Keep server/user SSH configuration, agents and forwarding out of Git jobs.
// Known host keys persist independently from task-owned plaintext credentials.
const sshScript = `#!/bin/sh
exec ssh -F "$BCE_GIT_SSH_CONFIG" -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityAgent=none -o StrictHostKeyChecking=accept-new -o "GlobalKnownHostsFile=$BCE_GIT_SSH_CONFIG" -o "UserKnownHostsFile=$BCE_GIT_KNOWN_HOSTS" -o UpdateHostKeys=no -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no -o ProxyCommand=none -o ProxyJump=none -o RequestTTY=no -o ConnectTimeout=15 -i "$BCE_GIT_SSH_KEY" "$@"
`

func (t *gitTask) configureSSH(remote Remote) error {
	if _, err := exec.LookPath("ssh"); err != nil {
		return gitError("git_ssh_unavailable")
	}
	knownHosts := filepath.Join(t.root, "known_hosts")
	known, err := os.OpenFile(knownHosts, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return gitError("git_temp_unavailable")
	}
	if err := known.Close(); err != nil {
		return gitError("git_temp_unavailable")
	}
	config := filepath.Join(t.dir, "ssh_config")
	if err := os.WriteFile(config, nil, 0600); err != nil {
		return gitError("git_temp_unavailable")
	}
	key := config
	if remote.Token != "" {
		key = filepath.Join(t.dir, "identity")
		if err := os.WriteFile(key, []byte(strings.TrimSpace(strings.ReplaceAll(remote.Token, "\r\n", "\n"))+"\n"), 0600); err != nil {
			return gitError("git_temp_unavailable")
		}
	}
	wrapper := filepath.Join(t.dir, "ssh.sh")
	if err := os.WriteFile(wrapper, []byte(sshScript), 0700); err != nil {
		return gitError("git_temp_unavailable")
	}
	// SSH private keys are only in the task file, not inherited by subprocess
	// environments as HTTP passwords.
	for i, value := range t.env {
		if strings.HasPrefix(value, "BCE_GIT_TOKEN=") {
			t.env[i] = "BCE_GIT_TOKEN="
		}
	}
	t.env = append(t.env, "GIT_SSH="+filepath.ToSlash(wrapper), "GIT_SSH_VARIANT=ssh",
		"BCE_GIT_SSH_KEY="+filepath.ToSlash(key), "BCE_GIT_KNOWN_HOSTS="+filepath.ToSlash(knownHosts),
		"BCE_GIT_SSH_CONFIG="+filepath.ToSlash(config))
	return nil
}

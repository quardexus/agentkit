// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Quardexus

package acpregistry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// CustomServer mirrors an entry in ~/.jetbrains/acp.json (`agent_servers`).
type CustomServer struct {
	ID      string            `json:"id"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// DefaultConfigPath returns ~/.jetbrains/acp.json or AGENTKIT_ACP_CONFIG.
func DefaultConfigPath() string {
	if custom := strings.TrimSpace(os.Getenv("AGENTKIT_ACP_CONFIG")); custom != "" {
		return custom
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".jetbrains", "acp.json")
}

// LoadCustomServers reads custom ACP server definitions from path. Missing
// files return nil, nil so hosts without acp.json stay quiet.
func LoadCustomServers(path string) ([]CustomServer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var doc struct {
		AgentServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"agent_servers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make([]CustomServer, 0, len(doc.AgentServers))
	for name, entry := range doc.AgentServers {
		cmd := strings.TrimSpace(entry.Command)
		if cmd == "" {
			continue
		}
		id := sanitizeID(name)
		if id == "" {
			continue
		}
		out = append(out, CustomServer{
			ID:      id,
			Command: cmd,
			Args:    append([]string(nil), entry.Args...),
			Env:     entry.Env,
		})
	}
	return out, nil
}

func sanitizeID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.':
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}

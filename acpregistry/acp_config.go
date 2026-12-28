// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acpregistry

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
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
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	const maxConfig = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxConfig+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxConfig {
		return nil, errors.New("ACP configuration too large")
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
	if len(doc.AgentServers) > 256 {
		return nil, errors.New("too many ACP servers")
	}
	seen := map[string]bool{}
	for name, entry := range doc.AgentServers {
		cmd := strings.TrimSpace(entry.Command)
		if cmd == "" {
			continue
		}
		id := sanitizeID(name)
		if id == "" {
			continue
		}
		if seen[id] || strings.ContainsAny(cmd, "\x00\r\n") {
			return nil, errors.New("invalid or duplicate ACP server")
		}
		seen[id] = true
		for _, arg := range entry.Args {
			if strings.ContainsRune(arg, 0) {
				return nil, errors.New("invalid ACP argument")
			}
		}
		for k, v := range entry.Env {
			if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
				return nil, errors.New("invalid ACP environment")
			}
		}
		out = append(out, CustomServer{
			ID:      id,
			Command: cmd,
			Args:    append([]string(nil), entry.Args...),
			Env:     entry.Env,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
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

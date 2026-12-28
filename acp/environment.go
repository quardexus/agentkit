// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"errors"
	"runtime"
	"sort"
	"strings"

	"github.com/quardexus/agentkit"
)

// Keep the platform environment needed to locate programs, user configuration,
// temporary directories and locale data. A host can grant additional values
// separately to its agent (Options.Env) and its terminals (Policy.TerminalEnv).
func childEnvironment(grants map[string]string, extra []EnvVar) ([]string, error) {
	values := make(map[string]string)
	key := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for _, pair := range agentkit.ProcessEnvironment() {
		k, _, _ := strings.Cut(pair, "=")
		values[key(k)] = pair
	}
	put := func(k, v string) error {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.IndexByte(v, 0) >= 0 {
			return errors.New("invalid ACP environment entry")
		}
		values[key(k)] = k + "=" + v
		return nil
	}
	seen := make(map[string]bool)
	for k, v := range grants {
		if seen[key(k)] {
			return nil, errors.New("duplicate ACP host environment name")
		}
		seen[key(k)] = true
		if err := put(k, v); err != nil {
			return nil, err
		}
	}
	for _, pair := range extra {
		if err := put(pair.Name, pair.Value); err != nil {
			return nil, err
		}
	}
	// An empty non-nil slice is intentional. exec.Cmd inherits everything for nil.
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, v)
	}
	sort.Strings(out)
	return out, nil
}

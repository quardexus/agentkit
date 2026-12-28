// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var versionPattern = regexp.MustCompile(`\b(\d+\.\d+(?:\.\d+)?(?:[-+][\w.]+)?)\b`)

// versionProbeTimeout bounds reading a CLI's version: on a loaded Windows
// machine starting the CLI alone can take more than two seconds.
const versionProbeTimeout = 5 * time.Second

// Installation is one catalog definition resolved on the current machine.
type Installation struct {
	ID           string            `json:"id"`
	Kind         Kind              `json:"kind"`
	DisplayName  string            `json:"display_name"`
	Surface      Surface           `json:"surface"`
	Protocol     Protocol          `json:"protocol,omitempty"`
	Path         string            `json:"path,omitempty"`
	Version      string            `json:"version,omitempty"`
	Detected     bool              `json:"detected"`
	Headless     bool              `json:"headless"`
	Capabilities Capabilities      `json:"capabilities"`
	DetectError  string            `json:"detect_error,omitempty"`
	Note         string            `json:"note,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
}

// Detect resolves one catalog definition and performs a bounded version probe
// only for executable surfaces that explicitly declare VersionArgs.
func Detect(ctx context.Context, definition Definition) Installation {
	installation := Installation{
		ID: definition.ID, Kind: definition.Kind, DisplayName: definition.DisplayName,
		Surface: definition.Surface, Protocol: definition.Protocol, Headless: definition.Headless,
		Capabilities: definition.Capabilities, Note: definition.Note,
		Args: append([]string(nil), definition.Args...), Env: cloneStringMap(definition.Env),
	}
	if definition.PreferFallbacks && detectFallback(&installation, definition.Fallbacks) {
		installation.Version = probeVersion(ctx, definition.Kind, installation.Path, definition.VersionArgs)
		return installation
	}
	for _, binary := range definition.Binaries {
		path, err := exec.LookPath(binary)
		if err == nil {
			installation.Path = path
			installation.Detected = true
			installation.Version = probeVersion(ctx, definition.Kind, path, definition.VersionArgs)
			return installation
		}
	}
	if detectFallback(&installation, definition.Fallbacks) {
		installation.Version = probeVersion(ctx, definition.Kind, installation.Path, definition.VersionArgs)
		return installation
	}
	installation.DetectError = "agent surface not found"
	return installation
}

func detectFallback(installation *Installation, candidates []PathCandidate) bool {
	for _, candidate := range candidates {
		for _, path := range candidate.ResolveAll() {
			info, err := os.Stat(path)
			if err == nil && !info.IsDir() {
				installation.Path = path
				installation.Detected = true
				return true
			}
		}
	}
	return false
}

func DetectCatalog(ctx context.Context, catalog Catalog) []Installation {
	definitions := catalog.All()
	installations := make([]Installation, len(definitions))
	var group sync.WaitGroup
	for index, definition := range definitions {
		group.Add(1)
		go func(index int, definition Definition) {
			defer group.Done()
			installations[index] = Detect(ctx, definition)
		}(index, definition)
	}
	group.Wait()
	return installations
}

// DetectOnPath preserves the compact provider helper used by existing
// integrations while sharing parsing and timeout behavior.
func DetectOnPath(ctx context.Context, binary, versionFlag string, timeout time.Duration) (path, version string, err error) {
	path, err = exec.LookPath(binary)
	if err != nil {
		return "", "", err
	}
	if versionFlag == "" {
		return path, "", nil
	}
	if timeout <= 0 {
		timeout = versionProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	kind := Kind("")
	if strings.EqualFold(strings.TrimSuffix(filepath.Base(binary), filepath.Ext(binary)), "agy") {
		kind = KindAgyCLI
	}
	output, runErr := runVersion(probeCtx, kind, path, []string{versionFlag})
	if runErr != nil {
		return path, "", nil
	}
	return path, ParseVersion(string(output)), nil
}

func ParseVersion(output string) string {
	return versionPattern.FindString(strings.TrimSpace(output))
}

func probeVersion(ctx context.Context, kind Kind, path string, args []string) string {
	if len(args) == 0 {
		return ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	output, err := runVersion(probeCtx, kind, path, args)
	if err != nil {
		return ""
	}
	return ParseVersion(string(output))
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// DetectorOptions provides deterministic seams for tests and embedders.
type DetectorOptions struct {
	Catalog    []Definition
	LookupPath func(string) (string, error)
	Stat       func(string) (os.FileInfo, error)
	// ReadVersion is the source-compatible version probe seam. New embedders
	// that need provider identity should use ReadVersionForKind.
	ReadVersion        func(context.Context, string, []string) (string, error)
	ReadVersionForKind func(context.Context, Kind, string, []string) (string, error)
	Timeout            time.Duration
}

// Detector caches discovery results process-wide for one host application.
// RefreshMissing is cheap enough for frequently opened provider pickers.
type Detector struct {
	catalog     []Definition
	lookupPath  func(string) (string, error)
	stat        func(string) (os.FileInfo, error)
	readVersion func(context.Context, Kind, string, []string) (string, error)
	timeout     time.Duration

	mu    sync.RWMutex
	cache map[Kind]AgentInfo
}

func NewDetector(options DetectorOptions) *Detector {
	catalog := options.Catalog
	if len(catalog) == 0 {
		catalog = DefaultCatalog().All()
	}
	lookup := options.LookupPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	stat := options.Stat
	if stat == nil {
		stat = os.Stat
	}
	readVersion := options.ReadVersionForKind
	if readVersion == nil && options.ReadVersion != nil {
		legacyReadVersion := options.ReadVersion
		readVersion = func(ctx context.Context, _ Kind, path string, args []string) (string, error) {
			return legacyReadVersion(ctx, path, args)
		}
	}
	if readVersion == nil {
		readVersion = runVersion
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = versionProbeTimeout
	}
	return &Detector{
		catalog: catalog, lookupPath: lookup, stat: stat,
		readVersion: readVersion, timeout: timeout, cache: make(map[Kind]AgentInfo),
	}
}

// Refresh performs a full concurrent detection pass.
func (d *Detector) Refresh(ctx context.Context) []AgentInfo {
	out := make([]AgentInfo, len(d.catalog))
	var wg sync.WaitGroup
	for i, descriptor := range d.catalog {
		wg.Add(1)
		go func(index int, current Definition) {
			defer wg.Done()
			out[index] = d.detect(ctx, current, true)
		}(i, descriptor)
	}
	wg.Wait()
	d.replaceCache(out)
	return sortedInfo(out)
}

// RefreshMissing reuses detected entries and probes only entries still absent.
func (d *Detector) RefreshMissing(ctx context.Context) []AgentInfo {
	d.mu.RLock()
	hasCache := len(d.cache) > 0
	d.mu.RUnlock()
	if !hasCache {
		return d.Refresh(ctx)
	}

	out := make([]AgentInfo, 0, len(d.catalog))
	for _, descriptor := range d.catalog {
		d.mu.RLock()
		previous, ok := d.cache[descriptor.Kind]
		d.mu.RUnlock()
		if ok && previous.Detected {
			out = append(out, previous)
			continue
		}
		out = append(out, d.detect(ctx, descriptor, false))
	}
	d.replaceCache(out)
	return sortedInfo(out)
}

// Snapshot returns cached results without filesystem or subprocess work.
func (d *Detector) Snapshot() []AgentInfo {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]AgentInfo, 0, len(d.catalog))
	for _, descriptor := range d.catalog {
		if info, ok := d.cache[descriptor.Kind]; ok {
			out = append(out, info)
		}
	}
	return sortedInfo(out)
}

func (d *Detector) detect(ctx context.Context, descriptor Definition, withVersion bool) AgentInfo {
	info := AgentInfo{
		Kind: descriptor.Kind, DisplayName: descriptor.DisplayName,
		Surface: descriptor.Surface, Protocol: descriptor.Protocol,
		Capabilities: descriptor.Capabilities, Note: descriptor.Note,
	}
	if descriptor.PreferFallbacks {
		d.detectFallback(&info, descriptor.Fallbacks)
	}
	if !info.Detected {
		for _, binary := range descriptor.Binaries {
			path, err := d.lookupPath(binary)
			if err == nil && path != "" {
				info.Path = path
				info.Detected = true
				break
			}
		}
	}
	if !info.Detected {
		d.detectFallback(&info, descriptor.Fallbacks)
	}
	if !info.Detected {
		info.DetectError = "agent executable not found in PATH or standard install locations"
		return info
	}
	if !withVersion || len(descriptor.VersionArgs) == 0 {
		return info
	}
	versionContext, cancel := context.WithTimeout(ctx, d.timeout)
	rawVersion, err := d.readVersion(versionContext, descriptor.Kind, info.Path, descriptor.VersionArgs)
	cancel()
	if err == nil {
		info.Version = ParseVersion(rawVersion)
	}
	return info
}

func (d *Detector) detectFallback(info *AgentInfo, fallbacks []PathCandidate) {
	for _, fallback := range fallbacks {
		for _, candidate := range fallback.ResolveAll() {
			fileInfo, err := d.stat(candidate)
			if err == nil && !fileInfo.IsDir() {
				info.Path = candidate
				info.Detected = true
				return
			}
		}
	}
}

func (d *Detector) replaceCache(entries []AgentInfo) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cache = make(map[Kind]AgentInfo, len(entries))
	for _, entry := range entries {
		d.cache[entry.Kind] = entry
	}
}

func sortedInfo(entries []AgentInfo) []AgentInfo {
	out := append([]AgentInfo(nil), entries...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Surface != out[j].Surface {
			return out[i].Surface < out[j].Surface
		}
		return out[i].DisplayName < out[j].DisplayName
	})
	return out
}

func runVersion(ctx context.Context, kind Kind, path string, args []string) (string, error) {
	program, args, err := Installation{Kind: kind, Path: path}.Program(args...)
	if err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, program, args...)
	command.Env = ProcessEnvironment()
	command.WaitDelay = time.Second
	configureVersionCommand(command, kind)
	output, err := commandCombinedOutput(ctx, command, kind)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", ctx.Err()
		}
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

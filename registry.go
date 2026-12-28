// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package agentkit

import (
	"context"
	"sort"
	"sync"
)

// Registry is a thread-safe set of provider implementations.
type Registry struct {
	mu        sync.RWMutex
	providers map[Kind]Provider
}

func NewRegistry() *Registry {
	return &Registry{providers: make(map[Kind]Provider)}
}

func (r *Registry) Register(provider Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[provider.Kind()] = provider
}

func (r *Registry) Get(kind Kind) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	provider, ok := r.providers[kind]
	return provider, ok
}

func (r *Registry) All() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	providers := make([]Provider, 0, len(r.providers))
	for _, provider := range r.providers {
		providers = append(providers, provider)
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].Kind() < providers[j].Kind() })
	return providers
}

// DetectAll runs independent provider probes concurrently and preserves the
// deterministic Kind ordering returned by All.
func (r *Registry) DetectAll(ctx context.Context) []AgentInfo {
	providers := r.All()
	results := make([]AgentInfo, len(providers))
	var group sync.WaitGroup
	for index, provider := range providers {
		group.Add(1)
		go func(index int, provider Provider) {
			defer group.Done()
			results[index] = provider.Detect(ctx)
		}(index, provider)
	}
	group.Wait()
	return results
}

package main

import (
	"sync"
	"sync/atomic"
)

type RuleRegistry struct {
	mu     sync.RWMutex
	sets   map[int64]*VersionedRules
	active atomic.Pointer[VersionedRules]
}

func NewRuleRegistry() *RuleRegistry {
	return &RuleRegistry{sets: make(map[int64]*VersionedRules)}
}

func (r *RuleRegistry) Activate(set VersionedRules) {
	r.mu.Lock()
	copy := set
	r.sets[set.Version] = &copy
	r.mu.Unlock()
	r.active.Store(&copy)
}

func (r *RuleRegistry) Cache(set VersionedRules) {
	r.mu.Lock()
	copy := set
	r.sets[set.Version] = &copy
	r.mu.Unlock()
}

func (r *RuleRegistry) Active() *VersionedRules { return r.active.Load() }

func (r *RuleRegistry) Get(version int64) (*VersionedRules, bool) {
	r.mu.RLock()
	set, ok := r.sets[version]
	r.mu.RUnlock()
	return set, ok
}

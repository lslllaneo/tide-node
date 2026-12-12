package providers

import (
	"fmt"
	"sync"
)

// Registry manages all registered AI engine providers in deterministic order.
type Registry struct {
	mu    sync.RWMutex
	order []string
	byID  map[string]Provider
}

func NewRegistry() *Registry {
	return &Registry{
		byID: make(map[string]Provider),
	}
}

func (r *Registry) Register(p Provider) error {
	if p == nil {
		return fmt.Errorf("cannot register nil provider")
	}
	id := p.Meta().ID
	if id == "" {
		return fmt.Errorf("provider has empty ID")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[id]; exists {
		return fmt.Errorf("provider %q already registered", id)
	}
	r.order = append(r.order, id)
	r.byID[id] = p
	return nil
}

func (r *Registry) Get(id string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byID[id]
	return p, ok
}

func (r *Registry) All() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.byID[id])
	}
	return out
}

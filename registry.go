// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"fmt"
	"sync"
)

// Registry shares connections by name.
//
// It replaces the package-level pool, which was a global map with no eviction:
// Close left the dead connection in it, so every later caller was handed a
// connection that would never be dialled again. The package's own tests
// bypassed it, which is the clearest statement of the problem.
type Registry struct {
	mu    sync.Mutex
	conns map[string]*Connection
	opts  []ConnectionOption
}

// NewRegistry returns an empty registry. The options apply to every connection
// it creates.
func NewRegistry(opts ...ConnectionOption) *Registry {
	return &Registry{
		conns: make(map[string]*Connection),
		opts:  opts,
	}
}

// Get returns the connection registered under name, creating it if needed.
//
// Asking for an existing name with a different config is an error rather than
// a silent hand-back of the old connection. That silence was the previous
// behaviour, and it meant a rotated password appeared to be applied while the
// process went on using the old one.
func (r *Registry) Get(name string, cfg Config) (*Connection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if c, ok := r.conns[name]; ok {
		if c.cfg != cfg {
			return nil, fmt.Errorf(
				"kelinci: connection %q is already registered with a different config", name)
		}
		return c, nil
	}

	c := NewConnection(name, cfg, r.opts...)
	r.conns[name] = c
	return c, nil
}

// Remove closes the named connection and drops it from the registry.
func (r *Registry) Remove(name string) error {
	r.mu.Lock()
	c, ok := r.conns[name]
	delete(r.conns, name)
	r.mu.Unlock()

	if !ok {
		return nil
	}
	return c.Close()
}

// Close closes every connection in the registry and empties it.
func (r *Registry) Close() error {
	r.mu.Lock()
	conns := make([]*Connection, 0, len(r.conns))
	for _, c := range r.conns {
		conns = append(conns, c)
	}
	r.conns = make(map[string]*Connection)
	r.mu.Unlock()

	var firstErr error
	for _, c := range conns {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

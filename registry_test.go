// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"strings"
	"sync"
	"testing"
)

func TestRegistryReusesAConnectionForTheSameName(t *testing.T) {
	r := NewRegistry()
	defer func() { _ = r.Close() }()

	first, err := r.Get("shared", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Get("shared", testConfig())
	if err != nil {
		t.Fatal(err)
	}

	if first != second {
		t.Fatal("the same name produced two connections")
	}
}

// The old pool ignored the config argument whenever the name already existed,
// so a rotated password looked applied while the process went on using the
// old one. Silence is the bug; an error is the fix.
func TestRegistryRefusesTheSameNameWithADifferentConfig(t *testing.T) {
	r := NewRegistry()
	defer func() { _ = r.Close() }()

	if _, err := r.Get("shared", testConfig()); err != nil {
		t.Fatal(err)
	}

	rotated := testConfig()
	rotated.Password = "rotated"

	_, err := r.Get("shared", rotated)
	if err == nil {
		t.Fatal("a different config was silently ignored")
	}
	if !strings.Contains(err.Error(), "different config") {
		t.Fatalf("error does not explain itself: %v", err)
	}
}

// Close used to leave the dead connection in the map, so every later caller
// was handed a connection that would never be dialled again.
func TestRegistryRemoveClosesAndForgets(t *testing.T) {
	r := NewRegistry()
	defer func() { _ = r.Close() }()

	first, err := r.Get("shared", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Remove("shared"); err != nil {
		t.Fatal(err)
	}

	second, err := r.Get("shared", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("Remove left the closed connection in the registry")
	}
	if !first.isClosed() {
		t.Fatal("Remove did not close the connection it dropped")
	}
}

func TestRegistryRemoveOfAnUnknownNameIsNotAnError(t *testing.T) {
	r := NewRegistry()
	if err := r.Remove("never-registered"); err != nil {
		t.Fatalf("Remove of an unknown name = %v", err)
	}
}

func TestRegistryCloseClosesEverythingAndEmpties(t *testing.T) {
	r := NewRegistry()

	a, err := r.Get("a", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.Get("b", testConfig())
	if err != nil {
		t.Fatal(err)
	}

	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if !a.isClosed() || !b.isClosed() {
		t.Fatal("Close left a connection open")
	}

	fresh, err := r.Get("a", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if fresh == a {
		t.Fatal("Close left the old connection in the registry")
	}
}

// A registry is shared by every consumer and publisher in a process.
func TestRegistryGetIsConcurrencySafe(t *testing.T) {
	r := NewRegistry()
	defer func() { _ = r.Close() }()

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seen []*Connection
	)
	for range 25 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := r.Get("shared", testConfig())
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			seen = append(seen, c)
			mu.Unlock()
		}()
	}
	wg.Wait()

	for _, c := range seen {
		if c != seen[0] {
			t.Fatal("concurrent Get produced more than one connection for a name")
		}
	}
}

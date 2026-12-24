// Package redact masks credentials in logs and structured event data.
package redact

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// minMasked is the shortest value masked: shorter ones would mask ordinary
// words, and the keyed fingerprint is what keeps them out of the control
// plane.
const minMasked = 4

// mask replaces a secret value.
const mask = "****"

// Masker holds the secret values currently in use and hides them in text.
type Masker struct {
	mu     sync.RWMutex
	values map[string]int
}

// NewMasker returns an empty Masker.
func NewMasker() *Masker { return &Masker{values: map[string]int{}} }

// Add masks values until Remove is called with them.
func (m *Masker) Add(values ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range values {
		if len(v) >= minMasked {
			m.values[v]++
		}
	}
}

// Longest is the length in bytes of the longest value masked.
func (m *Masker) Longest() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	longest := 0
	for v := range m.values {
		longest = max(longest, len(v))
	}
	return longest
}

// Remove stops masking values once every Add of them is removed.
func (m *Masker) Remove(values ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range values {
		if m.values[v] <= 1 {
			delete(m.values, v)
		} else {
			m.values[v]--
		}
	}
}

// Mask returns s with every secret value in it replaced.
func (m *Masker) Mask(s string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.values) == 0 {
		return s
	}
	// Longest first, so a value containing another is masked whole.
	values := make([]string, 0, len(m.values))
	for v := range m.values {
		values = append(values, v)
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		s = strings.ReplaceAll(s, v, mask)
	}
	return s
}

// MaskAny masks the strings inside a report's detail.
func (m *Masker) MaskAny(v any) any {
	switch t := v.(type) {
	case string:
		return m.Mask(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, child := range t {
			out[m.Mask(k)] = m.MaskAny(child)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = m.MaskAny(child)
		}
		return out
	case error:
		return m.Mask(t.Error())
	case json.Number:
		return t
	case fmt.Stringer:
		return m.Mask(t.String())
	default:
		return v
	}
}

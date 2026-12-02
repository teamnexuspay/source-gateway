// SPDX-License-Identifier: Apache-2.0

package model

import (
	"sort"
	"strings"
)

// memStore is an in-memory ledger with Fabric's composite-key format.
type memStore struct {
	state   map[string][]byte
	private map[string]map[string][]byte
}

func newMem() *memStore {
	return &memStore{state: map[string][]byte{}, private: map[string]map[string][]byte{}}
}

func (m *memStore) GetState(k string) ([]byte, error) { return m.state[k], nil }
func (m *memStore) PutState(k string, v []byte) error { m.state[k] = v; return nil }
func (m *memStore) DelState(k string) error           { delete(m.state, k); return nil }
func (m *memStore) GetPrivateData(c, k string) ([]byte, error) {
	return m.private[c][k], nil
}
func (m *memStore) PutPrivateData(c, k string, v []byte) error {
	if m.private[c] == nil {
		m.private[c] = map[string][]byte{}
	}
	m.private[c][k] = v
	return nil
}
func (m *memStore) CreateCompositeKey(t string, a []string) (string, error) {
	return "\x00" + t + "\x00" + strings.Join(a, "\x00") + map[bool]string{true: "\x00", false: ""}[len(a) > 0], nil
}
func (m *memStore) ByPartialKey(t string, a []string, limit int) ([]KV, error) {
	prefix, _ := m.CreateCompositeKey(t, a)
	if len(a) == 0 {
		prefix = "\x00" + t + "\x00"
	}
	var keys []string
	for k := range m.state {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []KV
	for _, k := range keys {
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, KV{k, m.state[k]})
	}
	return out, nil
}

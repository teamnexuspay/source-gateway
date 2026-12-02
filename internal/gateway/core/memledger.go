// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/teamnexuspay/source-gateway/chaincode/api"
	"github.com/teamnexuspay/source-gateway/chaincode/model"
)

// MemLedger runs the real chaincode logic (package api) over an in-memory store, with events
// delivered in order. It backs the gateway tests and `-ledger memory` demos; it is not durable.
type MemLedger struct {
	mu      sync.Mutex
	state   map[string][]byte
	private map[string]map[string][]byte
	events  []model.Event
	notify  chan struct{}
	n       int
	Clock   func() time.Time
}

// NewMemLedger returns an empty in-memory ledger.
func NewMemLedger() *MemLedger {
	return &MemLedger{state: map[string][]byte{}, private: map[string]map[string][]byte{}, notify: make(chan struct{}, 1),
		Clock: func() time.Time { return time.Now().UTC() }}
}

func (m *MemLedger) call(msp, fn string, args []string, transient map[string][]byte, write bool) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w, ok := api.Functions[fn]; !ok {
		return nil, fmt.Errorf("%w: unknown function %s", model.ErrInvalid, fn)
	} else if w != write {
		return nil, fmt.Errorf("%s must be called with %s", fn, map[bool]string{true: "Submit", false: "Evaluate"}[w])
	}
	m.n++
	tx := &txStore{base: m, state: map[string][]byte{}, deleted: map[string]bool{}, private: map[string]map[string][]byte{}}
	demo, err := model.DemoFromTransient(transient)
	if err != nil {
		return nil, err
	}
	c := &model.Ctx{S: tx, Now: m.Clock(), TxID: fmt.Sprintf("memtx%08d", m.n), Caller: msp, Transient: transient, Demo: demo}
	out, ev, err := api.Invoke(c, fn, args)
	if err != nil {
		return nil, err // nothing is committed, as on Fabric
	}
	if write {
		tx.commit()
		if ev != nil {
			m.events = append(m.events, *ev)
			select {
			case m.notify <- struct{}{}:
			default:
			}
		}
	}
	return out, nil
}

func (m *MemLedger) Submit(_ context.Context, msp, fn string, args []string, transient map[string][]byte) ([]byte, error) {
	return m.call(msp, fn, args, transient, true)
}

func (m *MemLedger) Evaluate(_ context.Context, msp, fn string, args ...string) ([]byte, error) {
	return m.call(msp, fn, args, nil, false)
}

// Events replays all events, then follows new ones (the checkpoint name is ignored: in memory
// every subscriber starts from the beginning).
func (m *MemLedger) Events(ctx context.Context, _ string, handle func(model.Event) error) error {
	next := 0
	for {
		m.mu.Lock()
		batch := append([]model.Event(nil), m.events[next:]...)
		m.mu.Unlock()
		for _, ev := range batch {
			if err := handle(ev); err != nil {
				return err
			}
			next++
		}
		select {
		case <-ctx.Done():
			return nil
		case <-m.notify:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// txStore buffers one transaction's writes, so a failed transaction changes nothing.
type txStore struct {
	base    *MemLedger
	state   map[string][]byte
	deleted map[string]bool
	private map[string]map[string][]byte
}

func (t *txStore) GetState(k string) ([]byte, error) {
	if t.deleted[k] {
		return nil, nil
	}
	if v, ok := t.state[k]; ok {
		return v, nil
	}
	return t.base.state[k], nil
}
func (t *txStore) PutState(k string, v []byte) error {
	t.state[k] = v
	delete(t.deleted, k)
	return nil
}
func (t *txStore) DelState(k string) error { t.deleted[k] = true; delete(t.state, k); return nil }
func (t *txStore) GetPrivateData(c, k string) ([]byte, error) {
	if v, ok := t.private[c][k]; ok {
		return v, nil
	}
	return t.base.private[c][k], nil
}
func (t *txStore) PutPrivateData(c, k string, v []byte) error {
	if t.private[c] == nil {
		t.private[c] = map[string][]byte{}
	}
	t.private[c][k] = v
	return nil
}
func (t *txStore) CreateCompositeKey(o string, a []string) (string, error) {
	k := "\x00" + o + "\x00"
	for _, x := range a {
		k += x + "\x00"
	}
	return k, nil
}

// ByPartialKey reads committed state only, as Fabric range queries do.
func (t *txStore) ByPartialKey(o string, a []string, limit int) ([]model.KV, error) {
	prefix, _ := t.CreateCompositeKey(o, a)
	var keys []string
	for k := range t.base.state {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []model.KV
	for _, k := range keys {
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, model.KV{Key: k, Value: t.base.state[k]})
	}
	return out, nil
}

func (t *txStore) commit() {
	for k, v := range t.state {
		t.base.state[k] = v
	}
	for k := range t.deleted {
		delete(t.base.state, k)
	}
	for c, kv := range t.private {
		if t.base.private[c] == nil {
			t.base.private[c] = map[string][]byte{}
		}
		for k, v := range kv {
			t.base.private[c][k] = v
		}
	}
}

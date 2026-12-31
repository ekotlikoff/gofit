package server

// Credit to https://stackoverflow.com/questions/25484122/map-with-ttl-option-in-go

import (
	"errors"
	"sync"
	"time"
)

const maxSessionEntries = 10000

type item struct {
	value      *UserSession
	lastAccess int64
}

// TTLMap is a map with a TTL
type TTLMap struct {
	m map[string]*item
	l sync.Mutex
}

// NewTTLMap creates a new map
func NewTTLMap(ln int, maxTTL int, gcFrequencySecs int) (m *TTLMap) {
	m = &TTLMap{m: make(map[string]*item, ln)}
	go func() {
		ticker := time.NewTicker(time.Second * time.Duration(gcFrequencySecs))
		defer ticker.Stop()
		for now := range ticker.C {
			m.l.Lock()
			for k, v := range m.m {
				if now.Unix()-v.lastAccess > int64(maxTTL) {
					delete(m.m, k)
				}
			}
			m.l.Unlock()
		}
	}()
	return
}

// Len returns the length of the map
func (m *TTLMap) Len() int {
	m.l.Lock()
	defer m.l.Unlock()
	return len(m.m)
}

// Put puts key k and value v
func (m *TTLMap) Put(k string, v *UserSession) error {
	m.l.Lock()
	defer m.l.Unlock()
	if len(m.m) >= maxSessionEntries {
		return errors.New("session cache capacity reached")
	}
	if _, ok := m.m[k]; ok {
		return errors.New("session key already exists")
	}
	m.m[k] = &item{
		value:      v,
		lastAccess: time.Now().Unix(),
	}
	return nil
}

// Get gets value for key k
func (m *TTLMap) Get(k string) (v *UserSession, err error) {
	m.l.Lock()
	defer m.l.Unlock()
	if it, ok := m.m[k]; ok {
		v = it.value
		it.lastAccess = time.Now().Unix()
	} else {
		err = errors.New("failed to get")
	}
	return
}

// Refresh updates the key k to newk
func (m *TTLMap) Refresh(k, newk string) error {
	m.l.Lock()
	defer m.l.Unlock()
	it, ok := m.m[k]
	if !ok {
		return errors.New("failed to refresh key")
	}
	if _, newok := m.m[newk]; newok {
		return errors.New("failed to refresh key")
	}
	it.lastAccess = time.Now().Unix()
	m.m[newk] = it
	delete(m.m, k)
	return nil
}


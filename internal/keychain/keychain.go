// Package keychain stores OAuth credentials exclusively in the host OS keychain.
package keychain

import (
	"errors"
	"sync"

	"github.com/zalando/go-keyring"
)

const ServiceName = "reapers-helper"

// ErrNotFound indicates no credential is stored for the requested key.
var ErrNotFound = errors.New("secret not found")

// Store abstracts OS secret storage so OAuth flows are fully unit-testable.
type Store interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// OSStore stores secrets in Windows Credential Manager, macOS Keychain, or Linux Secret Service.
type OSStore struct {
	Service string
}

// NewOSStore returns a Store backed by the operating system keychain.
func NewOSStore() *OSStore {
	return &OSStore{Service: ServiceName}
}

func (s *OSStore) service() string {
	if s.Service == "" {
		return ServiceName
	}
	return s.Service
}

func (s *OSStore) Get(key string) (string, error) {
	val, err := keyring.Get(s.service(), key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return val, err
}

func (s *OSStore) Set(key, value string) error {
	return keyring.Set(s.service(), key, value)
}

func (s *OSStore) Delete(key string) error {
	err := keyring.Delete(s.service(), key)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// MemoryStore is an in-memory Store for unit tests (never used for persistent production secrets).
type MemoryStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{data: make(map[string]string)}
}

func (m *MemoryStore) Get(key string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.data[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *MemoryStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

func (m *MemoryStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

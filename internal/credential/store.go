// Package credential stores model API keys in Windows Credential Manager.
// SQLite and model config files only ever contain opaque references.
package credential

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/danieljoos/wincred"
)

var ErrNotFound = errors.New("credential not found")

type Store interface {
	Set(ref, secret string) error
	Get(ref string) (string, error)
	Delete(ref string) error
}

type WindowsStore struct {
	prefix string
}

func NewWindowsStore() *WindowsStore {
	return &WindowsStore{prefix: "YOUYOU/model/"}
}

func (s *WindowsStore) target(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsAny(ref, "\x00\r\n") {
		return "", errors.New("invalid credential reference")
	}
	return s.prefix + ref, nil
}

func (s *WindowsStore) Set(ref, secret string) error {
	target, err := s.target(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("secret is empty")
	}
	// Delete first so updates always replace the persisted credential cleanly.
	_ = s.Delete(ref)
	cred := wincred.NewGenericCredential(target)
	cred.UserName = "youyou"
	cred.Comment = "YOUYOU model API key"
	cred.CredentialBlob = []byte(secret)
	if err := cred.Write(); err != nil {
		return fmt.Errorf("write Windows credential: %w", err)
	}
	return nil
}

func (s *WindowsStore) Get(ref string) (string, error) {
	target, err := s.target(ref)
	if err != nil {
		return "", err
	}
	cred, err := wincred.GetGenericCredential(target)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("read Windows credential: %w", err)
	}
	if cred == nil {
		return "", ErrNotFound
	}
	return string(cred.CredentialBlob), nil
}

func (s *WindowsStore) Delete(ref string) error {
	target, err := s.target(ref)
	if err != nil {
		return err
	}
	cred, err := wincred.GetGenericCredential(target)
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil
		}
		return fmt.Errorf("lookup Windows credential: %w", err)
	}
	if cred == nil {
		return nil
	}
	if err := cred.Delete(); err != nil {
		return fmt.Errorf("delete Windows credential: %w", err)
	}
	return nil
}

// MemoryStore is only for unit tests and for platforms without Credential
// Manager. Production Windows builds use WindowsStore.
type MemoryStore struct {
	mu     sync.Mutex
	values map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{values: make(map[string]string)}
}

func (s *MemoryStore) Set(ref, secret string) error {
	if strings.TrimSpace(ref) == "" || strings.TrimSpace(secret) == "" {
		return errors.New("credential ref and secret are required")
	}
	s.mu.Lock()
	s.values[ref] = secret
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) Get(ref string) (string, error) {
	s.mu.Lock()
	value, ok := s.values[ref]
	s.mu.Unlock()
	if !ok {
		return "", ErrNotFound
	}
	return value, nil
}

func (s *MemoryStore) Delete(ref string) error {
	s.mu.Lock()
	delete(s.values, ref)
	s.mu.Unlock()
	return nil
}

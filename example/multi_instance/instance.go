package main

import (
	"sync"

	"github.com/nyan233/littlerpc/core/common/context"
)

type HelloServer1 struct{}

func (s *HelloServer1) Hello(_ *context.Context) (string, error) {
	return "my name is server 1", nil
}

type HelloServer2 struct {
	mu   sync.RWMutex
	name string
}

func (s *HelloServer2) Init(_ *context.Context, str string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.name = str
	return nil
}

func (s *HelloServer2) Hello(_ *context.Context) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.name, nil
}

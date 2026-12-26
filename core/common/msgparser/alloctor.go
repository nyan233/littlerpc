package msgparser

import (
	"sync"

	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

type Allocator interface {
	AllocContainer() container.Slice[ParserMessage]
	FreeContainer(slice container.Slice[ParserMessage])
	AllocMessage() *message.Message
	FreeMessage(message *message.Message)
}

// Keep one returned batch with this parser. Taking the address of a slice
// passed by value to sync.Pool.Put allocated a new slice header on every read.
type simpleAllocator struct {
	mu    sync.Mutex
	batch container.Slice[ParserMessage]
}

func NewDefaultAllocator() Allocator {
	return new(simpleAllocator)
}

func NewAllocTorForUnitTest() Allocator {
	return NewDefaultAllocator()
}

func (s *simpleAllocator) AllocMessage() *message.Message {
	return sharedpool.GetMessage()
}

func (s *simpleAllocator) FreeMessage(message *message.Message) {
	sharedpool.PutMessage(message)
}

func (s *simpleAllocator) AllocContainer() container.Slice[ParserMessage] {
	s.mu.Lock()
	b := s.batch
	s.batch = nil
	s.mu.Unlock()
	if b == nil {
		return make(container.Slice[ParserMessage], 0, 4)
	}
	return b
}

func (s *simpleAllocator) FreeContainer(c container.Slice[ParserMessage]) {
	// Do not pin a burst of messages or a very large batch to an idle socket.
	if cap(c) > 256 {
		return
	}
	for i := range c {
		c[i] = ParserMessage{}
	}
	s.mu.Lock()
	s.batch = c[:0]
	s.mu.Unlock()
}

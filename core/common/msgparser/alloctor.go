package msgparser

import (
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

type simpleAllocator struct{}

var (
	defaultAllocator           = new(simpleAllocator)
	parserMessageContainerPool = sharedpool.NewContainerPool[ParserMessage](4)
)

func NewDefaultAllocator() Allocator {
	return defaultAllocator
}

func NewAllocTorForUnitTest() Allocator {
	return defaultAllocator
}

func (s *simpleAllocator) AllocMessage() *message.Message {
	return sharedpool.GetMessage()
}

func (s *simpleAllocator) FreeMessage(message *message.Message) {
	sharedpool.PutMessage(message)
}

func (s *simpleAllocator) AllocContainer() container.Slice[ParserMessage] {
	return *parserMessageContainerPool.Get()
}

func (s *simpleAllocator) FreeContainer(c container.Slice[ParserMessage]) {
	parserMessageContainerPool.Put(&c)
}

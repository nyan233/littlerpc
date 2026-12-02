package sharedpool

import (
	"sync"

	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

const defaultBytesCapacity = 4096

// ContainerPool 提供类型安全的 container.Slice 复用。
type ContainerPool[T comparable] struct {
	pool sync.Pool
}

func NewContainerPool[T comparable](capacity int) *ContainerPool[T] {
	if capacity < 0 {
		capacity = 0
	}
	p := new(ContainerPool[T])
	p.pool.New = func() interface{} {
		slice := make(container.Slice[T], 0, capacity)
		return &slice
	}
	return p
}

func (p *ContainerPool[T]) Get() *container.Slice[T] {
	return p.pool.Get().(*container.Slice[T])
}

func (p *ContainerPool[T]) Put(slice *container.Slice[T]) {
	if slice == nil {
		return
	}
	slice.Reset()
	p.pool.Put(slice)
}

// SharedPool 管理客户端、服务端和协议层共用的可复用对象。
type SharedPool struct {
	bytesPool   *ContainerPool[byte]
	messagePool sync.Pool
}

func NewSharedPool() *SharedPool {
	pool := &SharedPool{
		bytesPool: NewContainerPool[byte](defaultBytesCapacity),
	}
	pool.messagePool.New = func() interface{} {
		return message.New()
	}
	return pool
}

func (p *SharedPool) GetBytes() *container.Slice[byte] {
	return p.bytesPool.Get()
}

func (p *SharedPool) PutBytes(slice *container.Slice[byte]) {
	p.bytesPool.Put(slice)
}

func (p *SharedPool) GetMessage() *message.Message {
	return p.messagePool.Get().(*message.Message)
}

func (p *SharedPool) PutMessage(msg *message.Message) {
	if msg == nil {
		return
	}
	msg.Reset()
	p.messagePool.Put(msg)
}

var defaultPool = NewSharedPool()

func GetBytes() *container.Slice[byte] {
	return defaultPool.GetBytes()
}

func PutBytes(slice *container.Slice[byte]) {
	defaultPool.PutBytes(slice)
}

func GetMessage() *message.Message {
	return defaultPool.GetMessage()
}

func PutMessage(msg *message.Message) {
	defaultPool.PutMessage(msg)
}

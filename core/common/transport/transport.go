package transport

import (
	"net"

	rpcctx "github.com/nyan233/littlerpc/core/common/context"
)

const (
	ReadBufferSize     = 1024 * 16        // 16KB
	MaxWriteBufferSize = 16 * 1024 * 1024 // 16MB
)

type ServerEngine interface {
	Start() error
	Stop() error
}

type ClientEngine interface {
	Start() error
	Stop() error
	// NewConn uses the initiating RPC's context only while dialing. Later
	// cancellation must not close the connection shared by other calls.
	NewConn(ctx *rpcctx.Context, config NetworkClientConfig) (ConnAdapter, error)
}

// ConnAdapter
// 这个接口定义的实现应该是线程安全的, 可以安全地被多个goroutine共享
// 而且其指针不应该随便变动, 至少在OnClose()完成调用之前不可以变动
// OnRead 在同一连接上串行调用。回调中的 Read 使用调用者的缓冲区，暂无数据时
// 返回 EAGAIN 或 EWOULDBLOCK。Write 返回后调用者可以立即复用写缓冲区。
type ConnAdapter interface {
	// SetSource Source主要用于server/client将连接的相关资源
	// 比如: parser/writer/buffer等附加到conn中, 可以降低map查找的开销
	SetSource(s interface{})
	Source() interface{}
	// Close 不管因为何种原因导致了连接被关闭, ServerTransportBuilder设置的OnClose
	// 应该被调用, 从而让LittleRpc能够清理残余数据
	Close() error
	// Conn 其它的接口遵循net.Conn的定义
	net.Conn
}

type ServerBuilder interface {
	Server() ServerEngine
	EventDriveInter() EventDriveInter
}

type ClientBuilder interface {
	Client() ClientEngine
	EventDriveInter() EventDriveInter
}

// EventDriveInter 适用于Client&Server的事件驱动接口
type EventDriveInter interface {
	OnRead(func(conn ConnAdapter))
	OnMessage(func(conn ConnAdapter, data []byte))
	OnOpen(func(conn ConnAdapter))
	OnClose(func(conn ConnAdapter, err error))
}

// BindReader 内置传输始终由解析器读取。自定义传输默认交付数据，也可以选择可读通知。
func BindReader(events EventDriveInter, useOnRead bool, onRead func(ConnAdapter), onMessage func(ConnAdapter, []byte)) {
	if _, builtin := events.(*ddioEngine); builtin || useOnRead {
		events.OnRead(onRead)
	} else {
		events.OnMessage(onMessage)
	}
}

type NewServerBuilder func(NetworkServerConfig) ServerBuilder

type NewClientBuilder func() ClientBuilder

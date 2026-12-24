package transport

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nyan233/ddio"
	rpcctx "github.com/nyan233/littlerpc/core/common/context"
)

type ddioEngine struct {
	network  string
	addrs    []string
	reactors int
	onOpen   func(ConnAdapter)
	onRead   func(ConnAdapter)
	onClose  func(ConnAdapter, error)

	mu     sync.Mutex
	engine *ddio.Engine
}

func (e *ddioEngine) Server() ServerEngine             { return e }
func (e *ddioEngine) Client() ClientEngine             { return e }
func (e *ddioEngine) EventDriveInter() EventDriveInter { return e }

func (e *ddioEngine) OnOpen(f func(ConnAdapter))         { e.onOpen = f }
func (e *ddioEngine) OnRead(f func(ConnAdapter))         { e.onRead = f }
func (e *ddioEngine) OnClose(f func(ConnAdapter, error)) { e.onClose = f }

// OnMessage 兼容直接使用传输层的调用者。RPC 解析器通过 OnRead 直接读入自己的缓冲区。
func (e *ddioEngine) OnMessage(f func(ConnAdapter, []byte)) {
	if e.onRead != nil || f == nil {
		return
	}
	pool := &sync.Pool{New: func() any { return new([ReadBufferSize]byte) }}
	e.onRead = func(c ConnAdapter) {
		buf := pool.Get().(*[ReadBufferSize]byte)
		defer pool.Put(buf)
		if n, _ := c.Read(buf[:]); n > 0 {
			f(c, buf[:n:n])
		}
	}
}

// ddio 根据地址选择协议。显式指定协议也能让相对路径按 Unix socket 处理。
func (e *ddioEngine) address(addr string) (string, error) {
	if scheme, _, ok := strings.Cut(addr, "://"); ok {
		if scheme != e.network {
			return "", fmt.Errorf("LRPC: invalid %s address %q", e.network, addr)
		}
		return addr, nil
	}
	return e.network + "://" + addr, nil
}

func (e *ddioEngine) Start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.engine != nil {
		return errors.New("LRPC: ddio engine already started")
	}
	if e.onRead == nil {
		return errors.New("LRPC: ddio requires a read handler")
	}
	addrs := make([]string, len(e.addrs))
	for i, addr := range e.addrs {
		target, err := e.address(addr)
		if err != nil {
			return err
		}
		addrs[i] = target
	}
	engine, err := ddio.NewEngine(ddio.EngineConfig{
		MultiAddr:          addrs,
		Reactors:           e.reactors,
		MaxWriteBufferSize: MaxWriteBufferSize,
		Handler: ddio.Handler{
			OnOpen: func(c ddio.Conn) {
				conn := &ddioConn{Conn: c}
				c.SetSession(conn)
				if e.onOpen != nil {
					e.onOpen(conn)
				}
			},
			OnRead: func(c ddio.Conn) {
				e.onRead(c.Session().(*ddioConn))
			},
			OnClose: func(c ddio.Conn, err error) {
				if e.onClose != nil {
					if err == ddio.ErrEngineClosed {
						err = nil
					}
					e.onClose(c.Session().(*ddioConn), err)
				}
			},
		},
	})
	if err != nil {
		return err
	}
	e.engine = engine
	return nil
}

func (e *ddioEngine) NewConn(ctx *rpcctx.Context, config NetworkClientConfig) (ConnAdapter, error) {
	e.mu.Lock()
	engine := e.engine
	e.mu.Unlock()
	if engine == nil {
		return nil, errors.New("LRPC: ddio engine not started")
	}
	addr, err := e.address(config.ServerAddr)
	if err != nil {
		return nil, err
	}
	c, err := engine.Dial(ctx.OriginCtx, addr)
	if err != nil {
		return nil, err
	}
	// 对端可能在 Dial 返回前就已关闭，ddio 会在 OnClose 返回后清空会话。
	conn, ok := c.Session().(*ddioConn)
	if !ok {
		return nil, ddio.ErrConnClosed
	}
	return conn, nil
}

func (e *ddioEngine) Stop() error {
	e.mu.Lock()
	engine := e.engine
	e.mu.Unlock()
	if engine == nil {
		return nil
	}
	return engine.Close()
}

// ddio 的会话保存唯一的适配器，保证拨号结果与各事件中的连接指针一致。
type ddioConn struct {
	ddio.Conn
	source atomic.Value
}

func (c *ddioConn) SetSource(s any) { c.source.Store(s) }
func (c *ddioConn) Source() any     { return c.source.Load() }

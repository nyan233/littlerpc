package client

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/ns"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/utils/random"
)

// Each address has its own rotation. The slots are fixed, but connections
// and their parsers are allocated only when a call first selects a slot.
type nodeConns struct {
	next   atomic.Uint64
	slots  []connSlot
	active int // connected or dialing, protected by Client.connMu
}

func (p *nodeConns) pick() *connSlot {
	if len(p.slots) == 1 {
		return &p.slots[0]
	}
	return &p.slots[(p.next.Add(1)-1)%uint64(len(p.slots))]
}

type connSlot struct {
	conn atomic.Pointer[connSource]
	dial *pendingDial // protected by Client.connMu
}

// Calls selecting a slot while it is dialing share that attempt's result.
// Closing done publishes both conn and err to all waiters.
type pendingDial struct {
	done chan struct{}
	conn *connSource
	err  perror.LErrorDesc
}

func (c *Client) acquireConn(service, addr string) (*connSource, perror.LErrorDesc) {
	node := ns.Node{Addr: addr, Priority: 1}
	if addr == "" {
		resolved, err := c.ns.GetNode(service)
		if err != nil {
			return nil, c.eHandle.LWarpErrorDesc(errorhandler.ErrClient, err)
		}
		node = resolved
	}
	return c.takeConnSourceWithNode(node)
}

func (c *Client) takeConnSourceWithNode(node ns.Node) (*connSource, perror.LErrorDesc) {
	pool, ok := c.connCache.LoadOk(node.Addr)
	var slot *connSlot
	if ok {
		slot = pool.pick()
		if cs := slot.conn.Load(); cs != nil {
			return cs, nil
		}
	}
	return c.dialSlot(node, pool, slot)
}

func (c *Client) dialSlot(node ns.Node, pool *nodeConns, slot *connSlot) (*connSource, perror.LErrorDesc) {
	c.connMu.Lock()
	// The address may have lost its last connection since the fast lookup.
	current, ok := c.connCache.LoadOk(node.Addr)
	if !ok {
		current = &nodeConns{slots: make([]connSlot, c.cfg.MuxConnection)}
		c.connCache.Store(node.Addr, current)
	}
	if current != pool {
		pool, slot = current, current.pick()
	}
	if cs := slot.conn.Load(); cs != nil {
		c.connMu.Unlock()
		return cs, nil
	}
	if d := slot.dial; d != nil {
		c.connMu.Unlock()
		<-d.done
		return d.conn, d.err
	}
	d := &pendingDial{done: make(chan struct{})}
	slot.dial = d
	pool.active++
	c.connMu.Unlock()

	conn, err := c.engine.Client().NewConn(transport.NetworkClientConfig{
		ServerAddr: node.Addr,
		KeepAlive:  c.cfg.KeepAlive,
	})
	if err != nil {
		d.err = c.eHandle.LWarpErrorDesc(errorhandler.ErrConnection, err)
	} else {
		cs, ok := conn.Source().(*connSource)
		if !ok {
			// Custom transports may return before invoking OnOpen.
			cs = newConnSource(c.cfg.ParserFactory, conn, node)
			conn.SetSource(cs)
		}
		// OnClose may run before NewConn returns. Publish the slot and its
		// owner together, serialized with SwapNotifyChannel(nil).
		cs.mu.Lock()
		defer cs.mu.Unlock()
		if cs.notifySet == nil {
			d.err = c.eHandle.LWarpErrorDesc(errorhandler.ErrConnection, "connection closed during dial")
		} else {
			cs.node, cs.pool, cs.slot = node, pool, slot
			d.conn = cs
			slot.conn.Store(cs)
		}
	}
	c.connMu.Lock()
	slot.dial = nil
	if d.conn == nil {
		c.releaseSlotLocked(node.Addr, pool)
	}
	c.connMu.Unlock()
	close(d.done)
	return d.conn, d.err
}

func (c *Client) releaseSlotLocked(addr string, pool *nodeConns) {
	pool.active--
	if pool.active == 0 {
		c.connCache.Delete(addr)
	}
}

// Detach before closing the socket. A late OnClose must not remove a replacement.
func (c *Client) detachConn(cs *connSource) bool {
	if cs.slot == nil {
		return false
	}
	c.connMu.Lock()
	defer c.connMu.Unlock()
	if !cs.slot.conn.CompareAndSwap(cs, nil) {
		return false
	}
	c.releaseSlotLocked(cs.node.Addr, cs.pool)
	return true
}

// A new physical connection always has its own parser and pending calls.
type connSource struct {
	// 内嵌Conn类型使得可以作为负载均衡器的Value, 可减少一次并发map查找
	transport.ConnAdapter
	// message ID的起始, 开始时随机分配
	initSeq uint64
	// 该flag被设置为true时表示该连接已经从负载均衡器剔除, 之后的连接已经使用不到了
	// 但是可能有连接还在使用, 所以需要OnMsg过程在处理完该连接上的所有等待者需要的报文时关闭连接
	// 并且阻止新的通知通道的绑定, 但是不阻止新消息的写入
	halfClosed atomic.Bool
	localAddr  net.Addr
	remoteAddr net.Addr
	// 表示该连接属于哪个节点
	node ns.Node
	pool *nodeConns
	slot *connSlot
	// 负责消息的解析
	parser msgparser.Parser
	mu     sync.Mutex
	// 用于事件循环读取完毕的通知
	notifySet map[uint64]chan Complete
}

func newConnSource(msgFactory msgparser.Factory, conn transport.ConnAdapter, node ns.Node) *connSource {
	return &connSource{
		ConnAdapter: conn,
		localAddr:   conn.LocalAddr(),
		remoteAddr:  conn.RemoteAddr(),
		node:        node,
		parser:      msgFactory(msgparser.NewDefaultAllocator(), 4096),
		initSeq:     uint64(random.FastRand()),
		notifySet:   make(map[uint64]chan Complete, 1024),
	}
}

func (lc *connSource) GetMsgId() uint64 {
	return atomic.AddUint64(&lc.initSeq, 1)
}

func (lc *connSource) SwapNotifyChannel(notify map[uint64]chan Complete) map[uint64]chan Complete {
	lc.mu.Lock()
	old := lc.notifySet
	lc.notifySet = notify
	lc.mu.Unlock()
	return old
}

func (lc *connSource) BindNotifyChannel(msgId uint64, channel chan Complete) bool {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.notifySet == nil || lc.isHalfClosed() || lc.notifySet[msgId] != nil {
		return false
	}
	lc.notifySet[msgId] = channel
	return true
}

// takeNotify transfers exclusive ownership of a call to its reply or
// cancellation. A connection close claims all remaining calls via SwapNotifyChannel.
func (lc *connSource) takeNotify(id uint64, expected chan Complete) (chan Complete, bool) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	ch := lc.notifySet[id]
	if ch == nil || (expected != nil && expected != ch) {
		return nil, false
	}
	delete(lc.notifySet, id)
	return ch, len(lc.notifySet) == 0 && lc.isHalfClosed()
}

func (lc *connSource) HaveNWait() int {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return len(lc.notifySet)
}

func (lc *connSource) halfClose() (ableRelease bool, err error) {
	if !lc.halfClosed.CompareAndSwap(false, true) {
		return false, errors.New("LRPC: connection already closed")
	}
	return lc.HaveNWait() <= 0, nil
}

func (lc *connSource) isHalfClosed() bool {
	return lc.halfClosed.Load()
}

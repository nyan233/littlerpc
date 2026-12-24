package client

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	context2 "github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/container"
	"github.com/nyan233/littlerpc/core/middle/ns"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/utils/random"
)

type Complete struct {
	Message *message.Message
	Error   perror.LErrorDesc
}

// Client 可由多个 goroutine 共享，每个节点地址都有独立的连接池。
type Client struct {
	contextInitId uint64
	cfg           *Config
	engine        transport.ClientBuilder
	logger        logger.LLogger
	pluginManager *pluginManager
	eHandle       perror.LErrors
	ns            *ns.NameServer
	connCache     container.SyncMap118[string, *nodeConns]
	connMu        sync.Mutex // 只保护连接池成员和正在拨号的槽位，网络读写期间不持锁。
}

func New(opts ...Option) (*Client, error) {
	cfg := &Config{}
	WithDefault()(cfg)
	for _, opt := range opts {
		opt(cfg)
	}
	if cfg.MuxConnection < 1 {
		cfg.MuxConnection = 1
	}
	newEngine := transport.Manager.GetClientEngine(cfg.NetWork)
	if newEngine == nil {
		return nil, fmt.Errorf("LRPC: unregistered client transport %q", cfg.NetWork)
	}
	c := &Client{
		cfg:           cfg,
		engine:        newEngine(),
		logger:        cfg.Logger,
		eHandle:       cfg.ErrHandler,
		pluginManager: newPluginManager(cfg.Plugins),
		contextInitId: uint64(random.FastRand()),
		ns:            ns.NewNameServer(ns.Config{Storage: cfg.NsStorage, Scheme: cfg.NsScheme}),
	}
	events := c.engine.EventDriveInter()
	events.OnOpen(c.onOpen)
	events.OnClose(c.onClose)
	transport.BindReader(events, cfg.RegisterMPOnRead, c.onRead, c.onMessage)
	c.pluginManager.setupAll(c)
	return c, c.Start()
}

func (c *Client) GetLogger() logger.LLogger {
	return c.logger
}

func (c *Client) GetErrorHandler() perror.LErrors {
	return c.eHandle
}

func (c *Client) Start() error {
	if err := c.ns.Start(); err != nil {
		return err
	}
	return c.engine.Client().Start()
}

func (c *Client) Close() error {
	if err := c.engine.Client().Stop(); err != nil {
		return err
	}
	return c.ns.Close()
}

// Request2 的前 reqCount 个参数包含 RPC 上下文和业务参数，剩余参数是接收结果的指针。
// 取消时返回可由 errors.Is 识别的上下文错误。取消不会撤销已执行的服务端操作。
func (c *Client) Request2(service string, opts []CallOption, reqCount int, args ...interface{}) error {
	results := args[reqCount:]
	for i, result := range results {
		if reflect.ValueOf(result).Kind() != reflect.Pointer {
			panic(fmt.Sprintf("rsp %d type is not pointer", i))
		}
	}
	rpc, err := c.newCall(service, opts)
	if err != nil {
		return err
	}
	defer rpc.release()
	if err := rpc.exchangeArgs(args[:reqCount]); err != nil {
		return err
	}
	err = rpc.decodeValues(results...)
	if rpc.pluginCtx != nil {
		err = rpc.afterReceive(results, err)
	}
	return err
}

// Post 调用只有一个业务参数和一个业务返回值的方法，rsp 必须是指针。
func (c *Client) Post(service string, opts []CallOption, ctx *context2.Context, req, rsp interface{}) error {
	if kind := reflect.ValueOf(rsp).Kind(); kind != reflect.Pointer {
		panic(fmt.Sprintf("rsp %s type is not pointer", kind))
	}
	rpc, err := c.newCall(service, opts)
	if err != nil {
		return err
	}
	defer rpc.release()
	if rpc.pluginCtx != nil {
		// 普通 Post 的 []byte 仍需编码，插件用 *[]byte 区分它和透传请求。
		if data, ok := req.([]byte); ok {
			err = c.pluginManager.Request4C(rpc.pluginCtx, &data, rpc.request)
			req = data
		} else {
			err = c.pluginManager.Request4C(rpc.pluginCtx, req, rpc.request)
		}
		if err != nil {
			return err
		}
	}
	if err := rpc.exchangeValues(ctx, req); err != nil {
		return err
	}
	return rpc.afterReceive(rsp, rpc.decodeValues(rsp))
}

// RawCall decodes the response values without requiring their types or count.
// The first argument may be an RPC context or a standard Go context.
func (c *Client) RawCall(service string, opts []CallOption, args ...interface{}) ([]interface{}, error) {
	var ctx *context2.Context
	if len(args) > 0 {
		switch first := args[0].(type) {
		case *context2.Context:
			ctx = first
			args = args[1:]
		case context.Context:
			ctx = context2.NewContext(first)
			args = args[1:]
		}
	}
	if ctx == nil {
		ctx = context2.Background()
	}
	rpc, err := c.newCall(service, opts)
	if err != nil {
		return nil, err
	}
	defer rpc.release()
	if rpc.pluginCtx == nil {
		err = rpc.exchangeValues(ctx, args...)
	} else {
		err = rpc.exchangeArgs(append([]any{ctx}, args...))
	}
	if err != nil {
		return nil, err
	}
	results, err := rpc.decodeRaw()
	if rpc.pluginCtx != nil {
		err = rpc.afterReceive(results, err)
	}
	return results, err
}

// PostWithBytes 将已编码的 req 作为唯一业务参数发送，返回解压后的业务响应字节。
// req 的格式须与选用的 Codec 一致。响应由调用方持有，无业务返回值或载荷为空时返回 nil。
// 服务端返回多个业务值或调用失败时返回 nil 和错误。
func (c *Client) PostWithBytes(service string, opts []CallOption, ctx *context2.Context, req []byte) ([]byte, error) {
	rpc, err := c.newCall(service, opts)
	if err != nil {
		return nil, err
	}
	defer rpc.release()
	if rpc.pluginCtx != nil {
		if err := c.pluginManager.Request4C(rpc.pluginCtx, req, rpc.request); err != nil {
			return nil, err
		}
	}
	rpc.setContext(ctx)
	rpc.request.AppendPayloads(req)
	if err := rpc.exchange(); err != nil {
		return nil, err
	}
	return rpc.readBytes()
}

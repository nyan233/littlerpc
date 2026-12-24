package client

import (
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/middle/packer"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/internal/pool"
	"time"
)

type Config struct {
	// 服务器的地址
	// 当配置了地址解析器和负载均衡器的时候，此项将被忽略
	ServerAddr string
	// 使用的日志器
	Logger logger.LLogger
	// 连接池中的连接是否使用KeepAlive
	KeepAlive bool
	// 发送ping消息的间隔
	KeepAliveTimeout time.Duration
	// 底层使用的Goroutine池的大小
	PoolSize int32
	// 客户端使用的传输协议
	NetWork string
	// 字节流编码器
	Packer packer.Packer
	// 结构化数据编码器
	Codec codec.Codec
	// 每个节点地址按需建立的连接数，默认 1。每条连接都能并发处理多个请求。
	MuxConnection int
	// 连接上最后一个调用结束后，允许空闲的时间。非正值关闭空闲回收。
	IdleConnTimeout time.Duration
	// name server storage
	NsStorage ns.Storage
	// name scheme, hash/random/consistent-hash
	NsScheme string
	// 安装的插件
	Plugins []plugin.ClientPlugin
	// 可以生成自定义错误的工厂回调函数
	ErrHandler perror.LErrors
	// 自定义Goroutine Pool的建造器, 在客户端不推荐使用
	// 在不需要使用异步回调模式时可以关闭
	ExecPoolBuilder pool.TaskPoolBuilder[string]
	Writer          msgwriter.Writer
	ParserFactory   msgparser.Factory
	// 是否启用调试模式
	Debug bool
	// 自定义传输是否使用 OnRead，内置传输始终使用 OnRead
	RegisterMPOnRead bool
}

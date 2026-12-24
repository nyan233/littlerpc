package server

import (
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/metadata"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/internal/pool"
	"time"
)

type Config struct {
	// 使用的传输协议，默认使用 ddio_tcp
	NetWork   string
	Address   []string
	KeepAlive bool
	// ping-pong timeout
	KeepAliveTimeout time.Duration
	Logger           logger.LLogger
	// 使用的插件
	Plugins         []plugin.ServerPlugin
	ErrHandler      perror.LErrors
	PoolMinSize     int32
	PoolMaxSize     int32
	PoolBufferSize  int32
	ExecPoolBuilder pool.TaskPoolBuilder[string]
	Debug           bool
	ParserFactory   msgparser.Factory
	WriterFactory   msgwriter.Factory
	// Max 4GB, because low-level type is uint32
	ReadBufferSize  int
	WriteBufferSize int
	// 是否开启反射服务
	OpenReflection bool
	// 默认的Service配置
	DefaultProcessOption metadata.ProcessOption
	// 自定义传输是否使用 OnRead，内置传输始终使用 OnRead
	RegisterMPOnRead bool
}

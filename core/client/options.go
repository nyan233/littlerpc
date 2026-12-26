package client

import (
	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	msgwriter2 "github.com/nyan233/littlerpc/core/common/msgwriter"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/codec"
	"github.com/nyan233/littlerpc/core/middle/ns"
	"github.com/nyan233/littlerpc/core/middle/packer"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"time"
)

type Option func(config *Config)

func (opt Option) apply(config *Config) {
	opt(config)
}

// DirectConfig 这个接口不保证兼容性, 应该谨慎使用
// Config中的内容可能会变动, 或者被修改了语义
func DirectConfig(uCfg Config) Option {
	return func(config *Config) {
		*config = uCfg
	}
}

func WithDefault() Option {
	return func(config *Config) {
		WithCustomLogger(logger.DefaultLogger)(config)
		WithPacker(message.DefaultPacker)(config)
		WithCodec(message.DefaultCodec)(config)
		WithNetWork(transport.DDIOTCP)(config)
		WithMuxConnectionNumber(1)(config)
		WithIdleConnTimeout(time.Minute)(config)
		WithNoStackTrace()(config)
		WithPoolSize(0)(config)
		WithNoMuxWriter()(config)
		WithTraitMessageParser()(config)
	}
}

func WithJsonRpc2() Option {
	return func(config *Config) {
		WithJsonRpc2Writer()(config)
		WithCodec(message.DefaultCodec)
		WithPacker(message.DefaultPacker)
	}
}

func WithNetWork(network string) Option {
	return func(config *Config) {
		config.NetWork = network
	}
}

func WithDefaultKeepAlive() Option {
	return func(config *Config) {
		config.KeepAlive = true
		config.KeepAliveTimeout = time.Second * 120
	}
}

// WithKeepAlive enables connection-level Ping/Pong for native LRPC. Pings run
// every half timeout. A nonpositive timeout disables keep-alive.
func WithKeepAlive(timeOut time.Duration) Option {
	return func(config *Config) {
		config.KeepAlive = timeOut > 0
		config.KeepAliveTimeout = timeOut
	}
}

func WithCustomLogger(logger logger.LLogger) Option {
	return func(config *Config) {
		config.Logger = logger
	}
}

func WithPacker(scheme string) Option {
	return func(config *Config) {
		config.Packer = packer.Get(scheme)
	}
}

func WithCodec(scheme string) Option {
	return func(config *Config) {
		config.Codec = codec.Get(scheme)
	}
}

// WithMuxConnection(false) resets the per-node limit to one connection.
// Passing true preserves the configured limit.
func WithMuxConnection(ok bool) Option {
	return func(config *Config) {
		if !ok {
			config.MuxConnection = 1
		}
	}
}

// WithMuxConnectionNumber sets the number of connections per node address.
// Calls rotate through the connections, dialing each on first use. Values
// less than one use the default of one connection.
func WithMuxConnectionNumber(n int) Option {
	return func(config *Config) {
		config.MuxConnection = n
	}
}

// WithIdleConnTimeout closes a connection when it has had no active RPCs for d.
// The default is one minute. A non-positive duration disables idle cleanup.
func WithIdleConnTimeout(d time.Duration) Option {
	return func(config *Config) {
		config.IdleConnTimeout = d
	}
}

func WithProtocol(scheme string) Option {
	return func(config *Config) {
		config.NetWork = scheme
	}
}

func WithPoolSize(size int) Option {
	return func(config *Config) {
		if size == 0 {
			config.PoolSize = int32(size)
		}
	}
}

func WithPlugin(plugin plugin.ClientPlugin) Option {
	return func(config *Config) {
		config.Plugins = append(config.Plugins, plugin)
	}
}

func WithStackTrace() Option {
	return WithErrHandler(errorhandler.NewStackTrace())
}

func WithNoStackTrace() Option {
	return WithErrHandler(errorhandler.DefaultErrHandler)
}

func WithErrHandler(eh perror.LErrors) Option {
	return func(config *Config) {
		config.ErrHandler = eh
	}
}

func WithTraitMessageParser() Option {
	return WithMessageParser(msgparser.DefaultParser)
}

func WithMessageParser(scheme string) Option {
	return func(config *Config) {
		config.ParserFactory = msgparser.Get(scheme)
	}
}

func WithMessageWriter(writer msgwriter2.Writer) Option {
	return func(config *Config) {
		config.Writer = writer
	}
}

func WithNoMuxWriter() Option {
	return WithMessageWriter(msgwriter2.NewLRPCNoMux())
}

func WithMuxWriter() Option {
	return WithMessageWriter(msgwriter2.NewLRPCMux())
}

func WithJsonRpc2Writer() Option {
	return WithMessageWriter(msgwriter2.NewJsonRPC2())
}

func WithMessageParserOnRead() Option {
	return func(config *Config) {
		config.RegisterMPOnRead = true
	}
}

func WithNsSchemeHash() Option {
	return func(config *Config) {
		config.NsScheme = ns.SchemeHash
	}
}

func WithNsSchemeRandom() Option {
	return func(config *Config) {
		config.NsScheme = ns.SchemeRandom
	}
}

func WithNsSchemeConsistentHash() Option {
	return func(config *Config) {
		config.NsScheme = ns.SchemeConsistentHash
	}
}

func WithNsStorage(storage ns.Storage) Option {
	return func(config *Config) {
		config.NsStorage = storage
	}
}

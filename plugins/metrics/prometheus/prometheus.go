package prometheus

import (
	"errors"
	"log"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/nyan233/littlerpc/core/common/context"
	"github.com/nyan233/littlerpc/core/middle/plugin"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Exporter struct {
	plugin.AbstractServer
	traffic *prometheus.CounterVec
	counter *prometheus.CounterVec
	server  *http.Server
	addr    net.Addr
}

// NewServer 保留原有插件入口。需要处理监听错误或关闭指标服务时可使用 Listen。
func NewServer(addr string) plugin.ServerPlugin {
	exp, err := Listen(addr)
	if err != nil {
		panic(err)
	}
	return exp
}

// Listen 启动独立的指标服务，监听成功后即可将返回值传给 server.WithPlugin。
func Listen(addr string) (*Exporter, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	labels := []string{"addr", "service", "type"}
	exp := &Exporter{
		addr: listener.Addr(),
		traffic: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "traffic",
			Help: "RPC 收发消息的字节数",
		}, labels),
		counter: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "counter",
			Help: "RPC 服务调用次数",
		}, labels),
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(exp.traffic, exp.counter)
	exp.server = &http.Server{
		Handler:           promhttp.HandlerFor(registry, promhttp.HandlerOpts{}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := exp.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("prometheus: %v", err)
		}
	}()
	return exp, nil
}

// Addr 返回实际监听地址，包括使用端口 0 时分配的端口。
func (e *Exporter) Addr() net.Addr { return e.addr }

// Close 关闭指标服务。
func (e *Exporter) Close() error { return e.server.Close() }

func localAddr(ctx *context.Context) string {
	if ctx.LocalAddr == nil {
		return ""
	}
	return ctx.LocalAddr.String()
}

func (e *Exporter) Receive4S(ctx *context.Context, msg *message.Message) perror.LErrorDesc {
	if msg.GetMsgType() != message.Call {
		return nil
	}
	addr := localAddr(ctx)
	e.traffic.WithLabelValues(addr, ctx.ServiceName, "recv").Add(float64(msg.Length()))
	e.counter.WithLabelValues(addr, ctx.ServiceName, "call_all").Inc()
	return nil
}

// 这些阶段的错误会中止正常回包流程，不会再进入 AfterSend4S。
func (e *Exporter) recordError(ctx *context.Context, err perror.LErrorDesc) perror.LErrorDesc {
	if err != nil {
		e.counter.WithLabelValues(localAddr(ctx), ctx.ServiceName, "call_failed").Inc()
	}
	return nil
}

func (e *Exporter) Call4S(ctx *context.Context, _ []reflect.Value, err perror.LErrorDesc) perror.LErrorDesc {
	return e.recordError(ctx, err)
}

func (e *Exporter) AfterCall4S(ctx *context.Context, _, _ []reflect.Value, err perror.LErrorDesc) perror.LErrorDesc {
	return e.recordError(ctx, err)
}

func (e *Exporter) Send4S(ctx *context.Context, _ *message.Message, err perror.LErrorDesc) perror.LErrorDesc {
	return e.recordError(ctx, err)
}

func (e *Exporter) AfterSend4S(ctx *context.Context, msg *message.Message, err perror.LErrorDesc) perror.LErrorDesc {
	if msg == nil || msg.GetMsgType() != message.Return {
		return nil
	}
	if err != nil {
		return e.recordError(ctx, err)
	}
	addr := localAddr(ctx)
	e.traffic.WithLabelValues(addr, ctx.ServiceName, "send").Add(float64(msg.Length()))
	// 业务方法返回的错误随响应发送，写入成功也要计入失败。
	status := "call_complete"
	if code := msg.MetaData.Load(message.ErrorCode); code != "" && code != strconv.Itoa(perror.Success) {
		status = "call_failed"
	}
	e.counter.WithLabelValues(addr, ctx.ServiceName, status).Inc()
	return nil
}

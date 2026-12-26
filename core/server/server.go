package server

import (
	"context"
	"errors"
	"fmt"
	context2 "github.com/nyan233/littlerpc/core/common/context"
	errno "github.com/nyan233/littlerpc/core/protocol/error"
	"net"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/nyan233/littlerpc/core/common/inters"
	"github.com/nyan233/littlerpc/core/common/logger"
	"github.com/nyan233/littlerpc/core/common/metadata"
	"github.com/nyan233/littlerpc/core/common/msgparser"
	"github.com/nyan233/littlerpc/core/common/msgwriter"
	transport2 "github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/common/utils/debug"
	"github.com/nyan233/littlerpc/core/container"
	lerror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/stream"
	"github.com/nyan233/littlerpc/internal/pool"
)

const (
	_Stop    int64 = 1 << 3
	_Start   int64 = 1 << 4
	_Restart int64 = 1 << 6
)

type connSourceDesc struct {
	conn       transport2.ConnAdapter
	session    stream.Session
	sendSeq    atomic.Uint64
	Parser     msgparser.Parser
	read       func([]byte) (int, error)
	Writer     msgwriter.Writer
	writes     msgwriter.WriteQueue
	remoteAddr net.Addr
	localAddr  net.Addr
	ctxManager *contextManager
}

type Server struct {
	//	Server 提供的所有服务, 一个服务即一个API
	//	比如: /littlerpc/internal/reflection.GetHandler --> func (l *LittleRpcReflection) GetHandler(source string) MethodTable
	services *container.RCUMap[string, *metadata.Process]
	// Server 提供的所有资源, 一个资源即一组服务的集合
	// 主要供reflection使用
	sources *container.RCUMap[string, *metadata.Source]
	// 任务池
	taskPool pool.TaskPool[string]
	// logger
	logger logger.LLogger
	// 注册的插件的管理器
	pManager *pluginManager
	// Error Handler
	eHandle lerror.LErrors
	// Server Global Event
	ev *event
	// 初始信息
	opts []Option
	// 用于原子更新
	config atomic.Pointer[Config]
}

func New(opts ...Option) *Server {
	server := new(Server)
	applyConfig(server, opts)
	server.ev = newEvent()
	server.services = container.NewRCUMap[string, *metadata.Process](128)
	server.sources = container.NewRCUMap[string, *metadata.Source](128)
	// init reflection service
	if server.config.Load().OpenReflection {
		err := server.RegisterClass(ReflectionSource, &LittleRpcReflection{server}, nil)
		if err != nil {
			panic(err)
		}
	}
	return server
}

func applyConfig(server *Server, opts []Option) {
	sc := &Config{}
	WithDefaultServer()(sc)
	for _, v := range opts {
		v(sc)
	}
	server.config.Store(sc)
	if sc.Logger != nil {
		server.logger = sc.Logger
	} else {
		server.logger = logger.DefaultLogger
	}
	// init ErrorHandler
	server.eHandle = sc.ErrHandler
	// init plugin manager
	server.pManager = newPluginManager(sc.Plugins)
	// New TaskPool
	if sc.ExecPoolBuilder != nil {
		server.taskPool = sc.ExecPoolBuilder.Builder(
			sc.PoolBufferSize, sc.PoolMinSize, sc.PoolMaxSize, debug.ServerRecover(server.logger))
	} else {
		server.taskPool = pool.NewTaskPool[string](
			sc.PoolBufferSize, sc.PoolMinSize, sc.PoolMaxSize, debug.ServerRecover(server.logger))
	}
}

func (s *Server) RegisterClass(source string, i interface{}, custom map[string]metadata.ProcessOption) error {
	type Setup func(ptr unsafe.Pointer)
	type SetupMethod struct {
		typ  unsafe.Pointer
		data Setup
	}

	if i == nil {
		return errors.New("register elem is nil")
	}
	src := &metadata.Source{}
	src.InstanceType = reflect.TypeOf(i)
	value := reflect.ValueOf(i)
	// 检查类型的名字是否正确
	if name := reflect.Indirect(value).Type().Name(); name == "" {
		return errors.New("the typ name is not defined")
	} else if name != "" && source == "" {
		source = name
	}
	// 检查是否有与该类型绑定的方法
	if value.NumMethod() == 0 {
		return errors.New("no bind receiver method")
	}
	// init map
	src.ProcessSet = make(map[string]*metadata.Process, src.InstanceType.NumMethod())
	rsType, rsIndex := s.scanRpcServer(src.InstanceType)
	var setup Setup
	for i := 0; i < src.InstanceType.NumMethod(); i++ {
		method := src.InstanceType.Method(i)
		if !method.IsExported() {
			continue
		}
		// 检查是否重写了RpcServer.Setup方法
		if rsType != nil {
			switch method.Name {
			case "Setup":
				// setup = value.Method(i).Interface().(func())
				// 如果使用以上方法设置setup func的debug时就看不见真正的执行代码
				// reflect.Value.Interface()在遇到Func类型时会使用makeMethodValue构造一个满足匿名函数定义的函数
				// 返回的函数不包含接收器, 可当成普通函数来使用, 运行时调用methodValueCall
				// debug RegisterClass时就会看不见原始函数的代码
				// 使用以下方式则不会, 因为获得的是原始的函数类型
				setupFun := *(*SetupMethod)(unsafe.Pointer(&method.Func))
				setup = setupFun.data
				continue
			case "HijackProcess":
				continue
			}
		}
		var opt *metadata.ProcessOption
		if option, ok := custom[method.Name]; ok {
			opt = &option
		}
		if err := s.registerProcess(src, method.Name, value.Method(i), opt); err != nil {
			return err
		}
	}
	eValue := value
	for eValue.Kind() == reflect.Ptr {
		eValue = eValue.Elem()
	}
	if rsType != nil && eValue.Field(rsIndex).CanSet() {
		eValue.Field(rsIndex).Set(reflect.ValueOf(RpcServer{
			Prefix: source,
			s:      s,
		}))
	}
	s.sources.Store(source, src)
	kvs := make([]container.RCUMapElement[string, *metadata.Process], 0, len(src.ProcessSet))
	for k, v := range src.ProcessSet {
		kvs = append(kvs, container.RCUMapElement[string, *metadata.Process]{
			Key:   fmt.Sprintf("%s.%s", source, k),
			Value: v,
		})
	}
	s.services.StoreMulti(kvs)
	if setup != nil {
		// offset := eValue.Type().Field(rsIndex).Offset
		// setup(unsafe.Pointer(uintptr(value.UnsafePointer()) + offset))
		setup(value.UnsafePointer())
	}
	return nil
}

func (s *Server) registerProcess(src *metadata.Source, process string, processValue reflect.Value, option *metadata.ProcessOption) error {
	mode, err := stream.Describe(processValue.Type())
	if err != nil {
		return fmt.Errorf("%s: %w", process, err)
	}
	processDesc := &metadata.Process{
		Stream: mode,
		Value:  processValue,
		Option: s.config.Load().DefaultProcessOption,
	}
	src.ProcessSet[process] = processDesc
	if option != nil {
		processDesc.Option = *option
	}
	// NOTE: 至少要有一个参数(*context.Context), 和一个返回值(error)
	if processValue.Type().NumIn() == 0 {
		panic(s.eHandle.LNewErrorDesc(errno.UnsafeOption, fmt.Sprintf("method arg list len < 1 : %s", process)))
	}
	if processValue.Type().In(0) != reflect.TypeOf(any((*context2.Context)(nil))) {
		panic(s.eHandle.LNewErrorDesc(errno.UnsafeOption, fmt.Sprintf("method first arg not is *context.Context : %s", process)))
	}
	if processValue.Type().NumOut() == 0 {
		panic(s.eHandle.LNewErrorDesc(errno.UnsafeOption, fmt.Sprintf("method return list len < 1 : %s", process)))
	}
	if !(processValue.Type().Out(processValue.Type().NumOut()-1) == reflect.TypeOf((*error)(nil)).Elem()) {
		panic(s.eHandle.LNewErrorDesc(errno.UnsafeOption, fmt.Sprintf("method last return value not impl error : %s", process)))
	}
	for j := 0; j < processValue.Type().NumIn(); j++ {
		processDesc.ArgsType = append(processDesc.ArgsType, processValue.Type().In(j))
	}
	if mode != stream.Unary {
		processDesc.Option = metadata.ProcessOption{}
		return nil
	}
	// NOTE: 2025/07/27 method first arg must is *context.Context
	jOffset := 1
	if !processDesc.Option.CompleteReUsage {
		goto asyncCheck
	}
	for j := 0 + jOffset; j < processValue.Type().NumIn(); j++ {
		typ := processValue.Type().In(j)
		if !typ.Implements(reflect.TypeOf((*inters.Reset)(nil)).Elem()) {
			processDesc.Option.CompleteReUsage = false
			goto asyncCheck
		}
	}
	processDesc.Pool = sync.Pool{
		New: func() interface{} {
			// NOTE: 2025/07/27 method first arg must is *context.Context
			inputs := allocValueFromArgsType(processDesc.ArgsType, func(idx int) bool {
				return !(idx < 1)
			}, allocDefaultNewFunc)
			inputs[0] = reflect.ValueOf(context2.NewContext(context.Background()))
			return inputs
		},
	}
asyncCheck:
	if processDesc.Option.SyncCall {
		// TODO nop
	}
	return nil
}

func (s *Server) scanRpcServer(typ reflect.Type) (reflect.Type, int) {
	for typ.Kind() == reflect.Ptr {
		typ = typ.Elem()
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.Anonymous {
			continue
		}
		if field.Type.Kind() != reflect.Struct {
			continue
		}
		if field.Type == reflect.TypeOf(RpcServer{}) {
			return field.Type, i
		}
	}
	return nil, -1
}

func (s *Server) RegisterAnonymousFunc(service string, fn interface{}, option *metadata.ProcessOption) error {
	if service == "" {
		return errors.New("service name is empty")
	}
	if reflect.TypeOf(fn).Kind() != reflect.Func {
		return errors.New("register type not a function")
	}
	source, ok := s.sources.LoadOk(AnonymousSource)
	if !ok {
		return errors.New("source not found")
	}
	if err := s.registerProcess(source, service, reflect.ValueOf(fn), option); err != nil {
		return err
	}
	process := source.ProcessSet[service]
	if process == nil {
		return errors.New("register failed process is empty")
	}
	s.services.Store(fmt.Sprintf("%s.%s", AnonymousSource, service), process)
	return nil
}

func (s *Server) Service() error {
	if !s.ev.Entry(int(_Start)) {
		return errors.New("server already running")
	}
	return s.service()
}

// 普通 RPC 交给工作协程处理。减少同时轮询的 reactor，让每次 OnRead
// 可以读到更多完整请求。同步方法直接占用 reactor，保留 ddio 的默认并行度。
func (s *Server) readReactors(procs int) int {
	sc := s.config.Load()
	if sc.NetWork != transport2.DDIOTCP && sc.NetWork != transport2.DDIOUDS {
		return 0
	}
	if sc.DefaultProcessOption.SyncCall {
		return 0
	}
	reactors := (procs + 3) / 4
	s.services.Range(func(_ string, method *metadata.Process) bool {
		if method.Option.SyncCall {
			reactors = 0
			return false
		}
		return true
	})
	return reactors
}

func (s *Server) service() (err error) {
	done, ack, ok := s.ev.Wait()
	if !ok {
		_ = s.taskPool.Stop()
		return errors.New("wait event failed")
	}
	defer ack()
	defer func() {
		if stopErr := s.taskPool.Stop(); err == nil {
			err = stopErr
		}
	}()

	sc := s.config.Load()
	newEngine := transport2.Manager.GetServerEngine(sc.NetWork)
	if newEngine == nil {
		return fmt.Errorf("LRPC: unregistered server transport %q", sc.NetWork)
	}
	builder := newEngine(transport2.NetworkServerConfig{
		Addrs:     sc.Address,
		KeepAlive: sc.KeepAlive,
		Reactors:  s.readReactors(runtime.GOMAXPROCS(0)),
	})
	events := builder.EventDriveInter()
	events.OnClose(s.onClose)
	events.OnOpen(s.onOpen)
	transport2.BindReader(events, sc.RegisterMPOnRead, s.onRead, s.onMessage)
	engine := builder.Server()
	s.pManager.setupAll(s)
	if err := engine.Start(); err != nil {
		return err
	}
	<-done
	return engine.Stop()
}

func (s *Server) Stop() error {
	if !(s.ev.Complete(int(_Start)) || s.ev.Complete(int(_Restart))) {
		return errors.New("server in unknown state")
	}
	return nil
}

// Restart TODO: 实现重启Server
func (s *Server) Restart(override bool, opts ...Option) error {
	if err := s.Stop(); err != nil {
		return err
	}
	s.ev.Entry(int(_Restart))
	if !override {
		s.opts = append(s.opts, opts...)
	} else {
		s.opts = opts
	}
	applyConfig(s, s.opts)
	return s.service()
}

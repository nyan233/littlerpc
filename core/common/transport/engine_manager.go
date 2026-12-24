package transport

import "github.com/nyan233/littlerpc/core/container"

const (
	DDIOTCP = "ddio_tcp"
	DDIOUDS = "ddio_uds"
)

var (
	Manager = &manager{}
)

type manager struct {
	serverEngineCollection container.SyncMap118[string, NewServerBuilder]
	clientEngineCollection container.SyncMap118[string, NewClientBuilder]
}

func (m *manager) RegisterServerEngine(scheme string, builder NewServerBuilder) {
	m.serverEngineCollection.Store(scheme, builder)
}

func (m *manager) GetServerEngine(scheme string) NewServerBuilder {
	builder, _ := m.serverEngineCollection.LoadOk(scheme)
	return builder
}

func (m *manager) RegisterClientEngine(scheme string, builder NewClientBuilder) {
	m.clientEngineCollection.Store(scheme, builder)
}

func (m *manager) GetClientEngine(scheme string) NewClientBuilder {
	builder, _ := m.clientEngineCollection.LoadOk(scheme)
	return builder
}

func init() {
	registerDDIO(DDIOTCP, "tcp")
	registerDDIO(DDIOUDS, "unix")
}

func registerDDIO(scheme, network string) {
	Manager.RegisterServerEngine(scheme, func(config NetworkServerConfig) ServerBuilder {
		return &ddioEngine{network: network, addrs: config.Addrs, reactors: config.Reactors}
	})
	Manager.RegisterClientEngine(scheme, func() ClientBuilder {
		return &ddioEngine{network: network}
	})
}

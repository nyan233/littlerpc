package transport

type NetworkClientConfig struct {
	ServerAddr string
	KeepAlive  bool
}

type NetworkServerConfig struct {
	Addrs     []string
	KeepAlive bool
	Reactors  int // 0 使用传输层默认值
}

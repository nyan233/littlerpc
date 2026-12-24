package ns

import (
	"net"
	"strconv"
	"strings"
)

type fixedStorage struct {
	nodeList []Node
	updateCb func(key string, version int, nodeList []Node)
}

func NewFixedStorage(addrList []string) Storage {
	s := new(fixedStorage)
	for _, addr := range addrList {
		node := Node{Addr: addr, Priority: 1}
		// Unix socket 名称可以带 unix:// 前缀或包含冒号，保留原始地址交给传输层。
		host, port, err := net.SplitHostPort(strings.TrimPrefix(addr, "tcp://"))
		if err == nil {
			if portUint, err := strconv.ParseUint(port, 10, 16); err == nil {
				node.Ip = net.ParseIP(host)
				node.Port = uint32(portUint)
			}
		}
		s.nodeList = append(s.nodeList, node)
	}
	return s
}

func (f *fixedStorage) Start() error {
	f.updateCb("", 0, f.nodeList)
	return nil
}

func (f *fixedStorage) GetNodeList(key string) (int, []Node, error) {
	return 0, f.nodeList, nil
}

func (f *fixedStorage) SetUpdateCallback(f2 func(key string, version int, nodeList []Node)) {
	f.updateCb = f2
}

func (f *fixedStorage) SetNodeList(key string, version int, nodeList []Node) error {
	return nil
}

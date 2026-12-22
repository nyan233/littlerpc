package msgparser

import (
	"io"
	"syscall"

	"github.com/nyan233/littlerpc/core/common/inters"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

const (
	_ScanInit      int = iota // 初始化状态, 扫描到数据包的第1个Byte时
	_ScanMsgParse1            // 扫描基本信息状态, 扫描到描述数据包的基本信息, 这些信息可以确定数据包的长度/MsgId
	_ScanMsgParse2            // 扫描完整数据状态, 扫描完整数据包
	_ScanJSON                 // 扫描 JSON 对象直到外层闭合
)

const (
	DefaultBufferSize = 4096    // 4KB
	MaxBufferSize     = 1 << 20 // 1MB
	DefaultParser     = "lrpc-trait"
)

type ParserMessage struct {
	Message *message.Message
	// 没有Header特征的协议可以选定一个固定的虚拟值, 由Parser返回
	// 再将这个固定的虚拟值注册到Writer中以找到对应的Writer
	Header byte
}

type Factory func(msgAllocator Allocator, bufSize uint32) Parser

type Parser interface {
	// ParseOnReader 用于处理读事件可减少一次memcopy, reader返回的错误会停止解析, 所以
	// reader是包装了非阻塞的syscall的话不应该返回(syscall.EWOULDBLOCK | syscall.EINTR)等相关的错误
	ParseOnReader(reader func([]byte) (n int, err error)) (msgs []ParserMessage, err error)
	// Parse 处理数据的接口必须能够正确处理half-package
	// 也必须能处理有多个完整报文的数据, 在解析失败时返回对应的error
	Parse(data []byte) (msgs []ParserMessage, err error)
	// FreeMessage 用于释e返回的数据, 在Parse返回error时这个过程
	// 绝对不能被调用
	FreeMessage(msg *message.Message)
	FreeContainer(c []ParserMessage)
	inters.Reset
}

var (
	parserFactoryCollections = make(map[string]Factory)
)

func Register(scheme string, pf Factory) {
	if pf == nil {
		panic("parser factory is nil")
	}
	if scheme == "" {
		panic("parser scheme is empty")
	}
	parserFactoryCollections[scheme] = pf
}

func Get(scheme string) Factory {
	return parserFactoryCollections[scheme]
}

func DefaultReader(reader io.Reader) func(p []byte) (n int, err error) {
	// 单次读事件限制系统调用次数，达到上限时先解析已经读入的数据。
	const syscallLimit = 8
	return func(p []byte) (int, error) {
		var total int
		for count := 0; count < syscallLimit && total < len(p); count++ {
			readN, err := reader.Read(p[total:])
			if readN > 0 {
				total += readN
			}
			switch {
			case err == syscall.EINTR:
				continue
			case err == syscall.EAGAIN || err == syscall.EWOULDBLOCK:
				return total, nil
			case err != nil || readN == 0:
				return total, err
			}
		}
		return total, nil
	}
}

func init() {
	Register(DefaultParser, NewLRPCTrait)
}

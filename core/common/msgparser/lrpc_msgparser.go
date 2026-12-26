package msgparser

import (
	"errors"
	"fmt"
	"io"

	"github.com/nyan233/littlerpc/core/common/sharedpool"
	"github.com/nyan233/littlerpc/core/container"
	message2 "github.com/nyan233/littlerpc/core/protocol/message"
	mux2 "github.com/nyan233/littlerpc/core/protocol/message/mux"
	"github.com/nyan233/littlerpc/core/stream"
)

type muxAssemblyKey struct {
	StreamId uint32
	MsgId    uint64
}

type muxAssemblyBuffer struct {
	PayloadLength uint32
	RawBytes      *container.Slice[byte]
}

// TODO: 取消不必要的锁, 流数据都是顺序到来的, 锁没必要
// lRPCTrait 特征化Parser, 根据Header自动选择适合的Handler
type lRPCTrait struct {
	// 简单的分配器接口, 用于分配可复用的Message
	allocTor Allocator
	// 下一个状态的触发间隔, 也就是距离转移到下一个状态需要读取的数据量
	clickInterval int
	// 当前parser选中的handler
	handler MessageHandler
	// 当前在状态机中处于的状态
	state int
	// 单次解析数据的起始偏移量
	startOffset int
	// 行内指针, 指示在start-end中目前的解析处于哪个位置
	linePtr int
	// 单次解析数据的结束偏移量
	endOffset int
	// 消息的最小解析长度, 包括1Byte的Header
	msgBaseLen int
	// Mux Block按StreamId/MsgId重组, 内层LRPC Header只在首段解析一次
	muxAssemblies map[muxAssemblyKey]muxAssemblyBuffer
	// 存储尚未形成完整消息的半包数据
	halfBuffer container.ByteSlice
	jsonDepth  int
	jsonString bool
	jsonEscape bool
}

func NewLRPCTrait(allocTor Allocator, bufSize uint32) Parser {
	if bufSize > MaxBufferSize {
		bufSize = MaxBufferSize
	} else if bufSize == 0 {
		bufSize = DefaultBufferSize
	}
	return &lRPCTrait{
		allocTor:      allocTor,
		clickInterval: 1,
		state:         _ScanInit,
		muxAssemblies: make(map[muxAssemblyKey]muxAssemblyBuffer, 16),
		halfBuffer:    make([]byte, 0, bufSize),
	}
}

func (h *lRPCTrait) ParseOnReader(reader func([]byte) (n int, err error)) (msgs []ParserMessage, err error) {
	currentLen := h.halfBuffer.Len()
	// 半包占满缓冲区时按实际接收量逐步扩容，避免按报文声明的长度预分配。
	if currentLen == h.halfBuffer.Cap() {
		h.halfBuffer = append(h.halfBuffer, 0)[:currentLen]
	}
	dst := h.halfBuffer[currentLen:cap(h.halfBuffer)]
	readN, err := reader(dst)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if readN < 0 || readN > len(dst) {
		return nil, fmt.Errorf("invalid read count %d for buffer length %d", readN, len(dst))
	}
	h.halfBuffer = h.halfBuffer[:currentLen+readN]
	// Complete Mux blocks move into the assembly table, so a large message
	// can repeatedly fill a small socket buffer without leaving it full.
	// Grow only after an actual full read and copy just the unparsed suffix.
	const muxReadLimit = 32 << 10
	full := readN > 0 && readN == len(dst) && cap(h.halfBuffer) < muxReadLimit
	startsMux := full && h.halfBuffer[0] == mux2.Enabled
	msgs, err = h.parseFromHalfBuffer()
	if err == nil && full && (startsMux || len(h.muxAssemblies) > 0) {
		n := cap(h.halfBuffer) * 2
		if n > muxReadLimit {
			n = muxReadLimit
		}
		buf := make(container.ByteSlice, len(h.halfBuffer), n)
		copy(buf, h.halfBuffer)
		h.halfBuffer = buf
	}
	return msgs, err
}

// Parse io.Reader主要用来标识一个读取到半包的连接, 并不会真正去调用他的方法
func (h *lRPCTrait) Parse(data []byte) (msgs []ParserMessage, err error) {
	if h.clickInterval == 1 && len(data) == 0 {
		return nil, errors.New("data length == 0")
	}
	h.halfBuffer.Append(data)
	return h.parseFromHalfBuffer()
}

func (h *lRPCTrait) memSwap() {
	if !(h.startOffset+h.clickInterval > h.halfBuffer.Cap()) {
		return
	}

}

func (h *lRPCTrait) parseFromHalfBuffer() (msgs []ParserMessage, err error) {
	allMsg := h.allocTor.AllocContainer()
	allMsg.Reset()
	defer func() {
		if err != nil {
			h.ResetScan()
			for _, msg := range allMsg {
				h.allocTor.FreeMessage(msg.Message)
			}
			h.allocTor.FreeContainer(allMsg)
		}
	}()
	var ableParse bool
	var parseInterrupt bool
	for {
		if parseInterrupt {
			break
		}
		if ableParse && h.clickInterval > h.halfBuffer.Len()-h.startOffset {
			break
		}
		// 读到首字节或完整报头时也可能恰好用完数据，只有帧间才能清空缓冲区。
		if h.state == _ScanInit && h.halfBuffer.Len() == h.endOffset {
			h.halfBuffer.Reset()
			h.startOffset = 0
			h.endOffset = 0
			h.linePtr = 0
			h.msgBaseLen = 0
			return allMsg, nil
		}
		switch h.state {
		case _ScanInit:
			err := h.handleScanInit(&allMsg)
			if err != nil {
				return nil, err
			}
		case _ScanMsgParse1:
			next, err := h.handleScanParse1(&allMsg)
			if err != nil {
				return nil, err
			}
			if !next {
				parseInterrupt = true
			} else {
				ableParse = true
			}
		case _ScanMsgParse2:
			next, err := h.handleScanParse2(&allMsg)
			if err != nil {
				return nil, err
			}
			if !next {
				parseInterrupt = true
			} else {
				ableParse = true
			}
		case _ScanJSON:
			next, err := h.handleScanJSON(&allMsg)
			if err != nil {
				return nil, err
			}
			parseInterrupt = !next
			ableParse = ableParse || next
		}
	}
	// Compact the consumed prefix even if the next block is short by less
	// than its header. clickInterval counts from linePtr, not startOffset.
	if h.startOffset > 0 {
		h.halfBuffer = h.halfBuffer[:copy(h.halfBuffer, h.halfBuffer[h.startOffset:])]
		h.endOffset -= h.startOffset
		h.linePtr -= h.startOffset
		h.startOffset = 0
		h.msgBaseLen = 0
	}
	return allMsg, nil
}

func (h *lRPCTrait) handleScanInit(allMsg *container.Slice[ParserMessage]) (err error) {
	switch h.halfBuffer[h.startOffset] {
	case ' ', '\t', '\r', '\n':
		h.startOffset++
		h.endOffset++
		h.linePtr++
		return nil
	}
	if handler := GetHandler(h.halfBuffer[h.startOffset]); handler != nil {
		h.handler = handler
	} else {
		return errors.New(fmt.Sprintf("MagicNumber no MessageHandler -> %d", (h.halfBuffer)[0]))
	}
	if _, ok := h.handler.(*jsonRpc2Handler); ok {
		h.state = _ScanJSON
		return nil
	}
	h.state = _ScanMsgParse1
	opt, baseLen := h.handler.BaseLen()
	if opt == SingleRequest {
		msg := h.allocTor.AllocMessage()
		msg.Reset()
		defer func() {
			if err != nil {
				h.allocTor.FreeMessage(msg)
			}
			h.ResetScan()
		}()
		action, err := h.handler.Unmarshal(h.halfBuffer, msg)
		if err != nil {
			return err
		}
		h.linePtr = h.halfBuffer.Len()
		h.endOffset = h.halfBuffer.Len()
		err = h.handleAction(action, h.halfBuffer, msg, allMsg)
		if err != nil {
			return err
		}
		return nil
	}
	h.msgBaseLen = baseLen
	h.clickInterval = baseLen - 1
	h.endOffset++
	h.linePtr++
	return nil
}

func (h *lRPCTrait) handleScanJSON(allMsg *container.Slice[ParserMessage]) (bool, error) {
	for h.linePtr < len(h.halfBuffer) {
		b := h.halfBuffer[h.linePtr]
		h.linePtr++
		if h.jsonString {
			switch {
			case h.jsonEscape:
				h.jsonEscape = false
			case b == '\\':
				h.jsonEscape = true
			case b == '"':
				h.jsonString = false
			}
			continue
		}
		switch b {
		case '"':
			h.jsonString = true
		case '{':
			h.jsonDepth++
		case '}':
			h.jsonDepth--
			if h.jsonDepth == 0 {
				h.endOffset = h.linePtr
				h.clickInterval = 0
				return h.handleScanParse2(allMsg)
			}
		}
	}
	return false, nil
}

func (h *lRPCTrait) handleScanParse1(allMsg *container.Slice[ParserMessage]) (next bool, err error) {
	interval := h.halfBuffer.Len() - h.linePtr
	if interval < 0 {
		return false, errors.New("no read buf")
	}
	if interval < h.clickInterval {
		return false, nil
	}
	interval = h.clickInterval
	h.linePtr += interval
	h.endOffset += interval
	h.clickInterval = 0
	_, baseLen := h.handler.BaseLen()
	base := h.halfBuffer[h.startOffset:h.endOffset]
	length := h.handler.MessageLength(base)
	if length < baseLen {
		return false, errors.New("invalid message length")
	}
	if base[0] == message2.MagicNumber && stream.IsFrame(base[1]) && uint32(length) > stream.MaxFrameSize(base[1]) {
		return false, stream.ErrTooLarge
	}
	h.clickInterval = length - baseLen
	h.state = _ScanMsgParse2
	next = true
	return
}

func (h *lRPCTrait) handleScanParse2(allMsg *container.Slice[ParserMessage]) (next bool, err error) {
	interval := h.halfBuffer.Len() - h.linePtr
	if interval < 0 {
		return false, errors.New("no read buf")
	}
	if interval < h.clickInterval {
		return false, nil
	}
	interval = h.clickInterval
	h.linePtr += interval
	h.endOffset += interval
	h.clickInterval = 0
	if _, ok := h.handler.(*muxHandler); ok {
		err = h.handleMuxBlock(h.halfBuffer[h.startOffset:h.endOffset], allMsg)
		if err != nil {
			return false, err
		}
		h.ResetScan()
		h.startOffset = h.endOffset
		return true, nil
	}
	msg := h.allocTor.AllocMessage()
	msg.Reset()
	action, err := h.handler.Unmarshal(h.halfBuffer[h.startOffset:h.endOffset], msg)
	if err != nil {
		h.allocTor.FreeMessage(msg)
		return false, err
	}
	err = h.handleAction(action, h.halfBuffer, msg, allMsg)
	if err != nil {
		h.allocTor.FreeMessage(msg)
		return false, err
	}
	h.ResetScan()
	h.startOffset = h.endOffset
	next = true
	return
}

func (h *lRPCTrait) FreeMessage(msg *message2.Message) {
	h.allocTor.FreeMessage(msg)
}

func (h *lRPCTrait) FreeContainer(c []ParserMessage) {
	h.allocTor.FreeContainer(c)
}

func (h *lRPCTrait) Reset() {
	h.ResetScan()
	for key := range h.muxAssemblies {
		h.deleteMuxAssemblyBuffer(key)
	}
}

func (h *lRPCTrait) ResetScan() {
	h.handler = nil
	h.clickInterval = 1
	h.state = _ScanInit
	h.jsonDepth = 0
	h.jsonString = false
	h.jsonEscape = false
}

func (h *lRPCTrait) deleteMuxAssemblyBuffer(key muxAssemblyKey) {
	assembly := h.muxAssemblies[key]
	if assembly.RawBytes != nil {
		sharedpool.PutBytes(assembly.RawBytes)
	}
	h.muxAssemblies[key] = muxAssemblyBuffer{}
	delete(h.muxAssemblies, key)
}

func (h *lRPCTrait) handleMuxBlock(data []byte, allMsg *container.Slice[ParserMessage]) error {
	var block mux2.Block
	if err := mux2.Unmarshal(data, &block); err != nil {
		return err
	}

	key := muxAssemblyKey{StreamId: block.GetStreamId(), MsgId: block.GetMsgId()}
	assembly, ok := h.muxAssemblies[key]
	if !ok {
		assembly.RawBytes = sharedpool.GetBytes()
		assembly.RawBytes.Reset()
		// 让重组表立即持有 Buffer 所有权, 单 Block 完成或解析失败时也能归还到池中。
		h.muxAssemblies[key] = assembly
	}
	assembly.RawBytes.Append(block.GetPayloads())

	if assembly.PayloadLength == 0 {
		if assembly.RawBytes.Len() < message2.BaseLen {
			h.muxAssemblies[key] = assembly
			return nil
		}
		var header message2.Message
		if err := message2.UnmarshalFromMux(*assembly.RawBytes, &header); err != nil {
			h.deleteMuxAssemblyBuffer(key)
			return err
		}
		if stream.IsFrame(header.GetMsgType()) && header.Length() > stream.MaxFrameSize(header.GetMsgType()) {
			h.deleteMuxAssemblyBuffer(key)
			return stream.ErrTooLarge
		}
		assembly.PayloadLength = header.Length()
		if assembly.PayloadLength < message2.BaseLen {
			h.deleteMuxAssemblyBuffer(key)
			return fmt.Errorf("invalid mux message length: %d", assembly.PayloadLength)
		}
		if assembly.RawBytes.Cap() < int(assembly.PayloadLength) {
			oldBuffer := assembly.RawBytes
			grown := make(container.Slice[byte], oldBuffer.Len(), assembly.PayloadLength)
			copy(grown, *oldBuffer)
			assembly.RawBytes = &grown
			sharedpool.PutBytes(oldBuffer)
			h.muxAssemblies[key] = assembly
		}
	}

	switch received := uint32(assembly.RawBytes.Len()); {
	case received < assembly.PayloadLength:
		h.muxAssemblies[key] = assembly
		return nil
	case received > assembly.PayloadLength:
		h.deleteMuxAssemblyBuffer(key)
		return fmt.Errorf("mux message length overflow: got %d, want %d", received, assembly.PayloadLength)
	}

	msg := h.allocTor.AllocMessage()
	msg.Reset()
	if err := message2.Unmarshal(*assembly.RawBytes, msg); err != nil {
		h.allocTor.FreeMessage(msg)
		h.deleteMuxAssemblyBuffer(key)
		return err
	}
	h.deleteMuxAssemblyBuffer(key)
	*allMsg = append(*allMsg, ParserMessage{
		Message: msg,
		Header:  mux2.Enabled,
	})
	return nil
}

func (h *lRPCTrait) handleAction(action Action, buf container.ByteSlice, msg *message2.Message, allMsg *container.Slice[ParserMessage]) error {
	if action != UnmarshalComplete {
		return fmt.Errorf("unsupported parser action: %d", action)
	}
	*allMsg = append(*allMsg, ParserMessage{
		Message: msg,
		Header:  buf[h.startOffset],
	})
	return nil
}

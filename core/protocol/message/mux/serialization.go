package mux

import (
	"encoding/binary"
	"github.com/nyan233/littlerpc/core/container"
	. "github.com/nyan233/littlerpc/core/protocol"
	message2 "github.com/nyan233/littlerpc/core/protocol/message"
)

// Marshal 与message.Marshal不同, 该函数没有任何副作用
func Marshal(msg *Block, payloads *container.Slice[byte]) {
	start := payloads.Len()
	payloads.Append(make([]byte, BlockBaseLen))
	(*payloads)[start+0] = msg.Flags
	binary.BigEndian.PutUint32((*payloads)[start+1:start+5], msg.StreamId)
	binary.BigEndian.PutUint64((*payloads)[start+5:start+13], msg.MsgId)
	binary.BigEndian.PutUint16((*payloads)[start+13:start+15], msg.PayloadLength)
	payloads.Append(msg.Payloads)
	return
}

func Unmarshal(data container.Slice[byte], msg *Block) error {
	if data.Len() < BlockBaseLen {
		return ErrBadMessage
	}
	msg.Flags = data[0]
	data = data[1:]
	msg.StreamId = binary.BigEndian.Uint32(data[:4])
	data = data[4:]
	msg.MsgId = binary.BigEndian.Uint64(data[:8])
	data = data[8:]
	msg.PayloadLength = binary.BigEndian.Uint16(data[:2])
	msg.Payloads.Reset()
	msg.Payloads = data[2:]
	return nil
}

// MarshalBlocks encodes consecutive blocks into muxBuf. Only the last block
// may be short. The caller can reuse noMuxBuf as soon as this returns.
func MarshalBlocks(msg *message2.Message, noMuxBuf, muxBuf *container.Slice[byte], base Block) (int, error) {
	noMuxBuf.Reset()
	muxBuf.Reset()
	if err := message2.Marshal(msg, noMuxBuf); err != nil {
		return 0, err
	}
	// Advance a local cursor. Slicing the pooled buffer itself would lose
	// the consumed capacity on every subsequent reuse.
	data := *noMuxBuf
	noMuxBuf.Reset()
	nBlock := (len(data) + MaxPayloadSizeOnMux - 1) / MaxPayloadSizeOnMux
	if size := len(data) + nBlock*BlockBaseLen; muxBuf.Cap() < size {
		*muxBuf = make(container.Slice[byte], 0, size)
	}
	for len(data) > 0 {
		n := len(data)
		if n > MaxPayloadSizeOnMux {
			n = MaxPayloadSizeOnMux
		}
		base.SetPayloads(data[:n])
		Marshal(&base, muxBuf)
		data = data[n:]
	}
	return nBlock, nil
}

// MarshalIteratorFromMessage buf1在返回时可以回收, buf2需要迭代器完成工作时才可回收
// base Block中需要有除Payloads&PayloadLength之外的所有信息
func MarshalIteratorFromMessage(msg *message2.Message, noMuxBuf, muxBuf *container.Slice[byte], base Block) (*container.Iterator[[]byte], error) {
	nBlock, err := MarshalBlocks(msg, noMuxBuf, muxBuf, base)
	if err != nil {
		return nil, err
	}
	iter := container.NewIterator[[]byte](nBlock, true, func(current int) []byte {
		start := current * MaxBlockSize
		payloadLength := binary.BigEndian.Uint16((*muxBuf)[start+13 : start+15])
		return (*muxBuf)[start : start+15+int(payloadLength)]
	}, func() {
		return
	})
	return iter, nil
}

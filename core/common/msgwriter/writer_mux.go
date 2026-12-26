package msgwriter

import (
	"fmt"

	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/sharedpool"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	mux2 "github.com/nyan233/littlerpc/core/protocol/message/mux"
	"github.com/nyan233/littlerpc/core/utils/random"
)

type lRPCMux struct{}

func NewLRPCMux(writers ...Writer) Writer {
	return &lRPCMux{}
}

func (l *lRPCMux) Header() []byte {
	return []byte{mux2.Enabled}
}

// Bound one turn even without contention. Under contention each large
// message rejoins the back of its queue after a smaller batch.
const (
	maxBatchBlocks  = (32 << 10) / mux2.MaxBlockSize
	contendedBlocks = 8
)

func (l *lRPCMux) Write(arg Argument, header byte) perror.LErrorDesc {
	if err := encoder(arg); err != nil {
		return err
	}
	scratch := sharedpool.GetBytes()
	wire := sharedpool.GetBytes()
	defer sharedpool.PutBytes(wire)
	_, err := mux2.MarshalBlocks(arg.Message, scratch, wire, mux2.Block{
		Flags:    mux2.Enabled,
		StreamId: random.FastRand(),
		MsgId:    arg.Message.GetMsgId(),
	})
	sharedpool.PutBytes(scratch)
	if err != nil {
		return arg.EHandle.LWarpErrorDesc(errorhandler.ErrMessageEncoding, fmt.Sprintf("encode mux message: %v", err))
	}
	if q := arg.Queue; q != nil && !q.muxUsed.Load() {
		q.muxUsed.Store(true)
	}
	small := len(*wire) <= mux2.MaxBlockSize
	for data := *wire; len(data) > 0; {
		batch, writeErr := arg.writeMuxBatch(data, small)
		if writeErr != nil {
			return writeErr
		}
		if arg.OnDebug != nil {
			arg.OnDebug(batch, true)
		}
		if arg.OnComplete != nil {
			arg.OnComplete(batch, nil)
		}
		data = data[len(batch):]
	}
	return nil
}

// Only the socket write owns a turn. Callbacks may themselves write to the
// connection and retain their original one-callback-per-block contract.
func (arg *Argument) writeMuxBatch(data []byte, small bool) ([]byte, perror.LErrorDesc) {
	blocks := maxBatchBlocks
	if q := arg.Queue; q != nil {
		if q.acquire(small) {
			blocks = contendedBlocks
		}
		defer q.release(small)
	}
	if arg.OnDebug != nil || arg.OnComplete != nil {
		blocks = 1
	}
	if limit := blocks * mux2.MaxBlockSize; len(data) > limit {
		data = data[:limit:limit]
	}
	n, err := arg.Conn.Write(data)
	if err != nil {
		return nil, arg.EHandle.LWarpErrorDesc(errorhandler.ErrConnection, fmt.Sprintf("write mux message: %v", err))
	}
	if n != len(data) {
		return nil, arg.EHandle.LWarpErrorDesc(errorhandler.ErrConnection, fmt.Sprintf("short mux write: %d of %d", n, len(data)))
	}
	return data, nil
}

func (l *lRPCMux) Reset() {
	return
}

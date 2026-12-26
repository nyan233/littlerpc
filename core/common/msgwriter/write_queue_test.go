package msgwriter

import (
	"bytes"
	"encoding/binary"
	"io"
	"runtime"
	"testing"
	"time"

	"github.com/nyan233/littlerpc/core/common/errorhandler"
	"github.com/nyan233/littlerpc/core/common/transport"
	"github.com/nyan233/littlerpc/core/middle/packer"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
	"github.com/nyan233/littlerpc/core/protocol/message/mux"
)

type batchConn struct {
	transport.NilConn
	write func([]byte) (int, error)
}

func (c *batchConn) Write(p []byte) (int, error) { return c.write(p) }

func batchArgument(conn transport.ConnAdapter, q *WriteQueue, id uint64, size int) Argument {
	m := message.New()
	m.SetMsgId(id)
	m.SetMsgType(message.Call)
	m.AppendPayloads(bytes.Repeat([]byte{byte(id)}, size))
	return Argument{Message: m, Conn: conn, Queue: q, Encoder: packer.Get("text"), EHandle: errorhandler.DefaultErrHandler}
}

func waitForLine(t *testing.T, q *WriteQueue, line *writeLine, want int) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		n := 0
		q.mu.Lock()
		for w := line.head; w != nil; w = w.next {
			n++
		}
		q.mu.Unlock()
		if n == want {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("waiting for %d queued writes", want)
}

// A slow socket makes the order deterministic. A large message in progress,
// another large message, then two short writes. Neither class may monopolize
// the next two turns. Both large messages must be reassembled without gaps.
func TestMuxFairTurns(t *testing.T) {
	q := new(WriteQueue)
	writes := make(chan []byte, 8)
	resume := make(chan struct{})
	defer close(resume)
	c := &batchConn{write: func(p []byte) (int, error) {
		writes <- append([]byte(nil), p...)
		<-resume
		return len(p), nil
	}}
	done := make(chan error, 4)
	start := func(w Writer, id uint64, size int) {
		arg := batchArgument(c, q, id, size)
		go func() { done <- w.Write(arg, message.MagicNumber) }()
	}
	got := map[uint64][]byte{}
	read := func(id uint64, limit int) {
		t.Helper()
		var p []byte
		select {
		case p = <-writes:
		case <-time.After(3 * time.Second):
			t.Fatal("no progress")
		}
		if len(p) > limit*mux.MaxBlockSize {
			t.Fatalf("write %d exceeded %d blocks: %d", id, limit, len(p))
		}
		if id == 4 {
			if p[0] != message.MagicNumber || binary.BigEndian.Uint64(p[2:]) != 4 {
				t.Fatal("expected short NoMux write")
			}
			return
		}
		for len(p) > 0 {
			if len(p) < mux.BlockBaseLen || p[0] != mux.Enabled || binary.BigEndian.Uint64(p[5:]) != id {
				t.Fatalf("expected Mux message %d", id)
			}
			n := int(binary.BigEndian.Uint16(p[13:]))
			if n > mux.MaxPayloadSizeOnMux || len(p) < mux.BlockBaseLen+n {
				t.Fatal("write split a Mux block")
			}
			got[id] = append(got[id], p[mux.BlockBaseLen:mux.BlockBaseLen+n]...)
			p = p[mux.BlockBaseLen+n:]
		}
	}
	szA := (maxBatchBlocks+contendedBlocks+1)*mux.MaxPayloadSizeOnMux - 21
	szB := (contendedBlocks+1)*mux.MaxPayloadSizeOnMux - 21
	start(NewLRPCMux(), 1, szA)
	read(1, maxBatchBlocks)
	if len(got[1]) != maxBatchBlocks*mux.MaxPayloadSizeOnMux {
		t.Fatal("uncontended write did not fill one batch")
	}
	start(NewLRPCMux(), 2, szB)
	waitForLine(t, q, &q.bulk, 1)
	start(NewLRPCMux(), 3, 128)
	waitForLine(t, q, &q.small, 1)
	start(NewLRPCNoMux(), 4, 128)
	waitForLine(t, q, &q.small, 2)
	resume <- struct{}{}
	read(3, 1)
	waitForLine(t, q, &q.bulk, 2)
	resume <- struct{}{}
	read(2, contendedBlocks)
	resume <- struct{}{}
	read(4, 1)
	waitForLine(t, q, &q.bulk, 2)
	for _, id := range []uint64{1, 2, 1} {
		resume <- struct{}{}
		read(id, contendedBlocks)
	}
	resume <- struct{}{}
	for i := 0; i < 4; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("writer stuck")
		}
	}
	for id, size := range map[uint64]int{1: szA, 2: szB, 3: 128} {
		m := message.New()
		if err := message.Unmarshal(got[id], m); err != nil || !bytes.Equal(m.Payloads(), bytes.Repeat([]byte{byte(id)}, size)) {
			t.Fatalf("message %d invalid: %v", id, err)
		}
	}
}

func TestMuxBatchFailureReleasesTurn(t *testing.T) {
	for _, failure := range []error{nil, io.ErrClosedPipe} {
		q := new(WriteQueue)
		calls := 0
		c := &batchConn{write: func(p []byte) (int, error) {
			calls++
			if calls == 2 {
				return len(p) - 1, failure
			}
			return len(p), nil
		}}
		w := NewLRPCMux()
		err := w.Write(batchArgument(c, q, 1, 3*maxBatchBlocks*mux.MaxBlockSize), 0)
		if err == nil || err.Code() != perror.ConnectionErr || calls != 2 || q.busy {
			t.Fatalf("err=%v calls=%d busy=%v", err, calls, q.busy)
		}
		if err := w.Write(batchArgument(c, q, 2, 10), 0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMuxCallbacksObserveIndividualBlocks(t *testing.T) {
	q := new(WriteQueue)
	var writes, debug, complete int
	c := &batchConn{write: func(p []byte) (int, error) {
		writes++
		if len(p) > mux.MaxBlockSize {
			t.Fatal("batched callback")
		}
		return len(p), nil
	}}
	arg := batchArgument(c, q, 1, 30000)
	arg.OnDebug = func(p []byte, enabled bool) {
		debug++
		if !enabled || q.busy || p[0] != mux.Enabled || len(p) != mux.BlockBaseLen+int(binary.BigEndian.Uint16(p[13:])) {
			t.Fatal("bad debug callback")
		}
	}
	arg.OnComplete = func(p []byte, err perror.LErrorDesc) {
		complete++
		if err != nil || q.busy || debug != complete || len(p) == 0 {
			t.Fatal("bad completion")
		}
	}
	if err := NewLRPCMux().Write(arg, 0); err != nil {
		t.Fatal(err)
	}
	if writes != 22 || debug != writes || complete != writes {
		t.Fatal(writes, debug, complete)
	}
}

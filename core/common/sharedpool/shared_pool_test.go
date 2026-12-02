package sharedpool

import (
	"testing"

	"github.com/nyan233/littlerpc/core/protocol/message"
)

func TestGlobalBytesPoolResetsReusableSlice(t *testing.T) {
	slice := GetBytes()
	if slice == nil {
		t.Fatal("GetBytes returned nil")
	}
	slice.Append([]byte("reused bytes"))

	PutBytes(slice)
	if slice.Len() != 0 {
		t.Fatalf("PutBytes kept length %d, want 0", slice.Len())
	}

	slice = GetBytes()
	if slice == nil {
		t.Fatal("GetBytes returned nil after PutBytes")
	}
	slice.Append([]byte("next"))
	if got := string(*slice); got != "next" {
		t.Fatalf("reused bytes contain %q, want %q", got, "next")
	}
	PutBytes(slice)
}

func TestGlobalMessagePoolReturnsResetMessage(t *testing.T) {
	msg := GetMessage()
	if msg == nil {
		t.Fatal("GetMessage returned nil")
	}
	msg.SetMsgType(message.Return)
	msg.SetMsgId(99)
	msg.SetServiceName("service.Method")
	msg.MetaData.Store("key", "value")
	msg.AppendPayloads([]byte("payload"))

	PutMessage(msg)
	if msg.GetMsgType() != 0 || msg.GetMsgId() != 0 || msg.GetServiceName() != "" {
		t.Fatalf("PutMessage did not reset message header: type=%d id=%d service=%q",
			msg.GetMsgType(), msg.GetMsgId(), msg.GetServiceName())
	}
	payloads := msg.Payloads()
	if msg.MetaData.Len() != 0 || payloads.Len() != 0 {
		t.Fatalf("PutMessage did not reset message contents: metadata=%d payload=%d",
			msg.MetaData.Len(), payloads.Len())
	}

	msg = GetMessage()
	if msg == nil || msg.MetaData == nil {
		t.Fatal("GetMessage returned an unusable message after PutMessage")
	}
	PutMessage(msg)
}

func TestContainerPoolResetsSlices(t *testing.T) {
	pool := NewContainerPool[int](4)
	values := pool.Get()
	if values == nil {
		t.Fatal("ContainerPool.Get returned nil")
	}
	values.Append([]int{1, 2, 3})

	pool.Put(values)
	if values.Len() != 0 {
		t.Fatalf("ContainerPool.Put kept length %d, want 0", values.Len())
	}

	values = pool.Get()
	if values == nil || values.Len() != 0 {
		t.Fatal("ContainerPool.Get returned a nil or non-empty slice")
	}
	pool.Put(values)
}

func TestPoolsIgnoreNilOnPut(t *testing.T) {
	PutBytes(nil)
	PutMessage(nil)
	NewContainerPool[byte](1).Put(nil)
}

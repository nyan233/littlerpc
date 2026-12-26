// Package stream implements ordered, flow-controlled RPC streams on top of
// LittleRPC messages. Each physical connection owns one Session.
package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"

	"github.com/nyan233/littlerpc/core/common/sharedpool"
	perror "github.com/nyan233/littlerpc/core/protocol/error"
	"github.com/nyan233/littlerpc/core/protocol/message"
)

// Mode uses the two streaming flags of a Protobuf method.
type Mode uint8

const (
	Unary           Mode = 0
	ClientStreaming Mode = 1
	ServerStreaming Mode = 2
	Bidirectional   Mode = ClientStreaming | ServerStreaming
)

const (
	codeLimit    = 1090
	codeStalled  = 1091
	codeTooLarge = 1092
	codeProtocol = 1093

	openFrame      byte = 0x40
	acceptFrame    byte = 0x41
	dataFrame      byte = 0x42
	windowFrame    byte = 0x43
	halfCloseFrame byte = 0x44
	endFrame       byte = 0x4e
	resetFrame     byte = 0x4f

	versionKey = "stream-version"
	modeKey    = "stream-mode"
	countKey   = "stream-count"
	bytesKey   = "stream-bytes"

	version      = "2"
	maxCount     = 16
	maxBytes     = 64 << 10
	streamIDSize = 8
	// The inner LRPC message has a 17-byte envelope and a uint32 length
	// for each argument. Outer transport framing never consumes credit.
	controlSize = message.BaseLen + 3 + 4 + streamIDSize
	dataHeader  = controlSize + 4
)

var (
	ErrClosed     = errors.New("stream closed")
	ErrConnection = errors.New("stream connection lost")
	ErrProtocol   = errors.New("invalid stream frame")
	ErrTooLarge   = errors.New("stream message exceeds frame limit")
	ErrLimit      = errors.New("too many active streams")
	ErrStalled    = errors.New("stream window update timed out")
	ErrEndpoint   = errors.New("invalid or already bound stream endpoint")
)

// IsFrame also claims reserved operations. They must never enter unary dispatch.
func IsFrame(typ uint8) bool { return typ&0xf0 == 0x40 }

// MaxFrameSize lets the parser reject oversized frames before buffering a body.
func MaxFrameSize(typ uint8) uint32 {
	switch typ {
	case openFrame, endFrame:
		return maxBytes
	case dataFrame:
		return maxBytes / 2
	case windowFrame:
		return dataHeader + 8
	case halfCloseFrame:
		return controlSize
	default:
		return 4096
	}
}

// Every frame has a stream ID at payload[0]. A present payload[1] can
// legitimately have zero bytes, e.g. a default protobuf message.
func streamID(id uint64) [streamIDSize]byte {
	var b [streamIDSize]byte
	binary.BigEndian.PutUint64(b[:], id)
	return b
}

func readStreamID(m *message.Message) (uint64, bool) {
	raw := m.FirstPayload()
	if len(raw) != streamIDSize {
		return 0, false
	}
	return binary.BigEndian.Uint64(raw), true
}

// Called only after validating the ID length and the two-argument layout.
func argument(m *message.Message) []byte {
	return m.Payloads()[streamIDSize:]
}

func frame(typ byte, id uint64) *message.Message {
	m := sharedpool.GetMessage()
	m.SetMsgType(typ)
	b := streamID(id)
	m.AppendPayloads(b[:])
	return m
}

type credit struct{ count, bytes uint32 }

func nativePacker(m *message.Message) bool {
	scheme := m.MetaData.Load(message.PackerScheme)
	return scheme == "" || scheme == message.DefaultPacker
}

func advertise(m *message.Message, mode Mode, receiving bool) {
	m.MetaData.Store(versionKey, version)
	m.MetaData.Store(modeKey, strconv.Itoa(int(mode)))
	if receiving {
		m.MetaData.Store(countKey, strconv.Itoa(maxCount))
		m.MetaData.Store(bytesKey, strconv.Itoa(maxBytes))
	} else {
		m.MetaData.Store(countKey, "0")
		m.MetaData.Store(bytesKey, "0")
	}
}

func handshake(m *message.Message) (Mode, credit, error) {
	md := m.MetaData
	// The wire format permits duplicate metadata keys. Never let different
	// layers pick different versions of the same handshake or auth field.
	if !uniqueHeaders(m) || !nativePacker(m) {
		return 0, credit{}, ErrProtocol
	}
	mode, e1 := strconv.ParseUint(md.Load(modeKey), 10, 8)
	count, e2 := strconv.ParseUint(md.Load(countKey), 10, 32)
	size, e3 := strconv.ParseUint(md.Load(bytesKey), 10, 32)
	if e1 != nil || e2 != nil || e3 != nil || md.Load(versionKey) != version || mode < 1 || mode > 3 {
		return 0, credit{}, ErrProtocol
	}
	sending := Mode(mode)&ServerStreaming != 0
	if m.GetMsgType() == acceptFrame {
		sending = Mode(mode)&ClientStreaming != 0
	}
	if sending {
		if count < 2 || count > maxCount || size < dataHeader*2 || size > maxBytes {
			return 0, credit{}, ErrProtocol
		}
	} else if count != 0 || size != 0 {
		return 0, credit{}, ErrProtocol
	}
	return Mode(mode), credit{uint32(count), uint32(size)}, nil
}

// IsReservedHeader reports whether a header is supplied by the protocol.
func IsReservedHeader(k string) bool {
	switch k {
	case versionKey, modeKey, countKey, bytesKey, message.ContextId, message.PackerScheme, message.CodecScheme:
		return true
	}
	return false
}

func uniqueHeaders(m *message.Message) bool {
	seen := make(map[string]bool, m.MetaData.Len())
	ok := true
	m.MetaData.Range(func(k, _ string) bool {
		ok = !seen[k]
		seen[k] = true
		return ok
	})
	return ok
}

func setStatus(m *message.Message, err error) {
	code, text := perror.Success, "OK"
	if err != nil {
		var desc perror.LErrorDesc
		switch {
		case errors.Is(err, ErrLimit):
			code, text = codeLimit, ErrLimit.Error()
		case errors.Is(err, ErrStalled):
			code, text = codeStalled, ErrStalled.Error()
		case errors.Is(err, ErrTooLarge):
			code, text = codeTooLarge, ErrTooLarge.Error()
		case errors.Is(err, ErrProtocol):
			code, text = codeProtocol, ErrProtocol.Error()
		case errors.As(err, &desc):
			code, text = desc.Code(), desc.Message()
			if len(desc.Mores()) != 0 {
				if raw, e := desc.MarshalMores(); e == nil {
					m.MetaData.Store(message.ErrorMore, string(raw))
				}
			}
		default:
			code, text = perror.Unknown, err.Error()
		}
	}
	m.MetaData.Store(message.ErrorCode, strconv.Itoa(code))
	m.MetaData.Store(message.ErrorMessage, text)
	if m.Length() > MaxFrameSize(m.GetMsgType()) {
		m.MetaData.Reset()
		m.MetaData.Store(message.ErrorCode, strconv.Itoa(codeTooLarge))
		m.MetaData.Store(message.ErrorMessage, ErrTooLarge.Error())
	}
}

func status(m *message.Message) error {
	if !uniqueHeaders(m) {
		return ErrProtocol
	}
	code, err := strconv.Atoi(m.MetaData.Load(message.ErrorCode))
	if err != nil {
		return ErrProtocol
	}
	switch code {
	case perror.Success:
		return nil
	case codeLimit:
		return ErrLimit
	case codeStalled:
		return ErrStalled
	case codeTooLarge:
		return ErrTooLarge
	case codeProtocol:
		return ErrProtocol
	}
	desc := perror.LNewStdError(code, m.MetaData.Load(message.ErrorMessage))
	if raw := m.MetaData.Load(message.ErrorMore); raw != "" {
		if err := desc.UnmarshalMores([]byte(raw)); err != nil {
			return fmt.Errorf("%w: %v", ErrProtocol, err)
		}
	}
	return desc
}

func connError(err error) error {
	if err == nil {
		return ErrConnection
	}
	return fmt.Errorf("%w: %v", ErrConnection, err)
}

func contextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrClosed
}

package probe

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

// The VarInt codec is hand-written because the Minecraft wire format needs it.
// Hand-written codecs are exactly where sign handling and boundary cases go
// wrong, and a wrong VarInt does not error — it silently frames the next packet
// at the wrong offset.
func TestVarIntBoundaries(t *testing.T) {
	values := []int32{
		0, 1, 2,
		127, 128, 129, // one-byte / two-byte boundary
		255, 256,
		16383, 16384, // two-byte / three-byte boundary
		2097151, 2097152,
		268435455, 268435456,
		2147483647,  // max int32
		-1,          // encoded as five bytes of 0xFF
		-2147483648, // min int32
	}

	for _, want := range values {
		var buf bytes.Buffer
		writeVarInt(&buf, want)

		got, err := readVarInt(bufio.NewReader(&buf))
		if err != nil {
			t.Errorf("readVarInt(%d): %v", want, err)
			continue
		}
		if got != want {
			t.Errorf("round trip of %d produced %d", want, got)
		}
	}
}

func TestVarIntEncodingWidth(t *testing.T) {
	tests := []struct {
		value     int32
		wantBytes int
	}{
		{0, 1},
		{127, 1},
		{128, 2},
		{16383, 2},
		{16384, 3},
		{2147483647, 5},
		{-1, 5}, // negatives always occupy the full five bytes
	}

	for _, tt := range tests {
		var buf bytes.Buffer
		writeVarInt(&buf, tt.value)
		if got := buf.Len(); got != tt.wantBytes {
			t.Errorf("writeVarInt(%d) wrote %d bytes, want %d", tt.value, got, tt.wantBytes)
		}
	}
}

// A malicious or broken peer can send continuation bits forever. Without the
// shift guard the loop never terminates.
func TestVarIntRejectsOverflow(t *testing.T) {
	endless := bytes.Repeat([]byte{0xFF}, 10)

	if _, err := readVarInt(bufio.NewReader(bytes.NewReader(endless))); err == nil {
		t.Fatal("a VarInt with unbounded continuation bits was accepted")
	}
}

func TestVarIntTruncatedInputIsAnError(t *testing.T) {
	// 0x80 sets the continuation bit but nothing follows it.
	if _, err := readVarInt(bufio.NewReader(bytes.NewReader([]byte{0x80}))); !errors.Is(err, io.EOF) {
		t.Fatalf("error = %v, want io.EOF for a truncated VarInt", err)
	}
}

// The handshake is the first thing a server reads. If the framing is wrong the
// server simply drops the connection and every probe reports read_error, with
// nothing to indicate the request was malformed.
func TestWriteHandshakeFraming(t *testing.T) {
	var out bytes.Buffer
	if err := writeHandshake(&out, "mc.example.com", 25565); err != nil {
		t.Fatalf("writeHandshake: %v", err)
	}

	reader := bufio.NewReader(&out)

	frameLen, err := readVarInt(reader)
	if err != nil {
		t.Fatalf("frame length: %v", err)
	}
	if int(frameLen) != reader.Buffered() {
		t.Errorf("frame length %d does not match the %d bytes that follow", frameLen, reader.Buffered())
	}

	packetID, err := readVarInt(reader)
	if err != nil || packetID != 0x00 {
		t.Fatalf("packet id = %d (err %v), want 0x00", packetID, err)
	}

	protocolVersion, err := readVarInt(reader)
	if err != nil {
		t.Fatalf("protocol version: %v", err)
	}
	if protocolVersion != -1 {
		t.Errorf("protocol version = %d, want -1 (any, for status)", protocolVersion)
	}

	hostLen, err := readVarInt(reader)
	if err != nil {
		t.Fatalf("host length: %v", err)
	}
	host := make([]byte, hostLen)
	if _, err := io.ReadFull(reader, host); err != nil {
		t.Fatalf("host: %v", err)
	}
	if string(host) != "mc.example.com" {
		t.Errorf("host = %q, want mc.example.com", host)
	}

	var port uint16
	if err := binary.Read(reader, binary.BigEndian, &port); err != nil {
		t.Fatalf("port: %v", err)
	}
	if port != 25565 {
		t.Errorf("port = %d, want 25565", port)
	}

	nextState, err := readVarInt(reader)
	if err != nil {
		t.Fatalf("next state: %v", err)
	}
	if nextState != 1 {
		t.Errorf("next state = %d, want 1 (status)", nextState)
	}
}

func TestWriteStatusRequestIsAnEmptyPacketZero(t *testing.T) {
	var out bytes.Buffer
	if err := writeStatusRequest(&out); err != nil {
		t.Fatalf("writeStatusRequest: %v", err)
	}

	// One byte of length, one byte of packet id.
	if got := out.Bytes(); !bytes.Equal(got, []byte{0x01, 0x00}) {
		t.Errorf("status request = % x, want 01 00", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestWriteErrorsPropagate(t *testing.T) {
	if err := writeHandshake(failingWriter{}, "host", 1); err == nil {
		t.Error("writeHandshake swallowed a write error")
	}
	if err := writeStatusRequest(failingWriter{}); err == nil {
		t.Error("writeStatusRequest swallowed a write error")
	}
}

// Length fields come straight off the wire, so every one of them has to be
// range-checked before it is used to size an allocation.
func TestReadStatusResponseRejectsBadLengths(t *testing.T) {
	tests := []struct {
		name  string
		frame []byte
	}{
		{
			name:  "zero frame length",
			frame: []byte{0x00},
		},
		{
			// 0xFFFFFF7F decodes to a huge positive value; allocating it would
			// be an out-of-memory condition triggered by a remote peer.
			name:  "absurd frame length",
			frame: []byte{0xFF, 0xFF, 0xFF, 0x7F},
		},
		{
			name:  "string longer than its frame",
			frame: []byte{0x05, 0x00, 0x7F},
		},
		{
			name:  "zero string length",
			frame: []byte{0x05, 0x00, 0x00},
		},
		{
			name:  "truncated payload",
			frame: []byte{0x10, 0x00, 0x08, 'a', 'b'},
		},
		{
			name:  "empty input",
			frame: []byte{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := readStatusResponse(bytes.NewReader(tt.frame)); err == nil {
				t.Error("expected an error, got none")
			}
		})
	}
}

func TestClampBoundaries(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"shorter than the limit", "abc", 10, "abc"},
		{"exactly the limit", "abcde", 5, "abcde"},
		{"longer than the limit", "abcdefgh", 5, "abcde"},
		{"empty", "", 5, ""},
		{"zero limit", "abc", 0, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := clamp(tt.in, tt.n); got != tt.want {
				t.Errorf("clamp(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
			}
		})
	}
}

// The MOTD becomes a metric label, so an unbounded one is a cardinality and
// payload-size problem on every scrape.
func TestMOTDIsBounded(t *testing.T) {
	long := strings.Repeat("x", 500)

	if got := motd([]byte(`"` + long + `"`)); len(got) != 96 {
		t.Errorf("motd length = %d, want it clamped to 96", len(got))
	}
	if got := motd([]byte(`{"text":"` + long + `"}`)); len(got) != 96 {
		t.Errorf("motd length from a chat component = %d, want it clamped to 96", len(got))
	}
}

func TestMOTDHandlesUnexpectedShapes(t *testing.T) {
	for _, raw := range []string{"", "[]", "12345", "null", `{"extra":[{"text":"hi"}]}`} {
		// None of these should panic, and none should produce a label longer
		// than the clamp.
		if got := motd([]byte(raw)); len(got) > 96 {
			t.Errorf("motd(%q) = %q, longer than the clamp", raw, got)
		}
	}
}

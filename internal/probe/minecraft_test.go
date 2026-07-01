package probe

import (
	"bytes"
	"testing"
)

func TestVarIntRoundTrip(t *testing.T) {
	cases := []int32{0, 1, 2, 127, 128, 255, 256, 25565, 2097151, 2147483647, -1}
	for _, want := range cases {
		var buf bytes.Buffer
		writeVarInt(&buf, want)
		got, err := readVarInt(&buf)
		if err != nil {
			t.Fatalf("readVarInt(%d): %v", want, err)
		}
		if got != want {
			t.Errorf("round-trip: got %d, want %d", got, want)
		}
	}
}

func TestReadStatusResponse(t *testing.T) {
	const jsonBody = `{"version":{"name":"1.20.4","protocol":765},"players":{"max":20,"online":3},"description":"Hello"}`

	// Build a valid SLP status frame: len-prefixed [ packetID(0x00) + strLen + json ].
	var payload bytes.Buffer
	writeVarInt(&payload, 0x00)
	writeVarInt(&payload, int32(len(jsonBody)))
	payload.WriteString(jsonBody)

	var frame bytes.Buffer
	writeVarInt(&frame, int32(payload.Len()))
	frame.Write(payload.Bytes())

	got, err := readStatusResponse(bytes.NewReader(frame.Bytes()))
	if err != nil {
		t.Fatalf("readStatusResponse: %v", err)
	}
	if string(got) != jsonBody {
		t.Errorf("payload mismatch:\n got %q\nwant %q", got, jsonBody)
	}
}

func TestReadStatusResponse_BadPacketID(t *testing.T) {
	var payload bytes.Buffer
	writeVarInt(&payload, 0x01) // wrong id
	writeVarInt(&payload, 1)
	payload.WriteByte('{')

	var frame bytes.Buffer
	writeVarInt(&frame, int32(payload.Len()))
	frame.Write(payload.Bytes())

	if _, err := readStatusResponse(bytes.NewReader(frame.Bytes())); err == nil {
		t.Error("expected error for wrong packet id")
	}
}

func TestMOTD(t *testing.T) {
	cases := map[string]string{
		`"plain motd"`:           "plain motd",
		`{"text":"object motd"}`: "object motd",
		`{"extra":[]}`:           "",
		``:                       "",
	}
	for raw, want := range cases {
		got := motd([]byte(raw))
		if got != want {
			t.Errorf("motd(%q) = %q, want %q", raw, got, want)
		}
	}
}

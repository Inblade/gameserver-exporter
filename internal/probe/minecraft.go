package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ProbeMinecraftSLP implements the Minecraft Server List Ping (SLP) handshake
// for modern (Netty) servers: it sends a handshake + status request and parses
// the JSON status response. See https://minecraft.wiki/w/Java_Edition_protocol
//
// The wire format uses "VarInt"-length-prefixed packets, which is why the codec
// is implemented by hand rather than pulled from a library.
func ProbeMinecraftSLP(ctx context.Context, target string, reg *prometheus.Registry) (bool, string) {
	players := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gameserver_players", Help: "Current number of players online.",
	})
	maxPlayers := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gameserver_max_players", Help: "Maximum number of players supported.",
	})
	info := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gameserver_info", Help: "Static server info as labels (value is always 1).",
	}, []string{"version", "protocol", "motd"})
	reg.MustRegister(players, maxPlayers, info)

	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return false, "bad_target"
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return false, "bad_target"
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return false, classifyNetErr(err)
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	if err := writeHandshake(conn, host, uint16(port)); err != nil {
		return false, "write_error"
	}
	if err := writeStatusRequest(conn); err != nil {
		return false, "write_error"
	}

	raw, err := readStatusResponse(conn)
	if err != nil {
		return false, "read_error"
	}

	var status slpStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return false, "parse_error"
	}

	players.Set(float64(status.Players.Online))
	maxPlayers.Set(float64(status.Players.Max))
	info.WithLabelValues(
		status.Version.Name,
		strconv.Itoa(status.Version.Protocol),
		motd(status.Description),
	).Set(1)
	return true, ""
}

type slpStatus struct {
	Version struct {
		Name     string `json:"name"`
		Protocol int    `json:"protocol"`
	} `json:"version"`
	Players struct {
		Max    int `json:"max"`
		Online int `json:"online"`
	} `json:"players"`
	Description json.RawMessage `json:"description"`
}

// motd extracts a human-readable message-of-the-day from the "description"
// field, which may be a bare string or a chat component object. It is bounded
// to keep the label cardinality/size sane.
func motd(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return clamp(s, 96)
	}
	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return clamp(obj.Text, 96)
	}
	return ""
}

func clamp(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- VarInt codec (Minecraft protocol) ---

func writeVarInt(w *bytes.Buffer, value int32) {
	u := uint32(value)
	for {
		b := byte(u & 0x7F)
		u >>= 7
		if u != 0 {
			b |= 0x80
		}
		w.WriteByte(b)
		if u == 0 {
			return
		}
	}
}

func readVarInt(r io.ByteReader) (int32, error) {
	var result int32
	var shift uint
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		result |= int32(b&0x7F) << shift
		if b&0x80 == 0 {
			return result, nil
		}
		if shift += 7; shift >= 32 {
			return 0, errors.New("varint overflow")
		}
	}
}

// writeFramed prefixes payload with its VarInt length and writes it.
func writeFramed(w io.Writer, payload []byte) error {
	var frame bytes.Buffer
	writeVarInt(&frame, int32(len(payload)))
	frame.Write(payload)
	_, err := w.Write(frame.Bytes())
	return err
}

func writeHandshake(w io.Writer, host string, port uint16) error {
	var p bytes.Buffer
	writeVarInt(&p, 0x00)             // packet id: handshake
	writeVarInt(&p, -1)               // protocol version (-1 = "any", for status)
	writeVarInt(&p, int32(len(host))) // server address (length-prefixed string)
	p.WriteString(host)
	_ = binary.Write(&p, binary.BigEndian, port) // server port
	writeVarInt(&p, 1)                           // next state: 1 = status
	return writeFramed(w, p.Bytes())
}

func writeStatusRequest(w io.Writer) error {
	var p bytes.Buffer
	writeVarInt(&p, 0x00) // packet id: status request (empty body)
	return writeFramed(w, p.Bytes())
}

func readStatusResponse(r io.Reader) ([]byte, error) {
	br := bufio.NewReader(r)
	frameLen, err := readVarInt(br)
	if err != nil {
		return nil, err
	}
	if frameLen <= 0 || frameLen > 1<<20 {
		return nil, fmt.Errorf("invalid frame length %d", frameLen)
	}
	id, err := readVarInt(br)
	if err != nil {
		return nil, err
	}
	if id != 0x00 {
		return nil, fmt.Errorf("unexpected packet id %d", id)
	}
	strLen, err := readVarInt(br)
	if err != nil {
		return nil, err
	}
	if strLen <= 0 || strLen > frameLen {
		return nil, fmt.Errorf("invalid string length %d", strLen)
	}
	buf := make([]byte, strLen)
	if _, err := io.ReadFull(br, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// fakeMinecraftServer speaks just enough of the Server List Ping protocol to
// answer one probe. Testing against a real socket rather than an io.Reader is
// deliberate: framing bugs only show up once the bytes actually cross a
// connection in two separate packets.
func fakeMinecraftServer(t *testing.T, respond func(net.Conn, []byte)) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		reader := bufio.NewReader(conn)

		// Read the handshake frame, then the status-request frame.
		handshake, err := readFrame(reader)
		if err != nil {
			return
		}
		if _, err := readFrame(reader); err != nil {
			return
		}
		respond(conn, handshake)
	}()

	return listener.Addr().String()
}

func readFrame(r *bufio.Reader) ([]byte, error) {
	length, err := readVarInt(r)
	if err != nil {
		return nil, err
	}
	if length <= 0 || length > 1<<20 {
		return nil, errors.New("bad frame length")
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// writeStatus frames a JSON status response the way a real server does.
func writeStatus(conn net.Conn, jsonBody string) {
	var packet bytes.Buffer
	writeVarInt(&packet, 0x00) // packet id: status response
	writeVarInt(&packet, int32(len(jsonBody)))
	packet.WriteString(jsonBody)

	var frame bytes.Buffer
	writeVarInt(&frame, int32(packet.Len()))
	frame.Write(packet.Bytes())
	_, _ = conn.Write(frame.Bytes())
}

const statusJSON = `{
  "version": {"name": "1.21.4", "protocol": 769},
  "players": {"max": 100, "online": 37},
  "description": "A Minecraft Server"
}`

func TestProbeMinecraftSLPSuccess(t *testing.T) {
	addr := fakeMinecraftServer(t, func(conn net.Conn, _ []byte) {
		writeStatus(conn, statusJSON)
	})

	registry := prometheus.NewRegistry()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ok, errType := ProbeMinecraftSLP(ctx, addr, registry)
	if !ok {
		t.Fatalf("probe failed with %q", errType)
	}
	if errType != "" {
		t.Errorf("errType = %q, want empty on success", errType)
	}

	if got := gaugeValue(t, registry, "gameserver_players"); got != 37 {
		t.Errorf("gameserver_players = %v, want 37", got)
	}
	if got := gaugeValue(t, registry, "gameserver_max_players"); got != 100 {
		t.Errorf("gameserver_max_players = %v, want 100", got)
	}

	// gameserver_info carries the version and MOTD as labels and must be a
	// single series; more than one means a label is varying per scrape.
	if got := seriesCount(t, registry, "gameserver_info"); got != 1 {
		t.Errorf("gameserver_info produced %d series, want 1", got)
	}
}

// The handshake must carry the host the probe was asked about, not the
// resolved IP: virtual-hosted servers route on it.
func TestProbeMinecraftSLPSendsTheRequestedHost(t *testing.T) {
	var received []byte
	addr := fakeMinecraftServer(t, func(conn net.Conn, handshake []byte) {
		received = handshake
		writeStatus(conn, statusJSON)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if ok, errType := ProbeMinecraftSLP(ctx, addr, prometheus.NewRegistry()); !ok {
		t.Fatalf("probe failed with %q", errType)
	}

	host, portStr, _ := net.SplitHostPort(addr)
	if !bytes.Contains(received, []byte(host)) {
		t.Errorf("handshake does not carry the host %q: % x", host, received)
	}

	// The port sits immediately before the one-byte next-state field, big endian.
	var port uint16
	if err := binary.Read(bytes.NewReader(received[len(received)-3:len(received)-1]),
		binary.BigEndian, &port); err != nil {
		t.Fatalf("reading the port back: %v", err)
	}
	if want := portStr; want != strconv.Itoa(int(port)) {
		t.Errorf("handshake port = %d, want %s", port, want)
	}
}

func TestProbeMinecraftSLPErrorTypes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	t.Run("target without a port", func(t *testing.T) {
		ok, errType := ProbeMinecraftSLP(ctx, "mc.example.com", prometheus.NewRegistry())
		if ok || errType != "bad_target" {
			t.Errorf("got (%v, %q), want (false, bad_target)", ok, errType)
		}
	})

	t.Run("non-numeric port", func(t *testing.T) {
		ok, errType := ProbeMinecraftSLP(ctx, "mc.example.com:minecraft", prometheus.NewRegistry())
		if ok || errType != "bad_target" {
			t.Errorf("got (%v, %q), want (false, bad_target)", ok, errType)
		}
	})

	t.Run("port out of range", func(t *testing.T) {
		ok, errType := ProbeMinecraftSLP(ctx, "mc.example.com:70000", prometheus.NewRegistry())
		if ok || errType != "bad_target" {
			t.Errorf("got (%v, %q), want (false, bad_target)", ok, errType)
		}
	})

	t.Run("nothing listening", func(t *testing.T) {
		ok, errType := ProbeMinecraftSLP(ctx, closedAddr(t), prometheus.NewRegistry())
		if ok {
			t.Fatal("probe succeeded against a closed port")
		}
		if errType != "connection_refused" && errType != "dial_error" {
			t.Errorf("errType = %q, want a dial-class error", errType)
		}
	})

	t.Run("server closes without answering", func(t *testing.T) {
		addr := fakeMinecraftServer(t, func(conn net.Conn, _ []byte) {
			_ = conn.Close()
		})
		ok, errType := ProbeMinecraftSLP(ctx, addr, prometheus.NewRegistry())
		if ok || errType != "read_error" {
			t.Errorf("got (%v, %q), want (false, read_error)", ok, errType)
		}
	})

	t.Run("server answers with junk JSON", func(t *testing.T) {
		addr := fakeMinecraftServer(t, func(conn net.Conn, _ []byte) {
			writeStatus(conn, "this is not json")
		})
		ok, errType := ProbeMinecraftSLP(ctx, addr, prometheus.NewRegistry())
		if ok || errType != "parse_error" {
			t.Errorf("got (%v, %q), want (false, parse_error)", ok, errType)
		}
	})
}

// A server whose description is a chat component rather than a bare string is
// entirely normal, and the probe must not fail on it.
func TestProbeMinecraftSLPAcceptsAChatComponentDescription(t *testing.T) {
	addr := fakeMinecraftServer(t, func(conn net.Conn, _ []byte) {
		writeStatus(conn, `{"version":{"name":"1.21.4","protocol":769},`+
			`"players":{"max":20,"online":0},"description":{"text":"Survival"}}`)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	registry := prometheus.NewRegistry()
	if ok, errType := ProbeMinecraftSLP(ctx, addr, registry); !ok {
		t.Fatalf("probe failed with %q", errType)
	}
	if got := gaugeValue(t, registry, "gameserver_players"); got != 0 {
		t.Errorf("gameserver_players = %v, want 0", got)
	}
}

func TestClassifyNetErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"dns failure", &net.DNSError{Err: "no such host", IsNotFound: true}, "dns_error"},
		{"dns timeout is a timeout first", &net.DNSError{Err: "timeout", IsTimeout: true}, "timeout"},
		{"unclassified", errors.New("broken pipe"), "dial_error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyNetErr(tt.err); got != tt.want {
				t.Errorf("classifyNetErr(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

// Real refusal from the kernel, rather than a hand-built error value: the
// syscall wrapping differs per platform and that is the point of the check.
func TestClassifyNetErrOnARealRefusedConnection(t *testing.T) {
	_, err := net.DialTimeout("tcp", closedAddr(t), 2*time.Second)
	if err == nil {
		t.Skip("something is listening on the port we just released")
	}

	if got := classifyNetErr(err); got != "connection_refused" {
		t.Errorf("classifyNetErr(%v) = %q, want connection_refused", err, got)
	}
}

func TestModulesRegistry(t *testing.T) {
	modules := Modules()

	for _, name := range []string{"tcp", "steam-a2s", "minecraft-slp"} {
		prober, ok := modules[name]
		if !ok {
			t.Errorf("module %q is missing", name)
			continue
		}
		if prober == nil {
			t.Errorf("module %q is nil", name)
		}
	}
	if len(modules) != 3 {
		t.Errorf("Modules() returned %d entries, want 3", len(modules))
	}
}

func TestProbeTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if ok, errType := ProbeTCP(ctx, listener.Addr().String(), nil); !ok {
		t.Errorf("probe against a live listener failed with %q", errType)
	}

	ok, errType := ProbeTCP(ctx, closedAddr(t), nil)
	if ok {
		t.Error("probe against a closed port succeeded")
	}
	if errType == "" {
		t.Error("a failed probe returned an empty error type")
	}
}

// closedAddr binds a port and immediately releases it, so nothing is listening.
func closedAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return addr
}

// gaugeValue reads a single-series gauge straight out of the registry.
func gaugeValue(t *testing.T, registry *prometheus.Registry, name string) float64 {
	t.Helper()

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, family := range families {
		if family.GetName() == name {
			return family.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatalf("metric %q was not registered", name)
	return 0
}

func seriesCount(t *testing.T, registry *prometheus.Registry, name string) int {
	t.Helper()

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, family := range families {
		if family.GetName() == name {
			return len(family.GetMetric())
		}
	}
	return 0
}

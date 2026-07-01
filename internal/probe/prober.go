// Package probe implements a blackbox-style, multi-target exporter for game
// servers. Each module speaks a game's query protocol and reports liveness plus
// a few gameplay gauges (players, max players, server info).
package probe

import (
	"context"
	"errors"
	"net"
	"syscall"

	"github.com/prometheus/client_golang/prometheus"
)

// Prober probes a single target, registering any module-specific metrics on reg.
// It returns whether the probe succeeded and, on failure, a low-cardinality
// error-type label value.
type Prober func(ctx context.Context, target string, reg *prometheus.Registry) (ok bool, errType string)

// Modules is the built-in registry of probers, keyed by module name.
func Modules() map[string]Prober {
	return map[string]Prober{
		"tcp":           ProbeTCP,
		"steam-a2s":     ProbeSteamA2S,
		"minecraft-slp": ProbeMinecraftSLP,
	}
}

// ProbeTCP verifies that a TCP connection to target can be established.
func ProbeTCP(ctx context.Context, target string, _ *prometheus.Registry) (bool, string) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return false, classifyNetErr(err)
	}
	_ = conn.Close()
	return true, ""
}

// classifyNetErr maps a network error to a bounded set of label values.
func classifyNetErr(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns_error"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection_refused"
	}
	return "dial_error"
}

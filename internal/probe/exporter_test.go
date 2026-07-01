package probe

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testExporter() *Exporter {
	return NewExporter(2*time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func doProbe(t *testing.T, url string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	rr := httptest.NewRecorder()
	testExporter().ProbeHandler(rr, req)
	return rr
}

func TestProbeHandler_MissingTarget(t *testing.T) {
	rr := doProbe(t, "/probe?module=tcp")
	if rr.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rr.Code)
	}
}

func TestProbeHandler_UnknownModule(t *testing.T) {
	rr := doProbe(t, "/probe?target=127.0.0.1:1&module=nope")
	if rr.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rr.Code)
	}
}

func TestProbeHandler_TCPSuccess(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	rr := doProbe(t, "/probe?module=tcp&target="+ln.Addr().String())
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "gameserver_up 1") {
		t.Errorf("expected gameserver_up 1, body:\n%s", rr.Body.String())
	}
}

func TestProbeHandler_TCPFailure(t *testing.T) {
	// port 1 on loopback should refuse quickly
	rr := doProbe(t, "/probe?module=tcp&target=127.0.0.1:1")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (probe failure is still HTTP 200)", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "gameserver_up 0") {
		t.Errorf("expected gameserver_up 0, body:\n%s", rr.Body.String())
	}
}

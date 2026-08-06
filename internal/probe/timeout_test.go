package probe

import (
	"net/http/httptest"
	"testing"
	"time"
)

// A probe that outlives the scrape budget is worse than a failed one: the
// scrape times out, the target goes stale, and the exporter keeps a connection
// open to a server that is already known to be unhealthy.
func TestResolveTimeout(t *testing.T) {
	const defaultTimeout = 7 * time.Second

	tests := []struct {
		name          string
		query         string
		scrapeHeader  string
		want          time.Duration
		wantIsDefault bool
	}{
		{
			name:          "nothing specified falls back to the default",
			wantIsDefault: true,
		},
		{
			name:  "a Go duration in the query string",
			query: "?timeout=2500ms",
			want:  2500 * time.Millisecond,
		},
		{
			// Prometheus writes bare seconds, not Go durations. Accepting only
			// the Go form would silently ignore every real scrape.
			name:  "bare seconds in the query string",
			query: "?timeout=3",
			want:  3 * time.Second,
		},
		{
			name:  "fractional seconds in the query string",
			query: "?timeout=1.5",
			want:  1500 * time.Millisecond,
		},
		{
			name:         "the scrape-timeout header is honoured",
			scrapeHeader: "4.5",
			want:         4500 * time.Millisecond,
		},
		{
			// The header comes from Prometheus itself and reflects the real
			// budget, so it wins over a hand-written query parameter.
			name:         "the header wins over the query parameter",
			query:        "?timeout=30s",
			scrapeHeader: "2",
			want:         2 * time.Second,
		},
		{
			name:          "an unparseable timeout keeps the default",
			query:         "?timeout=soon",
			wantIsDefault: true,
		},
		{
			name:          "an unparseable header keeps the default",
			scrapeHeader:  "immediately",
			wantIsDefault: true,
		},
		{
			name:          "an empty timeout parameter keeps the default",
			query:         "?timeout=",
			wantIsDefault: true,
		},
	}

	exporter := &Exporter{defaultTimeout: defaultTimeout}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/probe"+tt.query, nil)
			if tt.scrapeHeader != "" {
				req.Header.Set("X-Prometheus-Scrape-Timeout-Seconds", tt.scrapeHeader)
			}

			got := exporter.resolveTimeout(req)

			want := tt.want
			if tt.wantIsDefault {
				want = defaultTimeout
			}
			if got != want {
				t.Errorf("resolveTimeout() = %v, want %v", got, want)
			}
		})
	}
}

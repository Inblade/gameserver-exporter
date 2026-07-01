package probe

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Exporter serves the multi-target /probe endpoint. It follows the
// blackbox_exporter pattern: one instance probes many targets, and each scrape
// gets a fresh registry so per-target metrics never leak into one another.
type Exporter struct {
	modules        map[string]Prober
	probes         *prometheus.CounterVec
	probeErrors    *prometheus.CounterVec
	defaultTimeout time.Duration
	log            *slog.Logger
}

// NewExporter builds an Exporter with the built-in module set.
func NewExporter(defaultTimeout time.Duration, log *slog.Logger) *Exporter {
	return &Exporter{
		modules: Modules(),
		probes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gameserver_exporter_probes_total",
			Help: "Total probes executed, by module and outcome.",
		}, []string{"module", "outcome"}),
		probeErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gameserver_exporter_probe_errors_total",
			Help: "Total probe errors, by module and error type.",
		}, []string{"module", "error_type"}),
		defaultTimeout: defaultTimeout,
		log:            log,
	}
}

// Register exposes the exporter's own operational metrics.
func (e *Exporter) Register(r prometheus.Registerer) {
	r.MustRegister(e.probes, e.probeErrors)
}

// ProbeHandler handles GET /probe?target=host:port&module=MODULE.
func (e *Exporter) ProbeHandler(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	module := strings.ToLower(r.URL.Query().Get("module"))
	if module == "" {
		module = "tcp"
	}

	if target == "" {
		e.probeErrors.WithLabelValues(module, "bad_request").Inc()
		http.Error(w, "missing target parameter", http.StatusBadRequest)
		return
	}
	prober, ok := e.modules[module]
	if !ok {
		e.probeErrors.WithLabelValues(module, "unknown_module").Inc()
		http.Error(w, "unknown module: "+module, http.StatusBadRequest)
		return
	}

	reg := prometheus.NewRegistry()
	up := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gameserver_up", Help: "1 if the probe succeeded, 0 otherwise.",
	})
	duration := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gameserver_probe_duration_seconds", Help: "Probe duration in seconds.",
	})
	reg.MustRegister(up, duration)

	ctx, cancel := context.WithTimeout(r.Context(), e.resolveTimeout(r))
	defer cancel()

	start := time.Now()
	ok, errType := prober(ctx, target, reg)
	duration.Set(time.Since(start).Seconds())

	if ok {
		up.Set(1)
		e.probes.WithLabelValues(module, "success").Inc()
	} else {
		up.Set(0)
		e.probes.WithLabelValues(module, "failure").Inc()
		if errType != "" {
			e.probeErrors.WithLabelValues(module, errType).Inc()
		}
		e.log.Debug("probe failed", "module", module, "target", target, "error_type", errType)
	}

	promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).ServeHTTP(w, r)
}

// resolveTimeout honours an explicit ?timeout= and the Prometheus scrape-timeout
// header, so probes respect the scrape budget.
func (e *Exporter) resolveTimeout(r *http.Request) time.Duration {
	timeout := e.defaultTimeout
	if v := r.URL.Query().Get("timeout"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			timeout = d
		} else if f, err := strconv.ParseFloat(v, 64); err == nil {
			timeout = time.Duration(f * float64(time.Second))
		}
	}
	if h := r.Header.Get("X-Prometheus-Scrape-Timeout-Seconds"); h != "" {
		if f, err := strconv.ParseFloat(h, 64); err == nil {
			timeout = time.Duration(f * float64(time.Second))
		}
	}
	return timeout
}

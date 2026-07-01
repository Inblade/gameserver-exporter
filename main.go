// Command gameserver-exporter is a multi-target Prometheus exporter for game
// servers. It follows the blackbox_exporter model: Prometheus scrapes
// /probe?target=host:port&module=MODULE and the exporter speaks the game's
// query protocol (TCP, Steam A2S, Minecraft SLP) to report liveness and stats.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Inblade/gameserver-exporter/internal/probe"
)

func main() {
	listen := flag.String("listen", ":9116", "address for /probe and /metrics")
	healthListen := flag.String("health-listen", ":9117", "address for /-/healthy and /-/ready")
	timeout := flag.Duration("timeout", 10*time.Second, "default probe timeout")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	exporter := probe.NewExporter(*timeout, log)

	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	exporter.Register(registry)

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{Registry: registry}))
	mux.HandleFunc("/probe", exporter.ProbeHandler)
	mux.HandleFunc("/", indexHandler)

	var ready atomic.Bool
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/-/healthy", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	healthMux.HandleFunc("/-/ready", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go serve(ctx, log, "probe", *listen, mux)
	go serve(ctx, log, "health", *healthListen, healthMux)
	ready.Store(true)

	<-ctx.Done()
	log.Info("shutting down")
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<html><head><title>gameserver-exporter</title></head><body>
<h1>gameserver-exporter</h1>
<p><a href="/metrics">/metrics</a></p>
<p>Probe: <code>/probe?target=host:port&amp;module=MODULE</code></p>
<p>Modules: <code>tcp</code>, <code>steam-a2s</code>, <code>minecraft-slp</code></p>
</body></html>`))
}

func serve(ctx context.Context, log *slog.Logger, name, addr string, handler http.Handler) {
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Info("http server listening", "server", name, "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("http server error", "server", name, "err", err)
	}
}

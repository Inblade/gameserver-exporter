package probe

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rumblefrog/go-a2s"
)

// ProbeSteamA2S queries a Source-engine ("Steam A2S") server for its info.
// The A2S protocol runs over UDP with a challenge/response and packet
// fragmentation, so a maintained library is used instead of a hand-rolled codec.
func ProbeSteamA2S(ctx context.Context, target string, reg *prometheus.Registry) (bool, string) {
	players := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gameserver_players", Help: "Current number of players online.",
	})
	maxPlayers := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "gameserver_max_players", Help: "Maximum number of players supported.",
	})
	info := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gameserver_info", Help: "Static server info as labels (value is always 1).",
	}, []string{"name", "map", "game", "version"})
	reg.MustRegister(players, maxPlayers, info)

	timeout := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 {
			timeout = d
		}
	}

	client, err := a2s.NewClient(target, a2s.TimeoutOption(timeout))
	if err != nil {
		return false, "dial_error"
	}
	defer func() { _ = client.Close() }()

	srv, err := client.QueryInfo()
	if err != nil {
		return false, "query_failed"
	}

	players.Set(float64(srv.Players))
	maxPlayers.Set(float64(srv.MaxPlayers))
	info.WithLabelValues(srv.Name, srv.Map, srv.Folder, srv.Version).Set(1)
	return true, ""
}

# gameserver-exporter

[![ci](https://github.com/Inblade/gameserver-exporter/actions/workflows/ci.yml/badge.svg)](https://github.com/Inblade/gameserver-exporter/actions/workflows/ci.yml)
[![Go 1.26](https://img.shields.io/badge/go-1.26-00ADD8?logo=go)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)

A multi-target **Prometheus exporter for game servers**. It follows the
[blackbox_exporter](https://github.com/prometheus/blackbox_exporter) model —
Prometheus scrapes `/probe?target=host:port&module=MODULE`, and the exporter
speaks the game's query protocol to report liveness, player counts and server
info.

## Modules

| Module | Protocol | Metrics |
|--------|----------|---------|
| `tcp` | plain TCP connect | `gameserver_up` |
| `steam-a2s` | Source-engine A2S (UDP query) | `gameserver_up`, `gameserver_players`, `gameserver_max_players`, `gameserver_info{name,map,game,version}` |
| `minecraft-slp` | Minecraft Server List Ping | `gameserver_up`, `gameserver_players`, `gameserver_max_players`, `gameserver_info{version,protocol,motd}` |

Every probe also exposes `gameserver_probe_duration_seconds`.

## Try it

```bash
make run   # listens on :9116 (probe) and :9117 (health)

curl 'localhost:9116/probe?target=mc.hypixel.net:25565&module=minecraft-slp'
# gameserver_up 1
# gameserver_players 78012
# gameserver_max_players 200000
# gameserver_info{version="Requires MC 1.8-1.21",protocol="47",motd="..."} 1
# gameserver_probe_duration_seconds 0.07
```

## How it works

- **Multi-target pattern:** one exporter instance probes many servers. Each
  scrape gets a **fresh `prometheus.Registry`**, so per-target metrics never leak
  into one another — the same isolation blackbox_exporter uses.
- **`minecraft-slp`** is a hand-rolled implementation of the SLP protocol
  (VarInt codec + length-prefixed handshake/status packets → JSON status).
- **`steam-a2s`** uses [`go-a2s`](https://github.com/rumblefrog/go-a2s); A2S is
  UDP with a challenge/response and packet fragmentation, so a maintained library
  is the sensible choice over a bespoke parser.
- Respects the `X-Prometheus-Scrape-Timeout-Seconds` header, so probes stay
  inside the scrape budget.
- The exporter's own health lives on a separate port (`:9117` `/-/healthy`,
  `/-/ready`); operational counters (`gameserver_exporter_probes_total`,
  `gameserver_exporter_probe_errors_total`) are on `/metrics`.

## Prometheus configuration

Scrape the *list* of servers and rewrite the request onto the exporter — see
[`deploy/prometheus-scrape-example.yaml`](deploy/prometheus-scrape-example.yaml):

```yaml
scrape_configs:
  - job_name: gameservers
    metrics_path: /probe
    params: { module: [minecraft-slp] }
    static_configs:
      - targets: [mc-1.example.com:25565, mc-2.example.com:25565]
    relabel_configs:
      - { source_labels: [__address__], target_label: __param_target }
      - { source_labels: [__param_target], target_label: instance }
      - { target_label: __address__, replacement: gameserver-exporter.monitoring.svc:9116 }
```

## Deploy

```bash
kubectl apply -f deploy/deployment.yaml   # Deployment + Service (namespace: monitoring)
```

## Design decisions

**Why not blackbox_exporter?** It speaks HTTP/TCP/ICMP/DNS, not game protocols.
This reuses the same `/probe` + relabel pattern (so it drops into Prometheus
identically) while adding game semantics: online players, version, map, MOTD.

**Why a fresh registry per request?** A single instance probes many targets;
global gauges would race and blur "whose `up` is this". A per-scrape registry
keeps each target's series clean and cardinality bounded.

**Why hand-roll SLP but use a library for A2S?** SLP is simple enough (VarInt +
handshake + JSON) that a small, tested codec is clearer than a dependency; A2S's
UDP challenge/response and fragmentation are error-prone enough to be worth a
maintained library.

## Limitations

- `gameserver_info` carries `motd`/`name` labels — bounded (MOTD clamped to 96
  chars), but watch cardinality if MOTDs are dynamic across many servers.
- Probes are synchronous per request (standard for the blackbox pattern); mind
  `scrape_timeout` for slow/unreachable targets.

## License

MIT — see [LICENSE](LICENSE).

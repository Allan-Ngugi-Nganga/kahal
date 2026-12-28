# Kahal

A zero-persistence, single-binary ephemeral global chat engine in Go, built for a 48-hour public stress test on a 35W mini PC (4c/8t, 14 GiB RAM, rootless Docker, behind Caddy and Cloudflare Tunnel).

No signup. No database. No history. No disk writes. No raw IP logging.

## Architecture

```text
                         Caddy + Cloudflare Tunnel
                                    |
                                    v
   +----------------------------------------------------------------+
   |                     single Go binary (CGO off)                 |
   |                                                                |
   |  HTTP:  /  /config  /static/*  /healthz      WebSocket: /ws    |
   |                              |                                 |
   |                              v                                 |
   |   internal/guard (Turnstile, HMAC(bootSalt, IP), sanitize,     |
   |                    Aho-Corasick, adaptive slow mode, shadow mute)
   |                              |                                 |
   |                              v                                 |
   |   internal/ws  --- linux epoll + fixed worker pool            |
   |       |              (GOMAXPROCS*2), no reader goroutine/conn  |
   |       |              per-client send queue = 16 frames         |
   |       v                                                        |
   |   internal/hub --- 64 shards, 200ms coalescing, pre-framed     |
   |                    binary/text packet serialized once,         |
   |                    50-message in-memory ring, Broker interface |
   |                              |                                 |
   |                              v                                 |
   |   internal/telemetry --- 1 Hz /proc + hwmon + runtime snapshot |
   |                          atomic.Pointer[Snapshot]              |
   |                                                                |
   |  admin listener 127.0.0.1:6060: /debug/pprof /metrics only     |
   +----------------------------------------------------------------+
                                    |
                                    v
             web/ embedded with //go:embed (vanilla TS + CSS)
```

## What is in the box

- **Single static binary**: `CGO_ENABLED=0`, `//go:embed` frontend, no database driver, no disk writes.
- **Transport**: `github.com/gobwas/ws` and `github.com/gobwas/ws/wsutil`. Linux uses `epoll` through `internal/netpoll` with a fixed worker pool of `runtime.GOMAXPROCS(0)*2`; macOS uses a standard net loop fallback.
- **Backpressure**: each client has a non-blocking 16-frame send queue. A full queue closes the connection immediately and increments `kahal_slow_consumer_drops_total` / `hub.SlowDrops()`.
- **Coalesced fan-out**: 64 shards keyed by connection ID, 200 ms batching, one pre-framed packet serialized once and shared read-only across peers, 50-message ring sent as backlog on connect.
- **Brokers**: in-memory default; `ValkeyBroker` is an explicit stub (`ErrNotImplemented`) for multi-node self-hosters. Valkey is never in the single-node hot path.
- **Privacy**: boot-time 32-byte random salt in RAM; per-session key is `HMAC-SHA256(salt, clientIP)` and never leaves RAM; country comes only from `CF-IPCountry` when the peer is in `KAHAL_TRUSTED_CIDRS`; raw IPs are never stored or logged.
- **Abuse defense**: optional Cloudflare Turnstile on WS upgrade, control/RTL/zalgo stripping, max 280 runes, URL/domain rejection, compiled Aho-Corasick profanity filter, adaptive slow-mode 2s -> 5s -> 10s at 20 and 60 msg/s, and five distinct flags shadow-mute the sender for 10 minutes.
- **Telemetry**: 1 Hz snapshot with `/proc/stat` CPU %, `/proc/meminfo` RAM MB, `/sys/class/hwmon` temp (graceful fallback), goroutines, heap, GC pause, active connections, msg/s, p99 broadcast latency, country counts; stored in `atomic.Pointer[Snapshot]` and sent as one telemetry frame.
- **Hard stop**: `--shutdown-at` RFC3339 closes WebSockets with a final system frame and serves an embedded post-mortem page. `--admin-addr` must be loopback.
- **Frontend**: vanilla TypeScript compiled/minified to 5 KB JS plus 3.7 KB CSS and 2.2 KB HTML; about 4.4 KB gzipped total, well under the 15 KB budget. The message list keeps at most 120 DOM nodes, auto-pauses when you scroll up, and shows a "N new messages" pill.

## Quick start

Requires Go 1.26+ (the `gobwas/ws` v1.6.1 module requires it; the original brief asked for Go 1.24+ and 1.26 satisfies it).

```bash
make test
make race
make bench
make lint
make build
CGO_ENABLED=0 ./bin/kahal --addr :8080 --admin-addr 127.0.0.1:6060
```

Open `http://127.0.0.1:8080`. Admin pprof/metrics live at `http://127.0.0.1:6060/debug/pprof/` and `/metrics`.

Build a load generator too:

```bash
./bin/kahal-bench -url ws://127.0.0.1:8080/ws -clients 100 -rate 1 -duration 30s
```

The "Stress test this box" modal in the UI shows the same `go run github.com/Allan-Ngugi-Nganga/kahal/cmd/kahal-bench@latest ...` command for another machine. Slow mode is keyed per IP, so thousands of local bench clients from one machine share a single session rate limit (about 0.5 msg/s per IP); use the bench for connection and protocol load from one host, or spread clients across source IPs when you want message-throughput load.

## Flags

- `--addr` public listen address, default `:8080`.
- `--admin-addr` pprof/metrics listener, default `127.0.0.1:6060`; non-loopback values are rejected.
- `--shutdown-at` RFC3339 timestamp. When reached, clients receive a final system frame and the root URL serves the static post-mortem page. If unset, the UI still shows a 48-hour display window from boot but the process does not self-stop.
- `--workers` epoll worker count, default `GOMAXPROCS*2`.
- `--version` print version and exit.

## Environment

- `KAHAL_TURNSTILE_SECRET` Cloudflare Turnstile secret. Empty disables verification for local dev.
- `KAHAL_TURNSTILE_SITE_KEY` site key embedded through `/config`.
- `KAHAL_TURNSTILE_BYPASS=true` force bypass for local development.
- `KAHAL_TRUSTED_CIDRS` comma-separated trusted proxy CIDRs for `CF-IPCountry` / `X-Forwarded-For`, default `127.0.0.1/32,::1/128,172.18.0.0/16,172.17.0.0/16,10.0.2.0/24`.
- `KAHAL_SHUTDOWN_AT` fallback for `--shutdown-at`.

Secrets are read from the environment and never logged.

## Deploying on polaris

```bash
cp .env.example .env   # or export the variables in your shell
docker compose -f docker-compose.polaris.yml up -d --build
```

The compose file sets `cpus: "2.5"`, `mem_limit: 4g`, `ulimits.nofile: 65536`, `read_only: true`, `cap_drop: ALL`, and publishes only `127.0.0.1:8093:8080`. The admin listener stays inside the container on `127.0.0.1:6060` and is never published.

Caddy on the host only needs:

```caddyfile
chat.example.com {
    reverse_proxy 127.0.0.1:8093
}
```

Cloudflare Tunnel routes the public hostname to Caddy. Make sure the tunnel passes the `CF-IPCountry` header and that `KAHAL_TRUSTED_CIDRS` contains the compose network used by Caddy. The default covers `172.18.0.0/16`, `172.17.0.0/16` and `10.0.2.0/24`, which are the common rootless-Docker host-to-container source ranges.

A hard stop example:

```bash
export KAHAL_SHUTDOWN_AT=2026-12-30T18:00:00Z
docker compose -f docker-compose.polaris.yml up -d --build
```

## WebSocket frames

Client to server:

```json
{"type":"message","body":"hello"}
{"type":"flag","id":42}
```

Server to client:

- `welcome` with `id`, `handle`, `country`.
- `messages` with `backlog` and a `messages` array; live batches are coalesced every 200 ms.
- `telemetry` once per second.
- `system` for notices and the final shutdown frame.
- `error` for validation or rate-limit feedback to the sender.

Messages live only in the 50-entry in-memory ring and in connected clients. Restarting the process loses everything.

## Benchmarks

Run on the host used for this build (AMD Ryzen 5 PRO 2400GE, 14 GiB RAM, `GOMAXPROCS=2` in the build environment):

```text
goos: linux
goarch: amd64
pkg: github.com/Allan-Ngugi-Nganga/kahal/internal/guard
cpu: AMD Ryzen 5 PRO 2400GE w/ Radeon Vega Graphics
BenchmarkAhoMatch-2            511483    2270 ns/op     0 B/op   0 allocs/op

pkg: github.com/Allan-Ngugi-Nganga/kahal/internal/hub
cpu: AMD Ryzen 5 PRO 2400GE w/ Radeon Vega Graphics
BenchmarkFanoutZeroAlloc-2     156421    7891 ns/op     0 B/op   0 allocs/op
```

| Benchmark | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| BenchmarkAhoMatch-2 | 2270 | 0 | 0 |
| BenchmarkFanoutZeroAlloc-2 | 7891 | 0 | 0 |

`BenchmarkFanoutZeroAlloc` pre-frames one packet and fans it out to 512 fake peers across all 64 shards. The zero-allocation result is the property that matters for the hot path: a broadcast does not allocate per peer.

Reproduce with:

```bash
go test -bench=. -benchmem ./...
go test -race ./...
```

## Limits

- **Single node only** for now. The Valkey broker is a stub and is not in the single-node path. Multi-node self-hosting needs a real broker adapter plus per-node presence semantics.
- **Zero disk writes** means no persistence and no crash recovery; stdout logs are process logs only.
- **Linux epoll is the production path**. macOS uses the standard net-loop fallback for local development.
- **Turnstile is optional** because local/dev setups may not have keys; production should set both the secret and site key.
- **No IP storage or logging** is intentional. The trade-off is that abuse handling is session-key based and resets when the process restarts.
- **Frontend budget** is verified by `web.TestFrontendBudget`: page, CSS and JS together gzip to about 4.4 KB (<15 KB).

## License

Apache-2.0. See [LICENSE](LICENSE).

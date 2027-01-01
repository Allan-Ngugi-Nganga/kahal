# Kahal

Anonymous 1-on-1 chat with a random stranger. No signup, end-to-end encrypted in your browser, and nothing stored.

<p align="center">
  <img src="docs/landing-desktop.png" alt="Kahal landing page: Talk to a stranger" width="100%">
</p>

<h3 align="center"><a href="https://kahal.space">Try it &rarr; https://kahal.space</a></h3>

- **No signup.** One tap puts you in a chat with a random stranger. No account, no profile, no phone number.
- **Encrypted in your browser.** Text and voice notes are encrypted on your device before they leave it. The server only relays ciphertext.
- **Nothing stored.** No database and no disk writes. When you leave, the chat is gone.

<p align="center">
  <img src="docs/chat-mobile.png" alt="Kahal chat on mobile, with text and a voice note" width="240">
</p>
<p align="center">
  <img src="docs/chat-desktop.png" alt="Kahal chat on desktop, with text and a voice note" width="540">
</p>

## Themes

Six appearance themes: *Midnight*, *Daylight*, *Forest*, *Ocean*, *Dusk* and *Sand*. Pick one from the palette button in the landing header; the choice is stored in `localStorage` (`kahal.theme`) and applied before first paint. Styling uses CSS custom properties, with theme overrides in `/static/theme.css`.

## Why

Kahal is one static Go binary with the web client embedded. It uses `gobwas/ws` over Linux epoll, keeps all state in memory, and needs no database, cache or message broker. It runs in rootless Docker on a 35W HP EliteDesk mini-PC (Ryzen 5 PRO 2400GE, 14 GiB RAM), behind Caddy and a Cloudflare Tunnel. The chat screen also supports optional end-to-end encrypted voice notes, a Report button, "good chat" ratings that feed a Country Vibes leaderboard, a local-only Passport, and a UI in 8 languages.

## Security

- **End-to-end encryption.** Each browser creates a non-extractable ephemeral ECDH P-256 key pair for every match and derives an AES-256-GCM key with HKDF-SHA256 (salt = `pair_id`, info = `kahal-v1`). Every message gets a fresh random 12-byte IV, and an encrypted counter makes the receiver drop replayed or out-of-order messages. A `key` frame that arrives after the session key exists is ignored.
- **Verification seal.** Both sides show a 16-character code (`XXXX-XXXX-XXXX-XXXX`) derived from the two public keys, visible in the chat header by default.
- **Voice notes.** Recorded clips. Voice unlocks only after both people have sent 3 text messages and both tap "Allow voice". Clips are capped at 30 seconds, encrypted with the same session key, and relayed only while voice is enabled for that pair. The server never stores or decodes audio.
- **Video chat.** A separate opt-in video chat queue, open 20:00-23:00 EAT. It uses WebRTC with relay-only Cloudflare TURN: media is encrypted between browsers, the relay cannot read it, and peers do not learn each other's IP address. SDP/ICE signalling is AES-GCM encrypted with the same session key and relayed in opaque 6 KB chunks. Camera and mic are previewed and explicitly confirmed before joining the queue. No recording, no storage, no auto-answer; Next re-queues in video mode and Stop closes the camera and reloads to the landing page.
- **Bot and abuse controls.** Cloudflare Turnstile runs invisibly and only when someone presses Start Chatting. `/ws` upgrades are accepted only from origins in `KAHAL_ALLOWED_ORIGINS` (default `https://kahal.space`). The Report button lets either person report their partner; 3 reports from distinct sessions shadow-ban that session from matching for 15 minutes, in memory only.
- **Rate limits and caps.** WebSocket frames and messages are capped at 8 KB. Each connection gets 5 frames per second with a burst of 10, and is disconnected after 50 frames over the limit. Find and skip together are limited to 20 per minute. There are at most 8 concurrent connections per client IP and 5000 in total (configurable), and connections idle for 10 minutes are closed.
- **Client identity.** Forwarded-IP headers are trusted only from configured proxy networks. The server prefers Cloudflare's `CF-Connecting-IP`, then the rightmost untrusted `X-Forwarded-For` entry, so a client cannot pick its own IP. The IP is turned into a session key with a boot-time random salt (HMAC-SHA256); raw IPs are never stored or logged.
- **Browser security headers.** Every response carries Content-Security-Policy, Strict-Transport-Security, X-Content-Type-Options: nosniff, Referrer-Policy, Permissions-Policy and Cross-Origin-Opener-Policy.
- **Locked-down deploy.** The container image is distroless and runs as non-root, with a read-only filesystem, all capabilities dropped and no-new-privileges. The admin pprof/metrics listener is restricted to loopback.

**Threat model.** The server relays the public keys, so a malicious or compromised server could swap them and sit in the middle. To rule that out, compare the 16-character code with your stranger over another channel. Because the server never sees plaintext, it also cannot moderate what people say; abuse handling relies on user reports, shadow-bans and rate limits. Distances are approximate, computed between country center points.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## Support

Kahal is free, open source, and has no ads. If it gave you a good conversation, you can help keep it running at [kahal.space/support](https://kahal.space/support) or through [GitHub Sponsors](https://github.com/sponsors/Allan-Ngugi-Nganga).

## For developers

The sections below cover the architecture, protocol, build, configuration, deployment and benchmarks.

## Architecture

```text
Browser A                    Kahal single Go binary                 Browser B
+---------------+            +--------------------------------+       +---------------+
| WebCrypto     |  find      | internal/ws                    |       | WebCrypto     |
| ECDH P-256    | ---------> | epoll + worker pool            | <---- | ECDH P-256    |
| AES-256-GCM   |  key/msg   | 16-frame non-blocking queue    |       | AES-256-GCM   |
| plaintext     | ---------> | internal/match                | ----> | plaintext     |
| stays local   |  skip/     |  single global queue           |       | stays local   |
|               |  report    |  pair lifecycle, skip/requeue  |       |               |
+---------------+            |  O(1) 1-to-1 relay, 1024B cap  |       +---------------+
                             |  report strikes -> 15m shadow-ban
                             | internal/guard                 |
                             |  Turnstile, trusted CIDRs,    |
                             |  boot-salted HMAC session keys|
                             | internal/telemetry             |
                             |  1 Hz /proc + hwmon snapshot   |
                             |  /telemetry + periodic frame   |
                             | admin 127.0.0.1:6060 pprof/metrics
                             +--------------------------------+
                                         |
                                         v
                          web/ embedded: vanilla TS + CSS
                          landing + chat
                          light/dark auto, Passport + Share canvas
```

## How it works

- **Matchmaker**: a global FIFO text queue and a separate video-night FIFO queue. Video waiters never match text waiters; old clients may still send `topic`; the server ignores it. Optional soft preferences (one interest tag and one language) win when shared, then relax after 10 seconds so the pool stays fluid. Recent partners are remembered for 15 minutes in RAM so Next does not pair the same two people immediately.
- **Pair lifecycle**: a match gets a random `pair_id`; both peers receive the partner's country (from trusted `CF-IPCountry` only) and the approximate great-circle distance between embedded ISO-3166 country centroids. Nothing is stored.
- **O(1) relay**: only two peers ever see a pair's frames. The server caps encrypted `msg` ciphertext at **1024 decoded bytes**, validates framing/sizes, and never decrypts or inspects plaintext.
- **E2EE handshake**: each browser generates a non-extractable ephemeral ECDH P-256 keypair on every match, sends the raw public key as a base64 string in a `key` frame, derives an AES-256-GCM key with HKDF-SHA256 (`salt=pair_id`, `info=kahal-v1`), and shows a 16-character verification seal: first 8 bytes of `SHA-256(sorted pubs)` grouped `XXXX-XXXX-XXXX-XXXX`.
- **Per-message encryption**: fresh 12-byte random IV for every message; an encrypted counter drops replayed or out-of-order text frames. Keys are dropped from JS state on skip, disconnect, or partner-left; a new match generates a fresh pair.
- **Voice notes**: recorded clips. Both peers must send 3 text messages, then both tap Allow voice. Clips are capped at 30 seconds, AES-GCM encrypted with `pair_id + note_id` as AAD, sent in 6 KB chunks, and relayed only while voice is enabled. The server validates MIME, chunk count, duration and byte total but never stores or decodes audio. Playback uses object URLs that are revoked on skip, next, partner leave or page close.
- **Voice call**: `find_voice` enters a third queue, `matched` carries `mode: voice`, and the same `rtc_*` signalling relay is used for audio-only WebRTC. No camera is requested. Voice pairs are always available; `voicecall.js` handles the microphone check, stage and controls.
- **Video chat**: `find_video` enters a separate queue, `matched` carries `mode: video`, and `rtc_start` / `rtc_chunk` / `rtc_end` relay the encrypted SDP/ICE blob in chunks capped at 32 KB. The Go server only checks framing and caps; it never parses media. Browsers fetch short-lived Cloudflare TURN credentials from `/turn` (server-held key, cached in memory, never written to disk). Production defaults to a 20:00-23:00 EAT window (`KAHAL_VIDEO_HOURS`, `KAHAL_VIDEO_ALWAYS` for local tests). The camera check offers a low-data 320x180/150 kbps mode; `/config` refreshes the open state and honest waiting count every 30 seconds.
- **Abuse controls**: `report` records distinct boot-salted HMAC session-key reports against the current partner; **3 distinct reporter sessions** shadow-ban that session from matching for **15 minutes** in RAM. Reporting also blocks that pair from meeting again for an hour. Slow consumers (16-frame queue full) are dropped and counted.
- **Good-chat ratings**: a `rate` frame is accepted at most once per peer per finished pair, only after the pair ended, and only when the pair exchanged at least **6** ciphertext messages. The partner's `CF-IPCountry` code receives the credit in a RAM-only `map[string]*CountryVibe` (`TotalChats`, `GoodChats`). `top_countries` exposes up to five countries with at least 3 rated chats, sorted by `good_pct` desc then `chats` desc.
- **Transport**: `github.com/gobwas/ws` + `wsutil`, Linux `epoll` (`internal/netpoll`) with one-shot notifications and a fixed pool of `runtime.GOMAXPROCS(0)*2` workers; no reader goroutine per idle connection on Linux. macOS uses the local net-loop fallback.
- **Privacy**: boot-time 32-byte random salt in RAM; per-session key is `HMAC-SHA256(salt, clientIP)` and never leaves memory; raw IPs are never stored or logged.
- **Telemetry**: 1 Hz snapshot with `online_count`, `active_pairs`, `countries_count`, `active_countries` (ISO-2 array), `top_countries` (`[{code, good_pct, chats}]`), and `p99_ms`; exposed at `/telemetry`, pushed as a lightweight frame, stored in an `atomic.Pointer[Snapshot]`.
- **Kill switch**: `--shutdown-at` RFC3339 sends a final `system` frame, closes WebSockets, and serves an embedded post-mortem page. `--admin-addr` must stay loopback.
- **Stickers**: built-in pack using Twemoji SVGs (CC-BY 4.0), served from `/static/stickers/` and sent as IDs inside the encrypted payload. In-chat *My stickers* lets users import photos (PNG/JPEG/WebP), keeps them locally in IndexedDB (`kahal-stickers`), and sends the encrypted bytes through the `stk_start` / `stk_chunk` / `stk_end` relay (64 KB cap, nothing stored).
- **Frontend**: vanilla TypeScript + CSS, zero frameworks. Full-bleed landing with the dotted world map, active-country pulses, a slider for Text/Voice/Video, an 18+ self-confirmation before chat, contact-style chat header, grouped text/voice bubbles with timestamps, swipe-to-reply quotes, long-press reactions with a full emoji picker, an emoji picker in the composer, an auto-growing composer, typing dots, 6+ message end-of-chat rating bar, partner-left notice, double-tap Skip, Passport, leaderboard, and canvas share card. Voice notes use native `MediaRecorder` and a separate `voice.js` module; gestures live in `chatui.js`, the map in `worldmap.js`, the share card loads from `sharepassport.js` on first use, and Video chat lives in `video.js` with relay-only WebRTC, fullscreen, camera flip and tap-to-swap PiP. Six selectable themes, default Midnight. The page+CSS+app JS shell stays under **16 KB gzip**.

## Wire protocol

Client to server:

- `{"type":"find"}` (any legacy `topic` field is ignored; while paired, leaves only after the skip cooldown)
- `{"type":"key","key":"<base64 raw public key>"}`
- `{"type":"msg","iv":"<base64 12-byte IV>","data":"<base64 AES-GCM ciphertext>"}` (`ciphertext` is accepted as an alias for `data`; <=1024 decoded bytes)
- `{"type":"typing","typing":true}`
- `{"type":"skip"}` (tears down pair, partner gets `partner_left` with the exchanged message count, sender is re-queued in the global queue; rejected until 10 seconds into the match or one received message)
- `{"type":"report"}` (reports current partner, regardless of message type)
- `{"type":"rate","good":true}` (once per finished pair, >=6 messages; credits partner country; `good:false` counts a rated chat without a good point)
- `{"type":"voice_ok"}` / `{"type":"voice_off"}` (pair voice consent; enabled only when both consent)
- `{"type":"vn_start","id":"<16 hex>","mime":"<allowed>","dur_ms":<int>,"chunks":<1-12>,"iv":"<b64 12-byte IV>"}`
- `{"type":"vn_chunk","id":"<16 hex>","seq":<int>,"data":"<b64 ciphertext chunk>"}` (own 15 chunks/sec bucket)
- `{"type":"vn_end","id":"<16 hex>"}`

Server to client:

- `welcome` (`id`, `country`)
- `matched` (`pair_id`; country and distance are never sent)
- `key`, `msg`, `typing`, `vn_start`, `vn_chunk`, `vn_end` relayed from the partner
- `voice_ready` (both sides have sent 3+ text messages), `voice_ok` (`enabled`, `you`, `peer`), `voice_off`
- `partner_left` (`messages` count lets the client show the 6+ end-of-chat bar)
- `rated` (`good` boolean ack for a rate frame)
- `reported`
- `error`
- `telemetry` (`data` snapshot once per second)
- `system` on shutdown

## Quick start

Requires Go 1.27.5+ (the `gobwas/ws` v1.6.1 module requires Go 1.26; the Dockerfile and local toolchain pin 1.27.5).

```bash
make test
make race
make bench
make lint
make build
KAHAL_ALLOWED_ORIGINS=http://127.0.0.1:8080 CGO_ENABLED=0 ./bin/kahal --addr :8080 --admin-addr 127.0.0.1:6060
```

Open `http://127.0.0.1:8080`, then open it in two tabs/devices to match. Admin pprof/metrics live only at `http://127.0.0.1:6060/debug/pprof/` and `/metrics`.

Benchmark concurrent matched pairs and relay latency:

```bash
./bin/kahal-bench -url ws://127.0.0.1:8080/ws -pairs 5 -rate 10 -duration 15s
# wss example:
./bin/kahal-bench -url wss://kahal.space/ws -pairs 3 -rate 5 -duration 10s
```

It establishes `-pairs` pairs (2 WebSocket clients each), sends opaque base64 test frames from one peer to the other at `-rate` messages/second per pair, and reports sent/received/failed plus average and p99 relay latency. `-clients` remains accepted as a deprecated alias for `pairs = clients/2`.

## Flags and environment

Flags:

- `--addr` public listen address, default `:8080`.
- `--admin-addr` pprof/metrics listener, default `127.0.0.1:6060`; non-loopback values are rejected.
- `--shutdown-at` RFC3339 hard stop. If unset, the UI still shows a 48-hour display window from boot but the process does not self-stop.
- `--workers` epoll worker count, default `GOMAXPROCS*2`.
- `--version` print version and exit.

Environment:

- `KAHAL_TURNSTILE_SECRET` Cloudflare Turnstile secret; empty disables verification for local dev.
- `KAHAL_TURNSTILE_SITE_KEY` site key returned by `/config`; if set, the landing renders Turnstile.
- `KAHAL_TURNSTILE_BYPASS=true` force bypass for local development.
- `KAHAL_ALLOWED_ORIGINS` comma-separated origins allowed to open `/ws`; default `https://kahal.space`. For local development set it to the origin you open, for example `http://127.0.0.1:8080`, or the upgrade is rejected with 403.
- `KAHAL_MAX_CONN` global concurrent connection cap, default `5000`.
- `KAHAL_MAX_CONN_PER_IP` concurrent connections per client IP, default `8`.
- `KAHAL_TRUSTED_CIDRS` trusted proxy CIDRs for `CF-IPCountry` / `X-Forwarded-For`; default `127.0.0.1/32,::1/128,172.18.0.0/16,172.17.0.0/16,10.0.2.0/24`.
- `KAHAL_SHUTDOWN_AT` fallback for `--shutdown-at`.
- `KAHAL_VALKEY_ADDR` Valkey address for daily aggregate stats, for example `kahal-valkey:6379` on polaris; empty disables stats. Daily keys use UTC dates and hourly `queue_joins`/`pairs_formed` buckets use EAT dates. Aggregate counters include `unique_visitors`, an estimate from a daily HyperLogLog fed with a RAM-only HMAC of client address plus user agent (the raw address and HMAC are never stored or logged). Queue abandons record reason (`cancelled` or `disconnected`), mode and wait buckets. Never IPs, user IDs, cookies or message content.
- `KAHAL_ADMIN_TOKEN` bearer token for `GET /admin/stats` on the loopback-only admin listener; empty disables the endpoint. Example: `curl -H "Authorization: Bearer $KAHAL_ADMIN_TOKEN" http://127.0.0.1:6060/admin/stats` (from a shell with access to the admin listener).
- `--stats` prints the daily aggregate stats report from Valkey and exits without starting the server or writing counters. In the distroless container: `docker exec kahal /kahal --stats`.

Secrets are read from the environment and never logged.

## Deploying on polaris

```bash
cp .env.example .env
docker compose -f docker-compose.polaris.yml up -d --build
```

The compose file sets `cpus: "2.5"`, `mem_limit: 4g`, `ulimits.nofile: 65536`, `read_only: true`, `cap_drop: ALL`, publishes only `127.0.0.1:8093:8080`, and mounts `/sys/class/hwmon:/sys/class/hwmon:ro` for CPU temperature telemetry. The admin listener remains inside the container on `127.0.0.1:6060` and is never published.

Caddy on the host only needs:

```caddyfile
chat.example.com {
    reverse_proxy 127.0.0.1:8093
}
```

Cloudflare Tunnel routes the public hostname to Caddy. Make sure the tunnel passes `CF-IPCountry` and that `KAHAL_TRUSTED_CIDRS` covers the rootless-Docker host-to-container ranges (`172.18.0.0/16`, `172.17.0.0/16`, `10.0.2.0/24`).

Hard stop example:

```bash
export KAHAL_SHUTDOWN_AT=2027-01-31T20:47:38Z
docker compose -f docker-compose.polaris.yml up -d --build
```

## Client-side Passport & Share

The Passport modal is stored only in `localStorage` (`kahal.passport.v1`) and tracks unique countries met (with flags), farthest stranger distance, longest chat duration, and total strangers met. The Share button draws a 1200x630 PNG locally with HTML5 canvas and uses `navigator.share` on mobile (or downloads the PNG on desktop). Nothing in the Passport or share card is sent to the server.

## Benchmarks

Run on the build host (AMD Ryzen 5 PRO 2400GE, 14 GiB RAM, `GOMAXPROCS=2`):

```text
BenchmarkAhoMatch-2            465583    2355 ns/op     0 B/op   0 allocs/op
BenchmarkPairRelay-2           299820    3985 ns/op   776 B/op   19 allocs/op
```

| Benchmark | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| BenchmarkAhoMatch-2 | 2355 | 0 | 0 |
| BenchmarkPairRelay-2 | 3985 | 776 | 19 |

`BenchmarkPairRelay` measures the in-memory `internal/match` relay path for one paired ciphertext frame including size validation and JSON framing. Live relay latency is also reported by `cmd/kahal-bench` and in `/telemetry` as `p99_ms`.

## Limits

- **Single node only**; pair state is in RAM and is intentionally lost on restart. There is no cluster fan-out.
- **Zero disk writes** means no persistence and no crash recovery; process logs go to stdout only.
- **Linux epoll is the production path**; macOS uses the net-loop fallback for local development.
- **Turnstile is optional** because local/dev setups may not have keys; production should set both secret and site key.
- **Shadow-bans and session keys are in RAM** and reset on restart; reports count distinct session keys (per boot-salted HMAC of the client IP), not accounts.
- **Plaintext never reaches the server**, so server-side content moderation is not possible; abuse handling is limited to pairing state, reports, shadow-bans, and frame size limits.
- **Frontend budget** is verified by `web.TestFrontendBudget` for the page, CSS and app shell JS (<16 KB gzip); the separate voice module loads alongside it.

## Contributing

Issues and pull requests are welcome. To report a security issue privately, see [SECURITY.md](SECURITY.md). Keep changes small and run `make lint`, `make test`, and `make race` before opening a pull request.

## License

Apache-2.0. See [LICENSE](LICENSE).

## Invite links

Landing **Invite** opens an ephemeral room, either a single-use friend link or a public fan queue. Links use unguessable tokens at `/j/<token>` and live only in RAM. The host chooses text, voice or video; a private link pairs the first opener directly with the host, while a public queue lets the host pick randomly or first in line. Closing the host tab, stopping the room or two hours of inactivity ends the room and tells waiting guests. No database, cookies or message history are involved. Invite pages carry `noindex` and `no-referrer` headers.

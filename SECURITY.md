# Security Policy

## Supported versions

| Version | Supported |
| --- | --- |
| `main` (latest) | Yes |
| 0.4.x | Yes |
| < 0.4.0 | No |

Only the latest release on `main` receives security fixes. The public instance at https://kahal.space runs the latest version.

## Reporting a vulnerability

Please do not open a public issue for security problems.

Report privately through GitHub's private vulnerability reporting: open the repository's **Security** tab and choose **Report a vulnerability** (https://github.com/Allan-Ngugi-Nganga/kahal/security/advisories/new).

Please include:

- the version or commit you tested,
- the affected component (server, web client, crypto, deploy configuration),
- steps to reproduce, or a minimal proof of concept,
- the impact you believe it has.

Please test against your own local instance rather than the public site where possible, avoid accessing or disrupting other people's chats, and do not run automated scanners or load tests against kahal.space.

## Response expectations

- We aim to acknowledge a report within 72 hours.
- We will keep you updated on triage and on a fix timeline.
- Once a fix is released, we are happy to credit you in the advisory unless you prefer to stay anonymous.

## Scope

In scope:

- the Go server (`cmd/`, `internal/`), including the WebSocket protocol, matchmaking, rate limits, origin checks and client identity handling,
- the web client (`web/`), including the end-to-end encryption, voice notes and rendering of partner content,
- the cryptographic design and its implementation,
- deployment configuration in this repository (`Dockerfile`, `docker-compose.polaris.yml`, CI).

Out of scope:

- volumetric denial of service against kahal.space or its network,
- vulnerabilities in Cloudflare, Caddy or other third-party infrastructure (report those to the vendor),
- social engineering of the maintainer or of users,
- missing headers or best-practice findings with no demonstrated impact,
- reports from automated scanners without a working proof of concept.

## Safe harbor

We will not pursue legal action against researchers who act in good faith, follow this policy, avoid privacy violations and service disruption, and give us reasonable time to fix an issue before disclosing it publicly.

## Threat model summary

- **What the server sees.** The server relays public keys, IVs and AES-GCM ciphertext. It never receives plaintext, and it stores nothing on disk. Session identity is a boot-salted HMAC of the client IP, kept in memory only; raw IPs are not stored or logged.
- **Key exchange.** Because the server relays public keys, a malicious or compromised server could substitute its own keys and perform a man-in-the-middle attack. Users can detect this by comparing the 16-character verification seal shown in the chat header with their stranger. Reports that break this assumption, or that show the seal can collide or be manipulated, are in scope.
- **Metadata.** Each side learns the other's country (from Cloudflare's `CF-IPCountry`) and an approximate distance between country center points. The relay necessarily sees connection metadata such as timing and message sizes.
- **Moderation.** Since the server cannot read messages, it cannot moderate content. Abuse controls are limited to Turnstile at connect time, origin checks, rate and size limits, user reports and temporary in-memory shadow-bans.
- **Endpoint security.** A compromised browser, extension or device can read the chat. This is outside the protection E2EE provides.

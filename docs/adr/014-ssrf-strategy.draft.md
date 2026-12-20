# ADR-014 (DRAFT — rewrite in your own words): SSRF strategy for HTTP callbacks

## Context
Tenants supply callback URLs that `kairos-worker` calls from inside our network. Without a guard, a URL such as `http://169.254.169.254/` (cloud metadata) or one whose DNS name points at 127.0.0.1 reaches internal services.

## Decision
- The authoritative check is in `net.Dialer.Control`, which receives the literal IP:port immediately before `connect(2)`. That covers each redirect hop, each Happy Eyeballs attempt, and DNS rebinding.
- The blocklist is a **superset** of SPEC §6.8. Beyond loopback, RFC 1918, link-local, CGNAT, multicast, unspecified and ULA, it also blocks 0.0.0.0/8, the IETF/TEST-NET/benchmark ranges, 240.0.0.0/4, and the IPv6 forms that embed an IPv4 address (NAT64 64:ff9b::/96, 6to4 2002::/16, Teredo 2001::/32). IPv4-mapped addresses are unmapped first.
- Pre-connect URL checks are defence in depth only: http/https only, no user-info, and rejection of non-canonical numeric hosts (`2130706433`, `0177.0.0.1`, `0x7f.1`, `127.1`), which some OS resolvers turn into IPs.
- No environment proxy (it would choose the IP for us), max 3 redirects with per-hop re-checks, a 1 MB response cap, a header allow-list, and a total timeout.

## Alternatives considered
- URL validation plus a DNS lookup before the request: vulnerable to rebinding between lookup and connect.
- An egress proxy (e.g. Smokescreen): strong, but another moving part. It is a reasonable later addition.

## Consequences
- Callbacks to private networks are impossible, even for self-hosters. An explicit per-tenant allow-list would be a future ADR.

## Status
Draft (agent). Awaiting the developer's rewrite and approval.

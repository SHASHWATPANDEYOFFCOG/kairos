# ADR-014: SSRF protection for HTTP callbacks

Status: Accepted

## Context
Tenants supply callback URLs that `kairos-worker` calls from inside the deployment's network. Without a guard, a URL such as `http://169.254.169.254/` (cloud metadata), or a host name that resolves to 127.0.0.1, reaches internal services.

## Decision
- The authoritative check runs in `net.Dialer.Control`, which receives the literal IP and port immediately before `connect(2)`. That covers every redirect hop, every Happy Eyeballs attempt and DNS rebinding.
- Blocked: loopback, RFC 1918, link-local, CGNAT, multicast, unspecified and ULA addresses, plus 0.0.0.0/8, the documentation and benchmark ranges, 240.0.0.0/4, and IPv6 forms that embed an IPv4 address (NAT64 `64:ff9b::/96`, 6to4 `2002::/16`, Teredo `2001::/32`). IPv4-mapped addresses are unmapped first.
- URL checks before connecting are defence in depth: `http` and `https` only, no user-info, and no non-canonical numeric hosts (`2130706433`, `0177.0.0.1`, `0x7f.1`, `127.1`), which some resolvers turn into addresses.
- No proxy from the environment (it would choose the address for us), at most 3 redirects with a check on each hop, a 1 MB response cap, a header allow-list and a total timeout.

## Alternatives considered
- **Validating the URL and resolving it before the request.** Open to rebinding between the lookup and the connection.
- **An egress proxy such as Smokescreen.** Strong, but another moving part; it can be added in front later.

## Consequences
- Callbacks to private networks are impossible, even for self-hosted deployments. A per-tenant allow-list would be its own decision.
- The adversarial cases (numeric encodings, IPv6 forms, rebinding, redirect chains) are covered by table tests.

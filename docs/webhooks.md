# Receiving Kairos HTTP callbacks

A job of kind `http.request` is executed by `kairos-worker`, never by the server:

```json
{"url": "https://billing.example.com/hooks/settled", "method": "POST",
 "headers": {"X-Request-Id": "r-1"}, "body": {"invoice": "inv_42"},
 "expected_status": [200, 202, 204], "timeout_ms": 5000}
```

## What the receiver gets

| Header | Meaning |
|---|---|
| `Kairos-Signature: t=<unix>,v1=<hex>` | `HMAC-SHA256(secret, t + "." + raw_body)` |
| `Idempotency-Key` | The job's idempotency key, or its job ID. Delivery is **at-least-once**, so deduplicate on it |

Only `Content-Type`, `Accept`, `User-Agent`, `Idempotency-Key` and `X-Request-Id` are
copied from the payload. Any other header (for example `Authorization` or `Host`) is dropped.

## Outcomes

| Response | Job outcome |
|---|---|
| Status in `expected_status` (default 200/201/202/204) | succeeded |
| 408, 429, 5xx, timeout, connection error | retried with backoff until `max_attempts` |
| Any other status | dead (permanent) |
| Destination resolves to a private, loopback, link-local, CGNAT or metadata address | dead (SSRF block, checked at connect time on every redirect hop) |

## Secrets and rotation

An admin calls `AuthService.RotateSigningSecret`. The new secret is shown **once**,
hex-encoded. Every older secret stays valid for 24 hours, so during a rotation the
receiver should accept either secret. `kairos-worker` reads the newest secret with its
worker key every minute, so it starts signing with the new one within a minute.

## Verifying (Go, standard library only)

```go
func verify(header string, body []byte, secrets [][]byte, now time.Time) bool {
	var ts int64
	var sigs [][]byte
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case "v1":
			if b, err := hex.DecodeString(v); err == nil {
				sigs = append(sigs, b)
			}
		}
	}
	if d := now.Sub(time.Unix(ts, 0)); ts == 0 || d > 5*time.Minute || d < -5*time.Minute {
		return false
	}
	for _, s := range secrets {
		m := hmac.New(sha256.New, s)
		fmt.Fprintf(m, "%d.", ts)
		m.Write(body)
		want := m.Sum(nil)
		for _, got := range sigs {
			if hmac.Equal(want, got) {
				return true
			}
		}
	}
	return false
}
```

## Verifying (Node.js)

```js
import crypto from "node:crypto";

export function verify(header, rawBody, secrets, nowMs = Date.now()) {
  const parts = Object.fromEntries(header.split(",").map((kv) => kv.split("=")));
  const t = Number(parts.t);
  if (!Number.isInteger(t) || Math.abs(nowMs / 1000 - t) > 300) return false; // 5-minute window
  const got = Buffer.from(parts.v1 ?? "", "hex");
  return secrets.some((s) => {
    const want = crypto.createHmac("sha256", Buffer.from(s, "hex")).update(`${t}.`).update(rawBody).digest();
    return want.length === got.length && crypto.timingSafeEqual(want, got);
  });
}
```

Always verify against the **raw** body bytes, before any JSON parsing.

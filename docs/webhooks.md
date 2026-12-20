# Verifying Kairos callbacks

Every `http.request` callback carries:

```
Kairos-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256(secret, t + "." + raw_body)>
```

Receivers must:
1. Recompute the HMAC over the **raw** request body. Re-serialised JSON will not match.
2. Compare it in constant time.
3. Reject timestamps more than 5 minutes from your clock. This defeats replays.
4. During a secret rotation (24 h overlap), accept a match against either secret.

## Go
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

## Node.js
```js
import crypto from "node:crypto";
export function verify(header, rawBody, secrets, nowMs = Date.now()) {
  const parts = Object.fromEntries(header.split(",").map((p) => p.trim().split("=")));
  const t = Number(parts.t);
  if (!t || Math.abs(nowMs / 1000 - t) > 300 || !parts.v1) return false;
  const got = Buffer.from(parts.v1, "hex");
  return secrets.some((s) => {
    const want = crypto.createHmac("sha256", s).update(`${t}.`).update(rawBody).digest();
    return want.length === got.length && crypto.timingSafeEqual(want, got);
  });
}
```

Test vector (secret `whsec_test_secret`, body `{"order":"o_781"}`, t `1767225600`):
`v1=f5e5358770947526c501794d77fff1f531a9f4d2939fdc96ac715ea181f93571`

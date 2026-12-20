# HTTP callback endpoint failures (4xx, 5xx, timeouts)

`http.request` jobs handled by `kairos-worker` fail to deliver.

## Symptoms
- `last_error` contains `httpexec: unexpected status: 503`, `context deadline exceeded`, `connection refused`, or `destination blocked by SSRF policy`.
- Callback jobs pile up in `scheduled` with growing `attempts`, or land in `dead`.

## How outcomes are decided
| Response | Outcome |
|---|---|
| Status in `expected_status` (default 200/201/202/204) | succeeded |
| 408, 429, 5xx, timeout, connection error | retried with backoff until `max_attempts` |
| Other 4xx | dead immediately: the receiver rejected the request |
| SSRF block (private, loopback, link-local, metadata IP) | dead immediately: retrying cannot change the destination |

## Diagnosis
1. **5xx and timeouts**: the receiver is down or overloaded. Check its health; Kairos keeps retrying with full jitter.
2. **401/403**: the receiver is probably rejecting the `Kairos-Signature`. Common causes:
   - Verifying re-serialised JSON instead of the raw body.
   - Clock skew over 5 minutes.
   - The secret was rotated and the receiver only knows the new or the old one. During the 24 h overlap it should accept both.
3. **404/410**: the URL in the payload is wrong or was retired.
4. **SSRF blocks**: the URL resolves to an internal address. This is intentional. Callbacks may only reach public endpoints, and the check runs at connect time on every redirect hop, so DNS rebinding cannot bypass it.

## Mitigation
- Fix the receiver, then `ReplayDeadJobs` for the callback queue (dry run first).
- If the receiver is overloaded, lower the callback queue's `rate_limit_per_sec` or `max_concurrency` instead of letting retries hammer it.
- Rotate the signing secret with `RotateSigningSecret` if it leaked. `kairos-worker` picks up the new secret within a minute.

## Prevention
- Receivers should deduplicate on `Idempotency-Key` (delivery is at-least-once) and verify signatures as shown in `docs/webhooks.md`.

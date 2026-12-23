# Kairos dashboard

The operator console for Kairos: live cluster view, queues, jobs, dead-letter
replay, cron schedules with plain-English drafts, workflow runs, workers,
failure groups with AI triage, the Ops Copilot, knowledge search and settings.

- Next.js 16 (App Router), React 19, Tailwind CSS 4, TanStack Query, Lucide icons.
- Every number comes from the Kairos API. Live views poll every 2 s and pause
  while the tab is hidden.
- Requests go to `/kairos.v1.*` on the same origin and are rewritten to
  `KAIROS_API_URL` (default `http://localhost:8080`). The access token lives in
  memory only; the rotating refresh token is an HttpOnly cookie.
- Model output is rendered as plain text with citation chips, never as HTML or
  Markdown. Copilot actions run only when the operator presses "Run as me".

```sh
pnpm install
KAIROS_API_URL=http://localhost:8080 pnpm dev   # http://localhost:3000
pnpm lint && pnpm build
```

For sample data, run `make demo` from the repository root and sign in as
`demo@kairos.dev` / `kairos-demo-password`.

When kairos-server runs over plain HTTP on a non-localhost host, start it with
`INSECURE_COOKIES=true` so the browser accepts the refresh cookie.

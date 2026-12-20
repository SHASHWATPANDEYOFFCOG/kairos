# ADR-007 (DRAFT — rewrite in your own words): Hand-written cron parser, robfig as oracle

## Context
Kairos must fire cron schedules exactly once across nodes and across DST changes. The runner in robfig/cron is in-process and not distributed. We still need a parser and next-fire computation.

## Decision
- Write our own lexer and recursive-descent parser (`internal/cron`) for 5-field expressions and the macros @yearly/@annually/@monthly/@weekly/@daily/@midnight/@hourly.
- Use `robfig/cron/v3` **only in tests**, as a differential oracle on random expressions in UTC and Asia/Kolkata (`oracle_test.go`).
- **Day fields follow Vixie cron:** a day field is "unrestricted" when its first character is `*`. If either day field is unrestricted, a day must match both; otherwise matching either one is enough. robfig differs for `*/N` and `N,*`; this is listed in `differences_test.go`.
- **DST:** a wall time inside a spring-forward gap fires at the first instant after the gap. A wall time that occurs twice fires once, at its first occurrence. Several gap times collapse to one fire.
- Expressions that can never fire (`0 0 30 2 *`) are rejected at parse time.

## Alternatives considered
- robfig's parser in production: a well-tested dependency, but its DST and day-field behaviour is not what we document, and the parser is a strong portfolio piece.
- Iterating instants instead of wall-clock times: simpler, but it makes gap and overlap semantics accidental rather than designed.

## Consequences
- We own the parser's bugs. The oracle test caught one already (day-of-week `1/1` wrapping onto Sunday via the `7` alias).
- Fall-back days lose a second firing for hourly schedules in the repeated hour, by design. Document this in the cron editor's DST warning.

## Status
Draft (agent). Awaiting the developer's rewrite and approval.

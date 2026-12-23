# ADR-007: A hand-written cron parser, with robfig/cron as a test oracle

Status: Accepted

## Context
Kairos fires cron schedules exactly once across nodes and across DST changes. robfig/cron's runner is in-process and not distributed, so Kairos needs its own firing logic either way. The question is whether to own the parser and next-fire computation too.

## Decision
- `internal/cron` has its own lexer and recursive-descent parser for 5-field expressions and the macros `@yearly`, `@annually`, `@monthly`, `@weekly`, `@daily`, `@midnight` and `@hourly`.
- `robfig/cron/v3` is used **only in tests**, as a differential oracle on random expressions in UTC and Asia/Kolkata (`oracle_test.go`).
- **Day fields follow Vixie cron.** A day field is unrestricted when it starts with `*`. If either day field is unrestricted, a day must match both; otherwise matching either is enough. robfig differs for `*/N` and `N,*`, and `differences_test.go` lists those cases.
- **DST.** A wall time inside a spring-forward gap fires at the first instant after the gap. A wall time that occurs twice fires once, at its first occurrence. Several times inside one gap collapse into one fire.
- Expressions that can never fire, such as `0 0 30 2 *`, are rejected when parsed.

## Alternatives considered
- **robfig's parser in production.** Well tested, but its day-field and DST behaviour is not the behaviour Kairos documents.
- **Iterating instants instead of wall-clock times.** Simpler, but gap and overlap behaviour would then be accidental rather than designed.

## Consequences
- Kairos owns the parser's bugs. The oracle has already caught one: a day-of-week `1/1` wrapping onto Sunday through the `7` alias.
- On fall-back days an hourly schedule fires once in the repeated hour. The schedule editor warns about this.

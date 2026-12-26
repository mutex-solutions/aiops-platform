# Alarms of a sample sender

`contrib/signal-ingest-sample` reads the alarms of a sample sender: a system with an alert payload of
its own, which posts one alarm at a time and tries again after a 5xx alone. It contributes one parser to
the `signals` registry, and it is the pattern for such a plugin.

`aiopsctl plugin new signals <owner>/<name> --lang go` writes the skeleton. What was written by hand here
is `internal/payload`, the route in `plugin.go` with its busy answer and its label map, the payloads in
`fixtures/signals`, and the test of an alarm.

## Turning it on

The image `aiops-contrib` ships the row `signal-ingest-sample`, disabled, in each server profile that
lists `aiops-selfhost`:

    aiopsctl plugin enable signal-ingest-sample --profile <profile>
    aiopsctl ingest-token create --name sample-sender

The sender posts to `/v1/ingest/signal-ingest-sample` with the token as its bearer token.

## What it reads

| Field of the payload | Meaning |
|---|---|
| `event` | `alarm.raised` or `alarm.cleared`; any other event is refused |
| `suppressed` | How many alarms the sender left out |
| `alarm.id` | The id that an alarm and its end share |
| `alarm.raised`, `alarm.cleared` | The times of the alarm, RFC 3339; `alarm.raised` is required on both events |
| `alarm.title` | The text of the `summary` annotation |
| `alarm.grade` | The severity |
| `alarm.fields` | The labels as the sender spells them; `app` names the service |

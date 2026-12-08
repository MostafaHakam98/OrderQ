# Logs

`docker compose logs -f orderbot` shows one line per event, in Cairo time:

```
Dec 06 10:36:23 INFO  payment reminder sent  event=tick chat=1203…@g.us order=Costa#4 unpaid=6 mentioned=4 reminder_msg=3EB0BF23…
Dec 06 10:41:02 WARN  not applied            event=message chat=1203…@g.us msg=3A70… why="Which restaurant?"
Dec 06 10:52:40 ERROR send split failed      event=message chat=… msg=… order=Costa#4 impact="split not posted" err="…"
```

The format is `<date> <time> <LEVEL> <message> key=value…`. A value is quoted when it
contains spaces. The message is a fixed phrase, so you can search or count by it.

## Levels

| Level | Meaning | What to do |
|---|---|---|
| `ERROR` | Something broke, and someone was affected or data may be wrong. `impact=` says what happened to them. | Always a bug or an outage. Investigate. |
| `WARN`  | The bot couldn't do what someone asked (they saw 🤔), or an outside service is unreliable. | One alone is usually fine. The same `why` or message over and over points to a bug. |
| `INFO`  | Normal outcomes: an order opened, changed or closed, a split posted, a payment marked, a reminder sent. | Use these to rebuild what happened. |
| `DEBUG` | Detail: each incoming message and reaction, chatter ignored. Hidden unless `LOG_LEVEL=debug`. | Turn on to trace one problem. |

## Following one event

Each line logged while the bot handles one thing carries:

- `event=message` (with `chat`, `msg`), `event=reaction` (with `chat`, and `msg` = the message
  reacted to), or `event=tick` (the 15-second timer: cutoffs, reminders, deletions).
- `order=<Restaurant>#<id>` when it concerns an order. The id is the stored order id.

To follow one message, filter by its `msg=`. To follow one order, filter by `order=`.

## What to look for

| Pattern | Likely problem |
|---|---|
| `ERROR panic` (with `stack=`) | A crash in the code. The bot carried on, but that message was dropped. |
| `ERROR … failed` with `store:` | The database. Changes may be lost on restart. |
| `ERROR send … failed`, `edit … failed`, `react failed` | The chat platform refused or was unreachable. |
| `ERROR llm failed` | Gemini was still down after the retries. |
| `WARN thumbs-up matched no share` | Someone reacted 👍 to pay, but the bot couldn't tell which share is theirs. Their payment wasn't recorded. |
| `WARN llm misread list`, `WARN receipt doesn't match order`, `WARN cutoff not understood` | The model or the parser misunderstood input. |
| `WARN not applied` with the same `why` many times | Users keep hitting the same wall. Could be a confusing rule or a bug. |
| `WARN model busy, retrying` | Normal now and then. Constant retries mean the model (Gemini) is having an outage. |
| `WARN whatsapp disconnected` without `whatsapp connected` after it | The bot is offline. |
| `ERROR not mirroring to OrderQ: bad setting` | `ORDERQ_URL`, `ORDERQ_USERNAME` or `ORDERQ_PASSWORD` is malformed or missing. The bot runs without OrderQ; fix `.env` and restart. |
| `WARN orderq: order not mirrored` (or `prices not mirrored`) without `orderq: mirror caught up` after it | OrderQ is down or refuses the bot's account (`ORDERQ_URL`). The chat isn't affected. OrderQ shows older copies and is retried every minute; later failures are logged at `DEBUG` only. |
| `WARN orderq: payment marked in OrderQ not applied` | A payment was changed in OrderQ for an order the bot no longer has split (deleted, or changed meanwhile). OrderQ and the chat disagree until the order changes again. |
| `ERROR whatsapp logged out` | The bot was unlinked. Delete the session and link it again. |

Lines with `src=whatsapp/…` come from the WhatsApp library itself.

## Settings

- `LOG_LEVEL`: `debug`, `info` (default), `warn` or `error`.
- `LOG_COLOR`: `1` for colors, `0` for plain text. The default is colors only on a
  terminal, so `docker compose logs` stays plain and easy to parse.

## What's never logged

Message text, prices and amounts. See [data-retention.md](data-retention.md).

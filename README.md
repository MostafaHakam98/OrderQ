<img src="assets/icon.svg" width="64" height="64" alt="">

# order-bot

A group-chat bot that collects a food order, posts one combined list for the person
ordering, and splits the receipt between everyone. It has no commands: it understands
plain messages (English, Arabic, Franco-Arabic) through Google Gemini. It answers with
reactions wherever it can. Runs on Telegram now; WhatsApp is planned.

Design and decisions: [PLAN.md](PLAN.md).

## Run it

You need Docker, a Telegram bot token and a Gemini API key.

1. **Create the bot**: in Telegram, open [@BotFather](https://t.me/BotFather):
   - `/newbot` → pick a name and username → copy the token.
   - `/setprivacy` → choose the bot → **Disable** (so it can read group messages).
2. **Get a Gemini key** at <https://aistudio.google.com/apikey>.
3. **Configure**: `cp .env.example .env`, then put both values in `.env`.
4. **Start**: `docker compose up -d --build`, and follow the logs with `docker compose logs -f`.
   You should see `started bot=@yourbot`.
5. **Group**: create a test group, add the bot, and make it an **admin** (Telegram only
   sends reactions to admin bots, and paying is a 👍 reaction). Allow reactions in the group.

Data lives in the `data` Docker volume (one SQLite file).

## Use it

| You say | Bot |
|---|---|
| a list with a header: `Costa Order Cuttoff 9:20:` + lines | 👍: opens the order (you're the initiator), closes at the cutoff |
| `@yourbot order from Lamada, close in 30 min` | 👍 (another way to open; time optional) |
| the list reposted and edited as usual | 👍, or 👀 if it kept someone else's line your list left out |
| `add 1 pepsi for me`, `remove my fries`, `2 batates for omar` | 👍 |
| `close it, I'm ordering` (person who opened it) | posts the numbered combined list |
| a photo of the receipt (anyone in the order) | posts the split, priced from the receipt |
| or typed: `1 is 85, 2 is 15`, then `total 612 delivery 25` (opener) | 👍, then the split |
| 👍 on the split message | marks you paid (remove it to undo) |
| `@yourbot I'm marven` | 👍: links you to the name "marven" in lists |
| reply `?` to a message the bot reacted 🤔 to | one line explaining why |

If several orders are open, reply to the order's opening message so the bot knows which
one you mean.

The bot learns: each receipt teaches the official item names and how your group writes
them ("cappuccino M" = Cappuccino, Medio, Full Cream Milk). Known lines are then read
without Gemini, so it gets faster and uses fewer free-tier calls over time. Items the
restaurant swapped (shown under "Not as ordered") are never learned. Plain chatter is
never sent to Gemini. Unpaid shares get one reminder a day at a random time between 10:00 and
19:00 (Cairo). Orders are deleted a week after opening once everyone has paid.

## Check the LLM

Runs the real Lamada lists and some free-text samples through Gemini:

```sh
docker compose run --rm --entrypoint /eval orderbot
```

## Develop

All Go tooling runs in Docker:

```sh
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine go test ./...
```

Layout: `bot/` core (orders, merging, split, payments, jobs) · `llm/` Gemini ·
`store/` SQLite · `telegram/` Telegram adapter · `cmd/eval` LLM check · `main.go`.

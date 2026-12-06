<img src="assets/icon.svg" width="64" height="64" alt="">

# OrderQ

A group-chat bot that collects a food order, posts one combined list for the person
ordering, and splits the receipt between everyone. It has no commands: it understands
plain messages (English, Arabic, Franco-Arabic) through Google Gemini. It answers with
reactions wherever it can. Runs on Telegram or WhatsApp.

Design and decisions: [PLAN.md](PLAN.md).

## How it's organized

One binary in one container:

```
bot/ (Telegram or WhatsApp)  →  api/ (order logic)  →  model/gemini or model/openai (LLM)
                                    ↓
                                 store/ (SQLite)
```

`api` only knows two small interfaces, a chat (`api.Chat`) and a model (`api.Model`), so the
platform is a config choice (`PLATFORM=telegram|whatsapp`) and the model can be swapped
without touching the order logic.

## Run it

You need Docker and a Gemini API key from <https://aistudio.google.com/apikey>. Copy the
config: `cp .env.example .env`, put the key in `GEMINI_API_KEY`, then set up one platform.

**Self-hosted model instead of Gemini.** Any OpenAI-compatible server works (vLLM, llama.cpp,
Ollama, LM Studio), if its model can read images (for receipts):

```
MODEL_PROVIDER=openai
OPENAI_BASE_URL=http://localhost:8000/v1   # the API root, without /chat/completions
OPENAI_MODEL=Qwen3-VL-8B-Instruct
```

It gets the same prompts and answer schemas as Gemini. Servers that ignore `response_format`
are fine: the schema is in the prompt, and an answer that isn't valid JSON is sent back once
to be fixed. Reasoning models answer without thinking unless `OPENAI_THINKING=1`.

### Telegram (default)

1. In Telegram, open [@BotFather](https://t.me/BotFather):
   - `/newbot` → pick a name and username → put the token in `TELEGRAM_TOKEN`.
   - `/setprivacy` → choose the bot → **Disable** (so it can read group messages).
2. `docker compose up -d --build`, then `docker compose logs -f` until you see `started`.
3. Add the bot to the group and make it an **admin** (Telegram only sends reactions to admin
   bots, and paying is a 👍 reaction). Allow reactions in the group.

### WhatsApp

The bot runs as a linked device of a normal WhatsApp account, like WhatsApp Web. This is
unofficial, so **use a spare number**, not your personal one.

1. In `.env`: `PLATFORM=whatsapp` and `WHATSAPP_PHONE=` the bot's number, digits only
   (e.g. `201001234567`).
2. `docker compose up -d --build`, then `docker compose logs -f`. The log shows
   `LINK WHATSAPP ... code=ABCD-EFGH`.
3. On the bot's phone: WhatsApp → **Linked devices** → **Link a device** → **Link with phone
   number instead**, and enter the code (within about 2 minutes; restart for a new code).
4. The log says `whatsapp linked`, then `started`. The session is saved in the `data` volume,
   so later restarts don't need the code.
5. Set the bot account's WhatsApp profile name to **OrderQ**, so people find it as `@OrderQ`
   when they mention it.
6. Add the bot's number to the group. No admin rights needed.

Data lives in the `data` Docker volume (SQLite files).

## Use it

The first time OrderQ sees a message in a group, it introduces itself once:

> 👋 I'm OrderQ. To start an order, mention me: "@OrderQ order from Costa, close in 30 min".
> I'll combine everyone's items, split the receipt, and remind whoever still owes. Message
> me privately for help.

Any private message gets a short help text listing what's below.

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

If several orders are open and the bot can't tell which one you mean, it lists them,
numbered, and asks you; reply to that message with the number. (Replying to an order's
first message also works.)

The bot learns: each receipt teaches the official item names and how your group writes
them ("cappuccino M" = Cappuccino, Medio, Full Cream Milk). Known lines are then read
without Gemini, so it gets faster and uses fewer free-tier calls over time. Items the
restaurant swapped (shown under "Not as ordered") are never learned. Plain chatter is
never sent to Gemini. Unpaid shares get one reminder a day at a random time between 10:00 and
19:00 (Cairo). Each order gets its own reminder message: who still owes on it and how much, then who to
transfer the money to and their payment link if saved; a 👍 on it marks the reactor's
shares of that order paid. On WhatsApp the reminder mentions everyone it can
match to an account (others are listed by the name written in the order); on Telegram it
uses @usernames. The bot loads a WhatsApp group's member list when it first works there
(and hourly after), so written names match people who never spoke (by full name, first name
or username). When someone writes one of their own names beside an item ("latte (aloush)"
from Abdallah Aloush), that name is remembered as theirs, unless it's another member's name
too. Orders are deleted 2 days after everyone has paid ([data retention](docs/data-retention.md)).

**Payment links.** When someone posts an InstaPay link (`https://ipn.eg/S/…`, or InstaPay's
own "Click the link to send money to …" text), the bot saves it as theirs (or as the
mentioned person's) and reacts 💳. It then shows the link on their splits and in reminders
when they are owed money. A new link replaces the old one, and "forget my link" deletes it
([data retention](docs/data-retention.md#payment-links)).

**Instapay requests.** A message that starts with "Instapay" (or "انستا باي") asks the group to
pay someone, without Gemini. "Instapay 50 please" means pay the sender 50 EGP. "Instapay
@youssef_ouf" means pay the person mentioned. The bot reacts 👍, then posts a reminder every 3
hours between 10:00 and 22:00 (Cairo) until the person being paid reacts 👍 to the request or a
reminder. The sender can close it the same way.

## Check the LLM

Runs the real Lamada lists and some free-text samples through the configured model (Gemini
by default):

```sh
BUILD_TARGET=test docker compose run --build --rm --entrypoint /eval orderbot
```

## Develop

All Go tooling runs in Docker:

```sh
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine go test ./...
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine go test -tags dev ./...  # with the testing commands
```

**Deploy and test images.** `docker compose up -d --build` builds the deploy image: only the
bot, without the testing commands (`DEV_IMPERSONATE`) or `/eval`. Test files never reach
any image. For testing, put `BUILD_TARGET=test` in `.env`: that image is built with
`-tags dev` and also has `/eval`. Remove it before deploying.

Layout: `api/` order logic (lists, merging, receipts, split, payments, jobs) ·
`bot/telegram`, `bot/whatsapp` chat platforms · `model/` the LLM (`llm/` prompts and schemas,
`gemini/`, `openai/` adapters) · `store/` SQLite ·
`logx/` log format · `cmd/eval` LLM check · `main.go` wiring.

Logs: [docs/logging.md](docs/logging.md) explains the levels, how to follow one message or
order, and which lines point to bugs. `LOG_LEVEL=debug` shows every message and reaction.

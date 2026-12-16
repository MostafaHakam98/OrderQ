<img src="assets/icon.svg" width="64" height="64" alt="">

# Qcrumb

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
to be fixed. On a server that holds the model to a schema (vLLM, SGLang...), set
`OPENAI_JSON_SCHEMA=1` to also send it as `response_format`: answers are always valid JSON and
come faster. Reasoning models answer without thinking unless `OPENAI_THINKING=1`.

**Read every message (local models only).** By default only messages that look like part of
an order reach the model. With `LLM_READS_ALL=1` every group message does, with the dozen
before it (people shown as "sender" / "person 1", never by name), so the bot follows
conversations: "Had 3ayz costa?" opens a Costa order, and "Latte medium full cream milk"
after it adds a latte. The bot then stays silent about any message it wasn't sure of (no
🤔), unless it was mentioned or replied to. It refuses to start unless
`MODEL_PROVIDER=openai` and `OPENAI_BASE_URL` is on this machine or the local network.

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
5. Set the bot account's WhatsApp profile name to **Qcrumb**, so people find it as `@Qcrumb`
   when they mention it.
6. Add the bot's number to the group. No admin rights needed.

Data lives in the `data` Docker volume (SQLite files).

### OrderQ as the manager's view (optional)

The bot is the interface for the people ordering; an
[OrderQ](https://github.com/MostafaHakam98/OrderQ) server can be the interface for managers:
every order, who owes what, who paid, and the prices learned from receipts, in OrderQ's web
UI and reports. Nothing changes in the chat. The bot's own database stays the source of
truth, OrderQ gets each change in the background, and if OrderQ is down the bot works as
before and catches up later.

1. In OrderQ, make an account with the **admin** role for the bot (only admins can add
   users), e.g. in `python manage.py shell`.
2. In `.env`: `ORDERQ_URL=` OrderQ's API root (`http://<host>:19992/api`),
   `ORDERQ_USERNAME=` and `ORDERQ_PASSWORD=` that account.
3. Restart. The log says `mirroring to OrderQ`. If a setting is wrong it says
   `not mirroring to OrderQ: bad setting` instead, and the bot runs without OrderQ.

OrderQ then has each restaurant with a "Learned from receipts" menu holding the prices the
bot learned, and an order per bot order, private and collected by the bot's account (OrderQ
managers and admins see them all): OPEN while it's collecting or waiting for prices; once
split, each person's items, the fees and a payment per share (ORDERED); CLOSED when everyone
paid. Orders the bot cancels or deletes are deleted from OrderQ too (newer OrderQ versions
only mark them `DELETED` and keep them).

Newer OrderQ versions also notify an order's users themselves ("has been locked", "You owe
… to orderbot"). People matched to their OrderQ account by phone (below) get these too, on
top of the bot's messages in the chat.

**Payments both ways.** A payment marked paid (or unpaid) in OrderQ is marked in the chat
within about 20 seconds, as if that person had reacted 👍: reminders stop for them (the split
message isn't edited after a payment). In OrderQ's UI the "mark paid" button is there for the bot's account
(the collector of every mirrored order) and for the payer themselves. The initiator's share
always stays paid, so unmarking it in OrderQ is undone.

**People.** On WhatsApp, someone whose number is the phone number on an OrderQ user's profile
is that user: put each person's WhatsApp number on their profile (`+20 100 123 4567`,
`0100 123 4567` and `201001234567` all work) and their items and payments land on their own
account. The numbers are compared inside the bot; it never sends one to OrderQ. Everyone
else (an unknown or hidden number, Telegram, a name written in a list) is an anonymous OrderQ
user with their display name and a hashed username. A number added to a profile later
counts from that person's next order (or the next change to a split they're on). Details:
[orderq/orderq.go](orderq/orderq.go).

## Use it

Send "@Qcrumb introduce yourself" in a group and it posts:

> 👋 I'm Qcrumb. I combine everyone's items, split the receipt, and remind whoever still owes.
>
> Qcrumb in 3 lines:
> 1. Start by mentioning me: "@Qcrumb order from baraka, cutoff 2pm"
> 2. Reply to the order (its first message or anyone's items) with yours, quantity first: "2x 3 strips spicy". For someone else: "1x ranch sauce (hussein)"
> 3. Different options, different lines: "1x 5 strips" and "1x 5 strips spicy"
>
> 🔒 closes it, 👍 on the split means paid.

"@Qcrumb tips" posts a short list of habits that keep the receipt matching the order.

Any private message gets the same 3 rules; [docs/how-to-order.md](docs/how-to-order.md),
to share with the group, has them with a reference for whoever runs an order. They ask
people to start an order by mentioning the bot, and to reply to it with just their items,
which keeps every item with its order.

The bot moves the group towards that without anyone reading a guide. The group's old ways
(a list starting with `Order baraka:` without a mention, the whole list copied and
reposted, `hussein(spicy)`, `5 strips` without an `x`) still work, so nobody's order is
lost, but nothing advertises them. The bot's running list shows
items written by the rules. When someone's list made the bot guess, it sends them one
private tip, once per kind.

| You say | Bot |
|---|---|
| a list with a header and lines: `Costa Order Cuttoff 9:20:`, `Order lamada:`, `Ordering abo youness in 10 mins (1 pm)`, or just `Gad` | 👍: opens the order (you're the initiator) |
| a header alone: `Order sultan ayoub cutoff 2:30` | 👍: opens an empty order |
| `@yourbot order from Lamada, close in 30 min` | 👍 (another way to open; time optional) |
| your own items: `2x 3 strips spicy`, `1x ranch sauce for hussein` | 👍, and the running list is updated (a new one after 15 minutes, when WhatsApp no longer allows edits) |
| `list` | posts the running list again |
| the whole list reposted and edited | 👍, or 👀 if it kept someone else's line your list left out |
| `add 1 pepsi for me`, `remove my fries`, `2 batates for omar` | 👍 |
| `Cutoff 2:10`, `cutoff 2pm` | 👍: moves the cutoff |
| `🔒`, `Ha order now`, `ordered`, `close it, I'm ordering` (person who opened it) | posts the numbered combined list |
| a photo of the receipt (anyone in the order) | posts the split, priced from the receipt |
| or typed: `1 is 85, 2 is 15`, then `total 612 delivery 25` (opener) | 👍, then the split |
| 👍 on the split message | marks you paid (remove it to undo) |
| `@yourbot I'm marven` | 👍: links you to the name "marven" in lists |
| reply `?` to a message the bot reacted 🤔 to | one line explaining why |

Item lines start with a quantity (`2x`, `2*`), a bullet, or end with names in brackets:
`1/3 chicken breast (yasser)`. Cutoffs are soft, as people use them: lists sent after the
cutoff still count, and the order closes when the person who opened it says so, or by
itself 30 minutes after the cutoff (30 minutes after opening when no time was given). After
closing, the person who opened it can still post the final list until prices are in, and
others can fix their lines for 10 minutes; the posted summary is updated. A receipt that
clearly comes from another restaurant is ignored.

If several orders are open and the bot can't tell which one you mean, it lists them,
numbered, and asks you; reply to that message with the number. (Replying to an order's
first message also works.)

The bot learns: each receipt teaches the official item names and how your group writes
them ("cappuccino M" = Cappuccino, Medio, Full Cream Milk). Known lines are then read
without Gemini, so it gets faster and uses fewer free-tier calls over time. Items the
restaurant swapped (shown under "Not as ordered") are never learned. Plain chatter is
never sent to Gemini. Unpaid shares get two reminders a day, at a random time between 15:00 and
18:00 and another between 22:00 and 23:00 (Cairo). Each order gets its own reminder message: who still owes on it and how much, then who to
transfer the money to and their payment link if saved; a 👍 on it marks the reactor's
shares of that order paid. On WhatsApp the split and the reminder mention everyone who
still owes and can be matched to an account (others are listed by the name written in the
order); on Telegram they use @usernames. Any group member can also send the bot "remind"
privately: it posts the reminders of every order people still owe on in that group right
away (at most once an hour per group; the scheduled ones still go out), and answers
privately. When a closed order still has no receipt (or typed prices) two hours after
closing, its initiator gets a private reminder to send it, repeated with the payment reminder
until it's priced. The bot loads a WhatsApp group's member list when it first works there
(and hourly after), so written names match people who never spoke (by full name, first name
or username). When someone writes one of their own names beside an item ("latte (aloush)"
from Abdallah Aloush), that name is remembered as theirs, unless it's another member's name
too. Orders are deleted 2 days after everyone has paid ([data retention](docs/data-retention.md)).

**Payment links.** When someone posts an InstaPay link (`https://ipn.eg/S/…`, or InstaPay's
own "Click the link to send money to …" text), the bot saves it as theirs (or as the
mentioned person's) and reacts 💳. It then shows the link on their splits and in reminders
when they are owed money. A new link replaces the old one, and "forget my link" deletes it
([data retention](docs/data-retention.md#payment-links)). A receipt photo with a link in its
caption does both: the receipt is read and the link saved. If the link is already someone
else's, that person ordered: they become the order's initiator, and everyone pays them.

**Instapay requests.** A message that starts with "Instapay" (or "انستا باي") asks the group to
pay someone, without Gemini. "Instapay 50 please" means pay the sender 50 EGP. "Instapay
@youssef_ouf" means pay the person mentioned. The bot reacts 👍, then posts a reminder with each
payment reminder (twice a day) once the request is 2 hours old, until the person being paid
reacts 👍 to the request or a reminder. The sender can close it the same way.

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
`-tags dev` and also has `/eval`. Remove it before deploying. After deploying,
`scripts/check-deploy.sh` runs the tests and checks the running bot: the deploy image, WhatsApp
connected, no errors since it started, and the model and OrderQ answering.

**Testing with real chats.** `cmd/replay` runs an exported WhatsApp chat (the
`[dd/mm/yyyy, hh:mm:ss] Name: text` format, photos as `![](Attachments/x.jpeg)`) through
the bot with the configured model and prints what it would have done:
`go run ./cmd/replay chat.md` (with the `.env` variables set). Keep real chats out of git
(`test/` is ignored). [docs/real-group-flow.md](docs/real-group-flow.md) is a by-hand run of
the real group's messages in the test group; [docs/test-flow.md](docs/test-flow.md) is the
longer one.

Layout: `api/` order logic (lists, merging, receipts, split, payments, jobs) ·
`bot/telegram`, `bot/whatsapp` chat platforms · `model/` the LLM (`llm/` prompts and schemas,
`gemini/`, `openai/` adapters) · `store/` SQLite ·
`logx/` log format · `cmd/eval` LLM check · `main.go` wiring.

Logs: [docs/logging.md](docs/logging.md) explains the levels, how to follow one message or
order, and which lines point to bugs. `LOG_LEVEL=debug` shows every message and reaction.

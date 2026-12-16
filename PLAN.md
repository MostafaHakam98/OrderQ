# Order Bot — Plan (draft v3)

A chat bot that collects a group food order, gives the initiator one combined list to
order from, and posts each person's share after the initiator gives the receipt totals.
There are no commands: the bot understands plain messages through an LLM.
Test on Telegram first, then port to WhatsApp. Keep it as small as possible.

Status legend: **Decided** = agreed with you · **Proposed** = needs your OK · **Open** = undecided

---

## 1. Decided

| Topic | Decision |
|---|---|
| Language | Go |
| First platform | Telegram, tested locally (long polling, no public URL needed). WhatsApp later via whatsmeow |
| LLM | Google Gemini free tier, model configurable (choice still open). Sender account names are never sent, only message text |
| Parsing | **Plain code first, LLM only for what it doesn't know.** List lines whose item phrase was seen earlier in the order, or learned from past receipts, are read without the LLM; only new lines go to it. The LLM only *extracts*; plain code does merging, ownership and the split. Goal: LLM calls shrink toward zero as aliases build up |
| Commands | **None.** No prefix; the bot works out intent from plain language |
| What reaches Gemini | Messages that mention or reply to the bot; unknown lines of a list; free text while an order is open or waiting for prices **only if it looks like an order** (a number, an order word like add/remove/zawed/shil, or a word from a known item); and one call per receipt photo. Plain chatter is never sent. Payment is a reaction (no LLM) |
| Start of an order | A list with a header (`Costa Order Cuttoff 9:20:`), no mention needed, or a message mentioning the bot ("@Qcrumb order from Lamada, 30 min"). The sender is the initiator |
| Auto-close | At the cutoff in the list header (or a time given when opening). Orders opened without a cutoff close after a **configured default** (`DEFAULT_CUTOFF_MINUTES`, default 30 min); nothing is learned. Empty orders are cancelled instead; orders with only the initiator's items are done at close: the list goes to the initiator privately, with no receipt and no split |
| Close / cancel / prices / total | Initiator only. Done **only when the LLM is confident and the sender is the initiator**; otherwise 🤔 and nothing happens |
| Several open orders per group | Allowed. A reply to the order's opening message routes to it; a restaurant header in a list (`Lamada order:`) routes too; otherwise the bot asks which order (see P1) |
| Order input | Both reposted full lists and free-text orders from each person |
| Reposted lists | Merged into the bot's state, never silently dropped |
| Edits to someone else's line | Accepted; the owner is notified (see P4) |
| Unnamed line (`2x sauce gebna`) | Belongs to whoever added it (the poster of the list that first had it) |
| Line with several names | `(amged 3, islam 1)` = explicit counts; `(amged, islam)` = split equally |
| Name ↔ account | Matched against members' usernames / display names (see P5); explicit "I'm X" links stored per group, **never expire** |
| Receipt | **Photo from anyone in the order** (Gemini reads it and matches it to the order lines). The order list stays the truth for who ordered what; the receipt gives prices and fees. Code checks every unit is matched exactly once, otherwise 🤔 and nothing changes. Typed prices/total stay as a fallback |
| Fees | Service fee, tax and discounts proportional to what each person ordered; delivery and rider tip split equally |
| Currency | EGP, no rounding (see P6) |
| Payments | A person marks themselves paid by reacting with **👍** on the split message; removing that reaction marks them unpaid again. Other reactions are ignored. Paying for someone else is not supported in v1. No LLM involved |
| Reminders | Once a day, at a **random time between 10:00 and 22:00 Cairo time** (a new random time each day), starting the day after the order: one group message per order with unpaid shares, mentioning who still owes on it and naming who to transfer to (with their payment link) |
| Receipt reminder | A closed order with no receipt or prices **2 hours after closing**: a private message to its initiator, repeated with the payment reminder (at most every 12 h) until it's priced |
| Close summary | Posted **in the group** (no DM for now) |
| Bot language | English (understands Arabic / Franco-Arabic input) |
| Bot noise | React instead of sending messages wherever possible |
| LLM error / quota exhausted | Retry up to `MODEL_RETRIES` times (default 3, i.e. 4 attempts, after ~2 s, ~5 s, then ~10 s) when Gemini is busy/unavailable (503, 429, 5xx, dropped connection); "typing…" stays on meanwhile. If it still fails: react 🤔 and the sender resends later. Nothing is queued |
| Retention | Order data deleted 2 days after the order is settled (everyone paid, cancelled, or done with only the initiator in it). Orders never split are deleted 1 week after opening. Orders where someone still owes stay (and get reminders) until everyone has paid. See [docs/data-retention.md](docs/data-retention.md) |
| Stored permanently | Restaurant names, official item names and aliases (learned only from receipt lines matched as the same item, never from substitutions), name↔account links |
| Substitutions | When the receipt has a different item than ordered (flat white → cappuccino), it is matched by elimination for pricing, shown under "Not as ordered" on the split, and never learned |

---

## 2. Reactions instead of messages

Telegram bots can only use Telegram's fixed reaction set (no ✅), and a group admin
must allow reactions in the group. The set below exists on both Telegram and WhatsApp.

**Telegram setup needed:** the bot must be a group **admin** (that is the only way it
receives reaction updates, which payments rely on), and privacy mode must be off so it
can read messages while an order is open.

| Reaction | Meaning |
|---|---|
| 👍 | Understood and applied (order opened, items added, price saved, paid) |
| 🤔 | Not understood, not allowed, unsure, or LLM unavailable: nothing was changed |
| 👀 | Applied, but something needs attention (e.g. a line kept that the poster tried to drop) |

**Messages the bot sends:**
1. At close: the combined, numbered list, in the group.
2. After the total is given: the split, in the group. People react on it to mark
   themselves paid. It isn't edited after a payment: the reminders list who still owes.
3. Once a day, at a random time between 10:00 and 22:00, from the day after the order: one
   reminder for each group with unpaid shares (one message per order: its debtors, then who to transfer to).

---

## 3. Approved rules (P1–P6)

- **P1 — Routing with several open orders.** When a message, a list or a receipt photo
  could belong to more than one order, the bot posts one message to the sender listing
  those orders, numbered, with each one's state (open / closes at / waiting for prices /
  waiting for payments). The sender replies to it with the number (or the restaurant
  name) and the original message is applied to that order, with no new LLM call; the
  question is edited to show the choice. Only the sender can answer (anyone, in test
  mode). Unanswered questions are forgotten after 2 hours.
- **P2 — Not understood.** 🤔 only. If the sender replies "?" to it, the bot answers with
  one line explaining why (only on request).
- **P3 — A repost drops a line.**
  - Dropped line belongs to the poster → removed (they deleted their own item), 👍.
  - Dropped line belongs to someone else → kept, 👀.
  - The owner or the initiator can still remove it in plain words ("remove the pepsi").
- **P4 — "Notify owner" without extra messages.** Edits by other people are listed once,
  inside the close summary ("sauce gebna 2→1, changed by Ali").
- **P5 — Written names ↔ accounts, by simple matching.**
  - A free-text order with no name ("add 1 pepsi for me") belongs to the sender's account.
  - A written name in a list (`(marven)`) is matched locally against the **username and
    display name** of group members the bot knows (case-insensitive, first name or
    username). No Gemini, no stored roster.
  - Telegram has no API to list all members, so the bot knows members from the messages
    and reactions it sees. On WhatsApp it loads the group's member list the first time it
    works there, then hourly.
  - A reaction on the split marks paid the line owner that matches the reacting account.
  - Rare fallback (Arabic-script display name, two members with the same first name):
    the person says "@Qcrumb I'm marven" once; that link is stored and never expires.
- **P6 — "No rounding" in practice.** EGP's smallest unit is the piaster (0.01), so
  amounts are shown with 2 decimals (e.g. `83.37 EGP`). Leftover piasters from the
  division go to the largest shares, so the amounts add up exactly to the receipt total.

---

## 4. Intents the LLM recognizes

| Intent | Example | Who | Bot output |
|---|---|---|---|
| open order | "@Qcrumb order from Lamada, close in 30 min" | anyone | 👍 |
| order items (full list) | `Lamada order:` + lines | anyone | 👍 / 👀 / 🤔 |
| order items (changes) | "add 1 pepsi for me", "remove my fries" | anyone | 👍 / 🤔 |
| none (chatter) | "who's coming tomorrow?" | — | nothing |
| close | "close it, I'm ordering" | initiator | summary message |
| cancel | "cancel the Lamada order" | initiator | 👍 |
| rename / merge lines | "1 and 3 are the same" | initiator | 👍 |
| set prices | "1 is 85, 2 is 15, sauces 10 each" | initiator | 👍 |
| set total | "total 612, delivery 25" | initiator | split message |
| identity | "@Qcrumb I'm marven" | anyone | 👍 |

Paying is **not** an intent: it is the paid-emoji reaction on the split message, handled
in code without the LLM.

---

## 5. Flow

```
"@Qcrumb order from Lamada, 30 min"  ─▶ 👍   (order open; group messages now go to the LLM)
  lists / free text                    ─▶ merged, 👍 / 👀 / 🤔 per message
  chatter                              ─▶ ignored
"close it" (initiator) or timer        ─▶ group message:
     Lamada: 9 lines, 7 people
     1. 4× crispy zinger tortella (amged 2, islam 2)
     2. 1× sauce gebna (Ali)
     ...
     Edits: sauce gebna 2→1 (by Ali)
initiator orders from the restaurant, then in the group:
  "1 is 85, 2 is 15 …"                 ─▶ 👍
  "total 612 delivery 25"              ─▶ split message
paid-emoji reaction on the split       ─▶ marked paid (removing it undoes)
daily, random 10:00–22:00              ─▶ reminder while anyone owes
2 days after everyone paid             ─▶ order data deleted
```

---

## 6. LLM contract

One Gemini call per message that reaches the bot, JSON output enforced by a schema.

**Input**
- The message text (the sender's account name is withheld), and whether it is a reply to
  an order's opening message.
- Whether the sender is the initiator of each open order (yes/no only).
- Open orders in the group: restaurant name and current numbered lines (item + qty;
  owners shown only as names written in lists, never account names).
- Known item names and aliases for those restaurants.

**Output (sketch)**
```json
{
  "intent": "open_order|order_list|order_changes|none|close|cancel|rename|merge|set_prices|set_total|identity",
  "confident": true,
  "order_ref": "Lamada",
  "restaurant": "Lamada", "close_in_minutes": 30,
  "lines":  [{"item": "crispy zinger tortella", "qty": 4, "names": [{"name": "amged", "qty": null}, {"name": "islam", "qty": null}]}],
  "ops":    [{"op": "add|remove|set_qty", "item": "pepsi", "qty": 1, "names": []}],
  "prices": [{"line": 1, "unit_price": "85.00"}],
  "total": "612.00", "delivery": "25.00",
  "identity": "marven"
}
```
Code then validates everything: the line numbers exist, the sender is allowed, the
quantities make sense. Anything invalid gets 🤔.

**Testing the LLM:** the core is tested with a fake LLM. Separately, a small eval script
runs real Gemini on saved examples (your three Lamada lists plus free-text samples) and
compares the output with expected JSON. Run it by hand when the prompt or model changes.

---

## 7. Split calculation

Money as integer piasters.

```
own_i     = Σ (qty_i × unit_price) over person i's share of each line
items_sum = Σ own_i
extras    = total − delivery − items_sum          (tax + service − discounts; may be negative)
owes_i    = own_i + extras × own_i / items_sum + delivery / n_people
```
Leftover piasters are handled as in P6, so the shares add up exactly to `total`.

---

## 8. Data

SQLite, single file, pure-Go driver (`modernc.org/sqlite`, no cgo).

**Permanent**
- `restaurants(id, name, norm_name UNIQUE)`
- `items(id, restaurant_id, name, norm_name, UNIQUE(restaurant_id, norm_name))`
- `aliases(restaurant_id, phrase_norm, item_id, PRIMARY KEY(restaurant_id, phrase_norm))`
- `name_links(chat_id, name_norm, account_id, confirmed, PRIMARY KEY(chat_id, name_norm))`

**Temporary**
- `orders(id, chat_id, created_at, data)`: the whole order (lines, prices, shares,
  payments) as one JSON value. Simpler than separate tables, and deleted as one row.

A job (every 15 s, in memory) deletes orders settled (all paid, cancelled, or only the initiator in it) for 2 days, and orders never split 7 days after opening. Orders someone still owes on are kept. Items and aliases are learned only when a total is
set, so only items from orders that actually happened are stored.

---

## 9. Code layout

One binary, one container. `api` depends on no other package here: `bot` and `model`
depend on it (they implement its `Chat` and `Model`), and `main.go` wires them together.

```
main.go          config (env vars), wires one bot + the api + the model
api/             order logic: lists, merging, receipts, split, payments, jobs.
                 Defines the interfaces it needs and knows no platform or model.
bot/             chat platforms, chosen by PLATFORM=telegram|whatsapp
  telegram/      Bot API over plain net/http (long polling)
  whatsapp/      whatsmeow linked device (pairing code; session in SQLite)
model/           the model chosen by MODEL_PROVIDER=gemini|openai
  llm/           what every model is asked (prompts, answer schemas) and retries
  gemini/        Gemini over plain net/http (JSON schema output)
  openai/        any OpenAI-compatible server (schema in the prompt, one repair)
store/           SQLite, embedded schema.sql
cmd/eval/        runs the model on saved samples
```
The api talks to the outside only through:
```go
type Chat interface {   // implemented by bot/telegram, bot/whatsapp
    SendText(ctx, chatID, text string) (msgID string, err error)
    EditText(ctx, chatID, msgID, text string) error
    React(ctx, chatID, msgID, emoji string) error
    Typing, FetchImage, MentionText, SendMentions
}                       // optional: Roster (a group's members; WhatsApp only)
type Model interface {  // implemented by model/gemini, model/openai
    Interpret(ctx, Context) (Interpretation, error)
    ReadReceipt(ctx, ReceiptContext, image []byte, mime string) (Receipt, error)
}
```
Platforms deliver messages and reactions by calling `api.Handler` (`HandleMessage`,
`HandleReaction`). An HTTP API between bot and api was considered and rejected: in one
process it would add a server and serialization for no benefit; the interface is where one
would go if the bot ever moved to its own service.

---

## 10. Milestones

1. **Split**: split math + leftover-piaster tests.
2. **Core**: order state, merge rules (P3), ownership, intents, with a fake LLM and a fake `Messenger`.
3. **Store**: SQLite schema, retention job.
4. **LLM**: Gemini client, prompt, JSON schema, and the eval on the Lamada samples.
5. **Telegram adapter**: long polling, sending/receiving reactions, edit, mentions. Bot is group admin, privacy mode off.
6. **Payments**: paid-emoji reactions, daily random-time reminder.
7. **Learning**: items, aliases, name links.
8. **WhatsApp adapter** (whatsmeow). Done; select with `PLATFORM=whatsapp`.

---

## 11. Open questions

- **O1 — Gemini model.** Flash vs Flash-Lite. Check the limits shown in your AI Studio
  project; while an order is open, every group message uses one request.

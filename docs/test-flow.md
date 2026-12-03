# Test flow: one person playing a whole group

Replays the real Lamada order with six people (islam, david, omar, yasmina, marven,
amged) from a single Telegram account.

## Setup

1. In `.env`, add `DEV_IMPERSONATE=1`, then restart: `docker compose up -d`.
   The log shows a warning that test mode is on.
2. Clear old test orders: for any order still open, **reply** to its opening message with `cancel it`.

`as <name>: <message>` makes the bot treat the message as if `<name>` sent it.
`as <name>: paid` acts like that person's 👍 on the split. Multi-line messages: press
Shift+Enter for a new line (Ctrl+Enter on some phones), or paste the whole block.

Send each step as **one message** and wait for the bot's reaction before the next.
Replies can take a few seconds (the bot shows "typing…").

## Steps

**1. Islam opens the order** → 👍

```
as islam: @abdallah_order_bot order from Lamada
```

**2. Islam posts the first list** → 👍

```
as islam: Lamada order:
- 4x crispy zinger tortella(amged, islam)
- 2x sauce gebna
- 1x crispy tortella not spicy (yasmina)
- 1x crispy zinger fino xl (marven)
- 1x paneh xl fini (marven)
- double lambirger (david)
```

**3. David reposts it: changes sauce gebna 2 → 1 (Islam's line) and adds his own two lines** → 👍

```
as david: Lamada order:
- 4x crispy zinger tortella(amged, islam)
- 1x sauce gebna
- 1x crispy tortella not spicy (yasmina)
- 1x crispy zinger fino xl (marven)
- 1x paneh xl fini (marven)
- 1x double lambirger (david)
- 1x shish tawook tortella
- 2x sweet chilli sauce
```

**4. Omar reposts and adds his line** → 👍

```
as omar: Lamada order:
- 4x crispy zinger tortella(amged, islam)
- 1x sauce gebna
- 1x crispy tortella not spicy (yasmina)
- 1x crispy zinger fino xl (marven)
- 1x paneh xl fini (marven)
- 1x double lambirger (david)
- 1x shish tawook tortella
- 2x sweet chilli sauce
- 1x el akil pane (Omar)
```

**5. Yasmina adds something in free text** → 👍

```
as yasmina: add 1 pepsi for me
```

**6. David tries to close it** → 🤔 (only Islam opened it). Reply `?` to that message to see why.

```
as david: close it
```

**7. Islam closes it** → the bot posts the combined list:

```
as islam: khalas, I'm ordering now
```

Expected:

```
Lamada order closed (6 people)
1. 4x crispy zinger tortella (amged, islam)
2. 1x sauce gebna (islam)
3. 1x crispy tortella not spicy (yasmina)
4. 1x crispy zinger fino xl (marven)
5. 1x paneh xl fini (marven)
6. 1x double lambirger (david)
7. 1x shish tawook tortella (david)
8. 2x sweet chilli sauce (david)
9. 1x el akil pane (Omar)
10. 1x pepsi (yasmina)

Changed by someone else:
- sauce gebna 2→1 (by david)
```

**8. Islam sends the prices** → 👍

```
as islam: 1 is 85, 2 is 15, 3 is 80, 4 is 120, 5 is 110, 6 is 150, 7 is 90, 8 is 10, 9 is 100, 10 is 20
```

**9. Islam sends the receipt total** → the bot posts the split:

```
as islam: total 1150 delivery 25
```

Expected:

```
Lamada split: total 1150.00 EGP (delivery/tip 25.00, split equally)
React 👍 on this message after you pay.

• amged: 187.18
• islam: 203.32
• yasmina: 111.82
• marven: 251.78
• david: 284.08
• Omar: 111.82
```

(Items add up to 1045; the other 80 EGP of tax/service is split in proportion to what
each person ordered, and the 25 EGP delivery equally between the 6 people.)

**10. Payments** → the split message updates in place (✓ … (paid))

```
as marven: paid
```
```
as amged: paid
```
```
as amged: unpaid
```

After these, only marven shows ✓.

**11. Payment reminder** → the bot posts the reminder now, instead of at its random daily
time

```
remind
```
```
Payment reminder
Lamada (3 Dec): amged 187.18, islam 203.32, yasmina 111.82, david 284.08, Omar 111.82
React 👍 on the split message after you pay.
```

marven isn't listed because they paid. People the bot has seen in the chat are shown as
`@username`. This only covers this chat and doesn't move the daily reminder. With
everyone paid, it answers "Nobody owes anything here". Only works with
`DEV_IMPERSONATE=1`.

**12. Instapay request** → the bot reacts 👍 to it. Send this as yourself (no `as …:`),
because only the sender or the person being paid can close it, and reactions can't be
impersonated.

```
Instapay 50 please 🍩
```

Reminders come every 3 hours between 10:00 and 22:00. To see one now:

```
remind
```
```
Instapay reminder: 50.00 EGP to @you (asked 3 Dec).
@you, react 👍 here once everyone has paid.
```

React 👍 on that reminder (or on your Instapay message): the request is closed, and
`remind` no longer shows it.

## More

For list headers, receipt photos and learning, see [test-flow-learning.md](test-flow-learning.md). For per-person options and an Arabic receipt, see [test-flow-baraka.md](test-flow-baraka.md).

## Done

Turn test mode off before using the bot in a real group: remove `DEV_IMPERSONATE=1` from
`.env` and run `docker compose up -d`.

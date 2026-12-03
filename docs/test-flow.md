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

## Costa: header opens the order, receipt photo prices it

Uses your Costa lists and the receipt screenshot. No "@bot" needed: the header opens the
order, and its cutoff closes it.

**1. Hakam posts the first list** → 👍. The order opens with Hakam as initiator, closing at 9:20 (or 21:20, whichever comes next).

```
as hakam: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
```

**2. Yasmina reposts with her two lines** → 👍 (only her 2 new lines go to Gemini; check `docker compose logs`)

```
as yasmina: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
```

**3. Menna adds hers** → 👍

```
as menna: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
- 1x flat white coconut milk (menna)
```

**4. Heba joins the first line (2x → 3x) and adds Peter and Nada** → 👍

```
as heba: Costa Order Cuttoff 9:20:
- 3x cappuccino massimo skimmed. (Hakam, Ouf,heba)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
- 1x flat white coconut milk (menna)
- 1xcorto(peter)
- 1x cappuccino M (almond milk) (nada)
```

**5. Chatter is ignored** (no reaction, no Gemini call):

```
as jumana: good morning everyone
```

**6. Hakam closes it** (or wait for the cutoff) → the numbered list, 7 lines, 9 people:

```
as hakam: khalas, ordering now
```

**7. Yasmina sends the receipt**: attach the receipt screenshot as a photo with this caption → 👍 and the split:

```
as yasmina: receipt
```

Expected:

```
Costa split: total 1131.98 EGP (delivery/tip 35.99, split equally)
React 👍 on this message after you pay.

• Hakam: 122.74
• Ouf: 122.73
• heba: 122.73
• jumana: 112.45
• yasmina: 263.59
• menna: 155.64
• peter: 76.46
• nada: 155.64

Not as ordered:
- flat white coconut milk (menna) was charged as Cappuccino (Medio, Coconut Milk, Regular)
```

**8. Next time it's learned**: post this; it opens a new Costa order with **no Gemini call**
(the logs show no `interpreted` line), and the closing list uses the official names:

```
as ouf: Costa order cutoff 9:15
- 1x cappuccino M (ouf)
- 2x corto (peter, nada)
- 1x pan swiss labnah zaatar (jumana)
```

## Done

Turn test mode off before using the bot in a real group: remove `DEV_IMPERSONATE=1` from
`.env` and run `docker compose up -d`.

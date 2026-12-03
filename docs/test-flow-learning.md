# Test flow: list headers, receipts and learning

Tests the new flow from one Telegram account, using your real Costa lists and receipt:
lists open orders by their header, reposts and chatter don't cost Gemini calls, the
receipt photo prices the order and teaches item names, the next order is read without
Gemini, and an order without a cutoff closes after the default time.

## Setup

1. In `.env`:
   - `DEV_IMPERSONATE=1` (play several people with `as <name>: ...`)
   - `DEFAULT_CUTOFF_MINUTES=2`, so you don't wait 30 minutes in part B. **Remove it after testing.**
2. Start fresh, so earlier tests don't interfere (this deletes all bot data, including
   anything learned):
   ```sh
   docker compose down -v && docker compose up -d --build
   ```
3. Keep the logs open in a second terminal: `docker compose logs -f`.
   Each Gemini call logs a line with `interpreted` (or `receipt`); no such line = no Gemini call.
4. Save your Costa receipt screenshot where your phone or desktop can send it as a photo.

Send each step as one message (Shift+Enter for new lines) and wait for the bot's reaction.

---

## Part A: Costa with a cutoff and a receipt

**A1. Hakam posts the first list.** No @mention: the header opens the order with Hakam
as initiator, closing at the next 9:20 (morning or evening).

```
as hakam: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
```

Expect: 👍 · logs: 1 `interpreted` (2 new lines sent).

**A2. Yasmina reposts with two new lines.**

```
as yasmina: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
```

Expect: 👍 · logs: 1 `interpreted`. Only her 2 new lines went to Gemini.

**A3. Menna adds hers.**

```
as menna: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
- 1x flat white coconut milk (menna)
```

Expect: 👍 · 1 `interpreted` (1 line).

**A4. Heba joins the first line (2x → 3x) and adds Peter and Nada.**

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

Expect: 👍 · 1 `interpreted` (only corto and the almond cappuccino). The first line becomes
3x for three people. It does not stay as a separate 2x line.

**A5. Chatter is ignored.**

```
as jumana: good morning everyone
```

Expect: no reaction, no `interpreted` line.

**A6. Hakam closes it.**

```
as hakam: khalas, ordering now
```

Expect: a message like this (item wording may differ slightly):

```
Costa order closed (8 people)
1. 3x cappuccino massimo skimmed (Hakam, Ouf, heba)
2. 1x cappuccino M (jumana)
3. 1x cappuccino massimo (coconut milk) (yasmina)
4. 1x pan swiss labnah zaatar (yasmina)
5. 1x flat white coconut milk (menna)
6. 1x corto (peter)
7. 1x cappuccino M (almond milk) (nada)
```

**A7. Yasmina sends the receipt.** Send the receipt screenshot **as a photo** with this caption:

```
as yasmina: receipt
```

Expect: 👍 on the photo, a `receipt` log line, and:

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

**A8. Two people pay.**

```
as menna: paid
```
```
as yasmina: paid
```

Expect: the split message updates with ✓ next to menna and yasmina.

---

## Part B: the next order is learned; no cutoff → default

**B1. Ouf opens a new Costa order, with no cutoff in the header.**

```
as ouf: Costa order:
- 1x cappuccino M (ouf)
- 2x corto (peter, nada)
- 1x pan swiss labnah zaatar (jumana)
```

Expect: 👍 and **no** `interpreted` line. All three phrases were learned from the receipt.

**B2. Nada adds something new in free text.**

```
as nada: add 1 water for me
```

Expect: 👍 · 1 `interpreted` (new item, free text).

**B3. Wait for the default cutoff** (2 minutes with `DEFAULT_CUTOFF_MINUTES=2`). Don't close it yourself.

Expect: the bot posts the list by itself, **with the official names**:

```
Costa order closed (4 people)
1. 1x Cappuccino (Medio, Full Cream Milk, Regular) (ouf)
2. 2x Classic Corto (Full Cream Milk, Regular) (peter, nada)
3. 1x Pan Swiss Labnah Zaatar & Olives (jumana)
4. 1x water (nada)
```

---

## Part C: a receipt that doesn't match

**C1. Send the same Costa receipt photo again** (it belongs to the first order, not this one), with:

```
as ouf: receipt
```

Expect: 🤔. Then reply to that photo with:

```
?
```

Expect: one line saying the receipt doesn't match the order (for example "1x Cappuccino
(Massimo, Skimmed Milk, Regular) on the receipt isn't in the order"). Nothing was priced
or learned.

**C2. Type the prices instead** (Ouf opened this order, so Ouf sends them):

```
as ouf: 1 is 105, 2 is 70, 3 is 95, 4 is 15
```
```
as ouf: total 380 delivery 20
```

Expect: 👍 on both, then:

```
Costa split: total 380.00 EGP (delivery/tip 20.00, split equally)
React 👍 on this message after you pay.

• ouf: 111.48
• peter: 75.98
• nada: 91.20
• jumana: 101.34
```

---

## After testing

Remove `DEFAULT_CUTOFF_MINUTES=2` (back to 30) and `DEV_IMPERSONATE=1` from `.env`, then
`docker compose up -d`. To also forget the test data and learned names: `docker compose down -v`
before starting.

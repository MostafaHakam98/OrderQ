# Test flow: Baraka (per-person options, Arabic receipt)

Tests an order where people add options to their own names (`Hakam spicy`), with
"Order" first in the header, priced from an Arabic receipt photo, and then learned
so the next Baraka order needs no Gemini call.

The order message below was corrected to match the receipt (see part C for the
original, which differs from the receipt).

## Setup

1. `.env` has `DEV_IMPERSONATE=1`. Restart if you changed it: `docker compose up -d`.
2. Keep the logs open: `docker compose logs -f`. Each Gemini call logs `interpreted`
   (or `receipt`); no such line means no Gemini call.
3. Have the Baraka receipt photo ready to send from Telegram.

If an earlier test left a Baraka order open, cancel it first: reply `cancel it` to its first message.

---

## Part A: order, close, receipt, pay

**A1. Hakam posts the order.** The `Order Baraka:` header opens it, with Hakam as initiator.

```
as hakam: Order Baraka:
5× 3 strips (Hakam spicy, Yasser, Aloush spicy, Aloush spicy, Yasser spicy)
4× 5 strips (Aloush, Hakam spicy, Yasser spicy, Aloush spicy)
2× ranch sauce (Hakam, Aloush)
2× wagbet Baraka (Yasser, Hakam spicy)
1× wagbet Baraka spicy dark meat (Aloush)
2× sweet chili sauce (Yasser, Hakam)
1× fattah barbecue spicy (Hakam)
1× BBQ sauce (Aloush)
1× wagbet Baraka 3adi white meat (Yasser)
2× 3eish (Hakam, Yasser)
```

Expect: 👍 · logs: 1 `interpreted`.

**A2. Chatter is ignored.**

```
as yasser: el akl gay emta?
```

Expect: no reaction, no `interpreted` line.

**A3. Hakam closes it.**

```
as hakam: khalas ordering
```

Expect: the bot split each per-person option into its own line, one unit per name:

```
Baraka order closed (3 people)
1. 1x 3 strips (Yasser)
2. 4x 3 strips spicy (Hakam, Aloush 2, Yasser)
3. 1x 5 strips (Aloush)
4. 3x 5 strips spicy (Hakam, Yasser, Aloush)
5. 2x ranch sauce (Hakam, Aloush)
6. 1x wagbet Baraka (Yasser)
7. 1x wagbet Baraka spicy (Hakam)
8. 1x wagbet Baraka spicy dark meat (Aloush)
9. 2x sweet chili sauce (Yasser, Hakam)
10. 1x fattah barbecue spicy (Hakam)
11. 1x BBQ sauce (Aloush)
12. 1x wagbet Baraka 3adi white meat (Yasser)
13. 2x 3eish (Hakam, Yasser)
```

**A4. Aloush sends the receipt.** Send the Baraka receipt **as a photo** with this caption:

```
as aloush: receipt
```

Expect: 👍 on the photo, a `receipt` log line, and:

```
Baraka split: total 2981.00 EGP (delivery/tip 31.00, split equally)
React 👍 on this message after you pay.

• Yasser: 1080.34
• Hakam: 850.33
• Aloush: 1050.33
```

How it adds up: items 2950 (Hakam 840, Yasser 1070, Aloush 1040), plus the 31 delivery
split equally (10.33 each), plus the leftover piaster to the largest share. No
"Not as ordered" section: every item matched what was ordered.

**A5. Payments.**

```
as yasser: paid
```
```
as hakam: paid
```

Expect: the split message updates with ✓ next to Yasser and Hakam; Aloush still owes.

---

## Part B: the next Baraka order is learned

**B1. Yasser posts a smaller Baraka order.**

```
as yasser: Order Baraka:
3× 3 strips (Yasser spicy, Hakam, Aloush spicy)
2× ranch sauce (Hakam, Yasser)
2× 3eish (Hakam, Yasser)
```

Expect: 👍 and **no** `interpreted` line. Every phrase was learned from the receipt.

**B2. Yasser closes it.**

```
as yasser: khalas
```

Expect the restaurant's own (Arabic) names, which you can match directly when ordering:

```
Baraka order closed (3 people)
1. 1x وجبه استربس 3 قطع عادي (Hakam)
2. 2x وجبه استربس 3قطع حار (Yasser, Aloush)
3. 2x Ranch sauce (Hakam, Yasser)
4. 2x 1 عيش كيزر (Hakam, Yasser)
```

(The exact Arabic spelling is whatever Gemini read from the receipt.)

To finish it, type the prices (`as yasser: 1 is 155, 2 is 155, 3 is 30, 4 is 5`, then
`as yasser: total 566 delivery 31`), or cancel it: `as yasser: cancel it`.

---

## Part C (optional): the original message, which differs from the receipt

Your first message had **2 regular + 3 spicy** 3-strip meals (the receipt has 1 + 4), and
**2 plain** wagbet Baraka (the receipt has one regular and one spicy). To see how the bot
handles that, run this **before part B** (or after wiping data with `docker compose down -v`),
in place of A1's message:

```
as hakam: Order Baraka:
5× 3 strips (Hakam spicy, Yasser, Aloush, Aloush spicy, Yasser spicy)
4× 5 strips (Aloush, Hakam spicy, Yasser spicy, Aloush spicy)
2× ranch sauce (Hakam, Aloush)
2× wagbet Baraka (Yasser, Hakam)
1× wagbet Baraka spicy dark meat (Aloush)
2× sweet chili sauce (Yasser, Hakam)
1× fattah barbecue spicy (Hakam)
1× BBQ sauce (Aloush)
1× wagbet Baraka 3adi white meat (Yasser)
2× 3eish (Hakam, Yasser)
```

Then close it and send the receipt as in A3–A4. Expect the same amounts (the swapped items
cost the same), plus:

```
Not as ordered:
- 3 strips (Yasser, Aloush) was charged as وجبه استربس 3 قطع عادي + وجبه استربس 3قطع حار
- wagbet Baraka (Yasser, Hakam) was charged as وجبه البركه (نصف فرخة) + وجبه البركه (نصف فرخة حار)
```

Those two lines are not learned; everything else is.

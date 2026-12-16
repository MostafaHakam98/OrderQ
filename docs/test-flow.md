# Test flow: a whole day in one chaotic group

One account plays a busy group for a day. Three orders (Costa, Lamada, Baraka) run at the
same time, with lists reposted over each other, chatter, an order opened the wrong way,
receipt photos that could belong to two orders, payments, an Instapay request, InstaPay
payment links, and a second round where the bot already knows the menu. It covers everything the separate
flows used to cover.

`as <name>: <message>` makes the bot treat the message as if `<name>` sent it.
`as <name>: paid` / `unpaid` acts like that person's 👍 on the most recent split.
Reactions can't be impersonated, so anything that needs a real 👍 is sent **as yourself**.

## Setup

1. In `.env`:
   - `BUILD_TARGET=test` (the testing commands are only in the test image)
   - `DEV_IMPERSONATE=1`
   - `DEFAULT_CUTOFF_MINUTES=60`, so the orders without a cutoff stay open while you play.
     Put it back afterwards. **Check this one**: with a short default (like 2), orders
     close by themselves mid-flow, and later steps fail. The bot's start-up log line
     shows the value in use (`default_cutoff=1h0m0s`).
2. Start with an empty bot but keep the WhatsApp login (this deletes orders and everything
   learned; the volume is `order-bot_data` if the project folder is `order-bot`):
   ```sh
   docker compose stop
   docker run --rm -v order-bot_data:/data alpine:3 rm -f /data/orderbot.db /data/orderbot.db-shm /data/orderbot.db-wal
   docker compose up -d --build
   ```
3. Keep the logs open in a second terminal: `docker compose logs -f`. Every Gemini call
   logs `interpreted` (or `receipt` for a photo). No such line means no Gemini call.
4. Have the two receipt photos ready to send ([below](#receipt-photos)).

Send each step as **one message** (Shift+Enter for new lines, or paste the block) and
wait for the bot's reaction before the next. `@bot` means: type `@` and pick the bot from
the list, so it's a real mention.

**Replying** matters in this flow. With three orders open, "close it" could mean any of
them, so the steps that must land on one order are sent as a **reply** to that order's
first message (swipe right on it in WhatsApp). The bot also asks "which order?" by itself
when it can't tell: reply to its question with the number next to the right order.

## Receipt photos

Long-press (or right-click) an image to copy it, then paste it into the chat as a photo
with the caption the step gives.

**Costa** (app summary; used in step 17, and again on purpose in step 31):

![Costa receipt](images/costa-receipt.png)

**Baraka** (printed Arabic receipt; used in step 24):

![Baraka receipt](images/baraka-receipt.png)

---

## Act 1: morning, three orders at once

**1. Hakam starts Costa from a list, with a cutoff.** No mention: the header opens the
order. Replace `9:20` with a time **about an hour from now** (a time that passed less than
30 minutes ago counts as already passed, and the order would close at once).

```
as hakam: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
```

Expect: 👍 · 1 `interpreted` (the 2 new lines).

**2. Yasmina reposts with two new lines.**

```
as yasmina: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
```

Expect: 👍 · 1 `interpreted`. Only her 2 new lines went to Gemini.

**3. Chatter.**

```
as jumana: good morning everyone
```

Expect: nothing at all: no reaction, no `interpreted`.

**4. Islam tries to start Lamada without mentioning the bot**, in words, not as a header
(`order from lamada` alone would open it).

```
as islam: yalla nottlob from lamada in an hour?
```

Expect: nothing (it reads as an invitation to people, not to the bot), and no order opens.

**5. Islam does it properly.**

```
as islam: @bot order from Lamada in an hour
```

Expect: 👍. Lamada is open and closes in an hour.

**6. Menna adds to Costa.**

```
as menna: Costa Order Cuttoff 9:20:
- 2x cappuccino massimo skimmed. (Hakam, Ouf)
- 1x cappuccino M (jumana)
- 1x cappuccino massimo (coconut milk) (yasmina)
- 1x pan swiss labnah zaatar (yasmina)
- 1x flat white coconut milk (menna)
```

Expect: 👍 · 1 `interpreted` (1 line).

**7. Islam posts the Lamada list.**

```
as islam: Lamada order:
- 4x crispy zinger tortella(amged, islam)
- 2x sauce gebna
- 1x crispy tortella not spicy (yasmina)
- 1x crispy zinger fino xl (marven)
- 1x paneh xl fini (marven)
- double lambirger (david)
```

Expect: 👍.

**8. You ask the group for Instapay money** (as yourself, no `as …:`).

```
Instapay 50 please 🍩
```

Expect: 👍 and no `interpreted` line. It stays open until you 👍 a reminder for it
(step 36).

**8a. You share your InstaPay link** (as yourself). In the InstaPay app, use "Share" on
your payment link and paste the text it makes. It looks like this:

```
https://ipn.eg/S/mennawaleedd/instapay/6InSj0

Click the link to send money to
mennawaleedd@instapay
Powered by InstaPay
```

Expect: 💳 and no `interpreted` line. The log says `payment link saved … for_sender=true`.
The `mennawaleedd@instapay` address is not a mention, and is not saved. Only the link is.

**9. Heba joins Costa's first line (2x → 3x) and adds Peter and Nada.**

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

Expect: 👍 · 1 `interpreted` (corto and the almond cappuccino). The first line becomes 3x
for three people, not a separate 2x line.

**10. David reposts Lamada: sauce gebna 2 → 1 (Islam's line), plus his own two lines.**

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

Expect: 👍.

**11. Hakam starts Baraka too, with per-person options.** `Order Baraka:` opens it. Hakam
now runs two orders.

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

Expect: 👍 · 1 `interpreted`.

> **Variant (substitutions):** this list was corrected to match the receipt. The original
> had `(Hakam spicy, Yasser, Aloush, Aloush spicy, Yasser spicy)` on the first line and
> `(Yasser, Hakam)` on wagbet Baraka. Send that instead to see the bot handle swapped items:
> the amounts in step 24 stay the same, plus a "Not as ordered" section naming those two
> lines, which are then not learned.

**12. More chatter, while three orders are open.**

```
as yasser: el akl gay emta?
```

Expect: nothing.

**13. Omar reposts Lamada and adds his line.**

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

Expect: 👍.

**14. Yasmina adds a drink in free text.** She's in both Costa and Lamada, so send this as
a **reply to step 5** (Islam's `@bot order from Lamada`).

```
as yasmina: add 1 pepsi for me
```

Expect: 👍. It went to Lamada.

**15. David tries to close Lamada.** Reply to step 5 again.

```
as david: close it
```

Expect: 🤔. Reply `?`: *Only islam, who started the Lamada order, can do that.*

## Act 2: closing, receipts, money

**16. Hakam closes Costa.** He runs Costa and Baraka, so send this as a **reply to step 1**.

```
as hakam: khalas, ordering now
```

Expect (item wording may differ slightly):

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

**16a. Hakam posts his payment link, wrapped in chatter.** It doesn't start with
"Instapay", so it is not an Instapay request. Only the link is saved.

```
as hakam: Gentle reminder ya shabab 🙏🏻

Instapay me tuesday's donuts 🍩

https://ipn.eg/S/youssef.ouf99/instapay/7kwau3
```

Expect: 💳, no `interpreted` line, and no `instapay request opened` line.

**17. Yasmina sends the Costa receipt.** Paste the [Costa photo](#receipt-photos) with
this caption:

```
as yasmina: receipt
```

Yasmina is in Costa and Lamada, so the bot asks:

```
yasmina, which order is this for?
1. Costa (hakam): closed, waiting for prices
2. Lamada (islam): open, closes <step 5 + 1 hour>
Reply to this message with the number.
```

Reply `1`. Expect: a `receipt` log line, 👍 on the photo, and:

```
Costa split: total 1131.98 EGP (delivery/tip 35.99, split equally)
Pay hakam here: https://ipn.eg/S/youssef.ouf99/instapay/7kwau3
React 👍 on this message after you pay.

✓ Hakam: 122.74 (paid)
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

Hakam is already ✓: he started the order and paid the restaurant. The `Pay hakam here`
line is his link from step 16a.

**18. Menna pays** (yasmina doesn't, on purpose).

```
as menna: paid
```

Expect: the split message is not edited; menna is left out of the next reminder.

**19. Islam closes Lamada.** Reply to step 5.

```
as islam: khalas, I'm ordering now
```

Expect:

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

**20. Islam types the prices.** Lamada is the only closed order, so no reply is needed.

```
as islam: 1 is 85, 2 is 15, 3 is 80, 4 is 120, 5 is 110, 6 is 150, 7 is 90, 8 is 10, 9 is 100, 10 is 20
```

Expect: 👍.

**21. Islam sends the total.**

```
as islam: total 1150 delivery 25
```

Expect:

```
Lamada split: total 1150.00 EGP (delivery/tip 25.00, split equally)
React 👍 on this message after you pay.

• amged: 187.18
✓ islam: 203.32 (paid)
• yasmina: 111.82
• marven: 251.78
• david: 284.08
• Omar: 111.82
```

(Items add up to 1045. The other 80 EGP of tax/service is split in proportion to what each
person ordered, and the 25 delivery equally between the 6.)

**21a. Islam shares his link after the split.**

```
as islam: https://ipn.eg/S/islam.lamada/instapay/Lm4d4X

Click the link to send money to
islam.lamada@instapay
Powered by InstaPay
```

Expect: 💳, and the Lamada split message from step 21 is **edited** to add
`Pay islam here: https://ipn.eg/S/islam.lamada/instapay/Lm4d4X` under the total.

**22. Lamada payments**, including one undone and one that can't be.

```
as marven: paid
```
```
as amged: paid
```
```
as amged: unpaid
```
```
as islam: unpaid
```

Expect: marven and islam paid, amged not (the next reminder lists amged, not marven). Islam's `unpaid` changes nothing.

**23. Hakam closes Baraka.** It's the only open order now.

```
as hakam: khalas ordering
```

Expect: each per-person option became its own line, one unit per name:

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

**24. Aloush sends the Arabic receipt.** Paste the [Baraka photo](#receipt-photos) with:

```
as aloush: receipt
```

Expect: a `receipt` log line, 👍, and:

```
Baraka split: total 2981.00 EGP (delivery/tip 31.00, split equally)
React 👍 on this message after you pay.

• Yasser: 1080.34
✓ Hakam: 850.33 (paid)
• Aloush: 1050.33
```

(Items 2950: Hakam 840, Yasser 1070, Aloush 1040, plus 31 delivery split equally.)

**25. Yasser pays.**

```
as yasser: paid
```

Expect: Yasser paid (left out of the next reminder). Aloush still owes.

## Act 3: evening, the bot knows the menus

**26. Yasser orders Baraka again.** Every phrase was learned from the receipt.

```
as yasser: Order Baraka:
3× 3 strips (Yasser spicy, Hakam, Aloush spicy)
2× ranch sauce (Hakam, Yasser)
2× 3eish (Hakam, Yasser)
```

Expect: 👍 and **no** `interpreted` line.

**27. Ouf starts a second Costa round from the learned menu.** Replace `14:05` with a
clock time **3 minutes from now** (it has to be a time, like `14:05`, for the header to
set the cutoff; otherwise the default applies).

```
as ouf: Costa order cutoff 14:05:
- 1x cappuccino M (ouf)
- 2x corto (peter, nada)
- 1x pan swiss labnah zaatar (jumana)
```

Expect: 👍 and **no** `interpreted` line.

**28. You add a water** (as yourself). Two orders are open and you're in neither, so send
it as a **reply to step 27** (swipe right on Ouf's Costa list). Without the reply it can
land in Yasser's Baraka order, and the Costa amounts in step 32 won't match.

```
add 1 water for me
```

Expect: 👍 · 1 `interpreted` (a new item).

**29. Yasser closes his Baraka order and then cancels it.** Reply to step 26 for both.

```
as yasser: khalas
```

Expect the restaurant's own names, as read from the receipt (exact Arabic spelling may
differ):

```
Baraka order closed (3 people)
1. 1x وجبه استربس 3 قطع عادي (Hakam)
2. 2x وجبه استربس 3قطع حار (Yasser, Aloush)
3. 2x Ranch sauce (Hakam, Yasser)
4. 2x 1 عيش كيزر (Hakam, Yasser)
```

```
as yasser: cancel it
```

Expect: 👍.

**30. Wait for Costa's cutoff** (step 27's time) **and 30 minutes more**: cutoffs are
soft, so the bot waits for the person who opened it. Don't close it yourself.

Expect: the bot closes it by itself, with the official names:

```
Costa order closed (5 people)
1. 1x Cappuccino (Medio, Full Cream Milk, Regular) (ouf)
2. 2x Classic Corto (Full Cream Milk, Regular) (peter, nada)
3. 1x Pan Swiss Labnah Zaatar & Olives (jumana)
4. 1x water (<your name>)
```

**31. Ouf sends the wrong receipt.** Paste the [Costa photo](#receipt-photos) again (it's
the morning's receipt) with:

```
as ouf: receipt
```

Ouf also still owes on the morning Costa, but that order is split and only waits for
payments, so the photo goes straight to his open Costa order: no "which order?" question.

Expect: 🤔 on the photo and a message saying why:

```
That receipt doesn't match the Costa order (ouf): 1x Cappuccino (Massimo, Skimmed Milk,
Regular) on the receipt isn't in the order; …. Nothing was priced. ouf can type the prices
instead ("1 is 85, 2 is 15", then "total 612 delivery 25").
```

Nothing was priced or learned.

**32. Ouf types the prices instead.**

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

✓ ouf: 110.48 (paid)
• peter: 74.99
• nada: 74.98
• jumana: 100.34
• <your name>: 19.21
```

## Act 4: reminders and settling up

**33. Ask for the reminders now** (instead of waiting for the daily one and the daily
Instapay one).

```
remind
```

Expect one payment reminder per order that someone still owes on, oldest first: who
owes on it and how much, then who to transfer the money to and their link, if saved:

```
Payment reminder: Costa
• Ouf: 122.73
• heba: 122.73
• jumana: 112.45
• yasmina: 263.59
• peter: 76.46
• nada: 155.64

Transfer to hakam
Pay here: https://ipn.eg/S/youssef.ouf99/instapay/7kwau3
React 👍 here after you pay.
```

```
Payment reminder: Lamada
• amged: 187.18
• yasmina: 111.82
• david: 284.08
• Omar: 111.82

Transfer to islam
Pay here: https://ipn.eg/S/islam.lamada/instapay/Lm4d4X
React 👍 here after you pay.
```

```
Payment reminder: Baraka
• Aloush: 1050.33

Transfer to hakam
Pay here: https://ipn.eg/S/youssef.ouf99/instapay/7kwau3
React 👍 here after you pay.
```

```
Payment reminder: Costa
• jumana: 100.34
• peter: 74.99
• nada: 74.98
• @<you>: 19.21

Transfer to ouf
React 👍 here after you pay.
```

Nobody who paid is listed (menna, marven, Yasser), and neither is anyone who started an
order (Hakam, islam, ouf) for their own share. `@<you>` is a real mention: it shows as
your name and notifies only you. The `as …:` people aren't real accounts, so they are
listed by name. Ouf sent no link, so his reminder has no `Pay here`. Then the Instapay reminder:

```
@all Instapay reminder: 50.00 EGP to @<you>.
@<you>, react 👍 here once everyone has paid.
Pay here: <your link from step 8a>
```

`@<you>` shows as your name and is a real mention. Everyone in the group gets a
notification, because the bot mentions all members behind the `@all`.

**34. Someone else's 👍 doesn't count.** If anyone else is in the group, have them 👍 the
Instapay reminder. Expect: nothing changes (`remind` still shows it).

**35. You pay your Costa share from the reminder.** 👍 the **payment reminder** of
ouf's Costa order (the one transferring to ouf).

Expect: your share is paid (the split message isn't edited; `remind` leaves you out). Remove
the 👍 and it goes back to unpaid; add it again.

**36. You close your Instapay request.** 👍 the **Instapay reminder** (or your step-8
message).

**37. Islam takes his link back, then check what's left.**

```
as islam: forget my link
```

Expect: 👍. Then:

```
remind
```

Expect: the same payment reminders, except ouf's Costa one no longer lists you and
Lamada's has no `Pay here` line, and no Instapay reminder.

**38. (Optional) Instapay for someone else.** If a real friend is in the group, send (as
yourself) `Instapay @<them> ya shbab`, mentioning them from the `@` list. `remind` shows
`@all Instapay reminder: to @<them>.`, where `@<them>` is a real mention (it shows their
name and notifies them, even if they never wrote in the group). Their 👍 closes it, and so
does yours, since you sent it.

## Done

Put `.env` back: remove `DEFAULT_CUTOFF_MINUTES=60` (or set it back to what you had) and
`DEV_IMPERSONATE=1` and `BUILD_TARGET=test`, then `docker compose up -d --build`. To also forget the test orders and the
learned menus, repeat setup step 2.

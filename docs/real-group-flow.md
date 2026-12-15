# Flow test: the real group

A run through the real group's messages (15–24 Nov), squeezed into one sitting in the test
group. You play everyone with `as <name>: …` (see [test-flow.md](test-flow.md) for how that
works); the messages are the group's own, so this shows how the bot holds up in the real
group. It needs the receipt photos from that chat on your phone.

It covers: an invitation and free-text replies (read-all mode), lists written the group's
way (`Ordering … (1 pm)`, a bare `Gad`, `2*`, a typo in a name), cutoff and close messages,
a receipt from another restaurant, receipt items nobody wrote, the bot's running list, a
private tip, an Instapay request, and the private help.

## Setup

1. In `.env`: `BUILD_TARGET=test`, `DEV_IMPERSONATE=1`, and the local model with
   `LLM_READS_ALL=1` (see the README). The start-up log says `reading every group message`.
2. Start with an empty bot but keep the WhatsApp login (step 2 of
   [test-flow.md](test-flow.md#setup)).
3. Keep `docker compose logs -f` open. Each model call logs `interpreted`.

Messages go in one at a time. Where a step says **as yourself**, send it without `as`.

## Act 1: Costa by invitation (15/11, 12:24)

```
as ouf: Had 3ayz costa ?
```

Expect: the intro (first message only), then 👍: a Costa order is open, with Ouf as its
initiator. Nobody mentioned the bot; reading every message, it took the invitation.

```
as aisha: Mmken ana
```

Expect: nothing ("me" with no item).

```
as aisha: Latte medium full cream milk
```

Expect: 👍, and the running list:

```
Order Costa cutoff …
- 1x latte medium full cream milk (aisha)

Reply to this with your items: "2x 3 strips spicy".
```

```
as ouf: Ordered
```

Expect: `Costa order closed (1 people)` with the latte. No model call (`interpreted`): close
words are read in code.

## Act 2: Abo Youness, the group's way (15/11, 13:06)

```
as yasser: Ordering abo youness in 10 mins (1 pm)
1/3 chicken breast (yasser)
```

Expect: 👍, an `abo youness` order, and the list. The log says `cutoff set … via=header`:
10 minutes from now (the later of "in 10 mins" and "1 pm").

```
as hussein: Ordering abo youness in 10 mins (1 pm)
2* 1/3 chicken breast (yasser,hussein)
```

```
as vero: Ordering abo youness in 10 mins (1 pm)
2* 1/3 chicken breast (yasser,hussein)
1* chicken shawrma sandwich large(vero)
```

Expect: 👍 each, the list edited (not a new message). `2*` is a quantity.

```
as ouf: Costa wsal
```

Expect: nothing. "Costa arrived" isn't an order.

**Wait until 10 minutes after the first Abo Youness message**, then:

```
as aisha: Ordering abo youness in 10 mins (1 pm)
2* 1/3 chicken breast (yasser,hussein)
1* chicken shawrma sandwich large(vero)
1x chicken shawerma fatta (aisha)
```

Expect: 👍. The cutoff passed, but cutoffs are soft: lists still count until Yasser closes
it, or 30 minutes after the cutoff. The repost's "in 10 mins" doesn't move the cutoff.

```
as yasser: 🔒🔒
```

Expect: `abo youness order closed` with 3 lines.

Then send the **15/11 Costa receipt** (the one with Costa Coffee, 503.24) with the caption
`as yasser:`.

Expect: no reaction, no message. Yasser is in the Abo Youness order, but the receipt is
clearly Costa's: log `receipt from another restaurant, ignored`.

## Act 3: Gad and Lamada (17/11)

```
as aloush: Gad
2x foul ma5sos(aloush, yasser)
1x gebna mashweya (aloush)
1x Mix(yasser)
```

Expect: 👍 and a `Gad` order: a first line that is just a name opens it.

```
as hazem: Gad
2x foul ma5sos(aloush, yasser)
2x gebna mashweya (aloush,hazem)
1x Mix(yasser)
```

Expect: 👍, the Gad list updated.

```
as amged: Order lamada:
- 2x crispy zinger tortella (amged)
- 2x cheese sauce medium (amged)
```

```
as marven: Order lamada:
- 2x crispy zinger tortella (amged)
- 2x cheese sauce medium (amged)
- 1x crispy zinger fino large (Marevn)
- 1 x chicken paneh medium (Marven)
```

```
as david: Order lamada:
- 2x crispy zinger tortella (amged)
- 2x cheese sauce medium (amged)
- 2x crispy zinger fino large (Marven, david)
- 1 x chicken paneh medium (Marven)
```

Expect: 👍 (not 👀). "Marevn" was a typo of "Marven": the line is 2x for Marven and David,
not a third zinger.

```
as amged: Cutoff 2:10
```

Expect: 👍, log `cutoff set … via=message` at the next 2:10.

```
as hossam: Order sultan ayoub cutoff 2:30
```

Expect: 👍: an empty `sultan ayoub` order. A header alone opens one.

```
as amged: Ha order now
```

Expect: `lamada order closed`. Amged's open order is closed; Hossam's isn't.

```
as amged: Order lamada:
- 2x crispy zinger tortella (amged)
- 2x cheese sauce medium (amged)
- 2x crispy zinger fino large (Marven, david)
- 1 x chicken paneh medium (Marven)
- 1x broest tortella (Omar)
```

Expect: 👍 and the summary edited with the broast tortella: whoever started it can still post
the final list after "order now", until the prices are in.

## Act 4: Costa with items nobody wrote (22/11)

```
as hakam: Had 3ayez costa?
```

```
as heba: Ahh momkan medium cappuccino skimmed milk please
```

Expect: 👍 on both, and the list with Heba's cappuccino.

```
as hakam: Done
```

Expect: `Costa order closed` (read by the model: "Done" isn't one of the close words read in
code). Then send the **22/11 Costa receipt** (Club Sandwich and 3x Cappuccino, 586.74) with
the caption `as hakam:`.

Expect: the split, with Heba's cappuccino priced and:

```
Not in the chat, put on hakam:
- 1x Club Sandwich
- 2x Cappuccino (…)
```

The shares add up to 586.74.

## Act 5: Baraka, by the rules, and a tip (24/11)

```
as hakam: @Qcrumb order from baraka, cutoff 2pm
```

(Type `@` and pick Qcrumb, so it's a real mention.) Expect: 👍, a `baraka` order closing at
14:00.

```
as hakam: 1x 3 strips spicy
```

```
as yasser: 1x wagbet baraka white meat
```

Send both **as replies to Hakam's first message**. Expect: 👍 each, one list. Yasser sent just
his own item, and the reply ties it to the Baraka order.

**As yourself** (the tip goes to a real account, not to someone you play):

```
Order baraka cutoff 2pm
- 1x 3 strips spicy (hakam)
- 1x 5 strips (hossam, <your name>(spicy))
- 1x wagbet baraka white meat (yasser)
```

This is the old way (a copied list), still read. Expect: 👍 (Hakam's and Yasser's lines are
the ones they sent for themselves, so they're matched, not doubled), the
list split into `5 strips (hossam)` and `5 strips spicy (<your name>)`, and a **private** message to you from the bot: `💡 Qcrumb tip for next time: put
options like spicy in the item…`. Nothing about it in the group. Send the same thing again:
no second tip.

```
list
```

Expect: the running list posted again, written by the rules (`Order baraka cutoff 14:00`,
`- 1x …` lines).

```
as hakam: 🔒
```

Expect: `baraka order closed`.

## Act 6: an Instapay request (17/11, 19:07)

```
as ouf: Instapay 50 please 🍩

https://ipn.eg/S/youssef.ouf99/instapay/7kwau3
```

Expect: 👍 and 💳 (the link is saved for Ouf).

```
remind
```

Expect: the payment reminder for the Costa split (Heba still owes), then `@all Instapay
reminder: 50.00 EGP to ouf.` with the link. Without `remind`, both come twice a day, the Instapay one right after the payment reminder. Only Ouf
can close the request with 👍, and reactions can't be played as someone else, so it stays
open; that's expected here.

## Act 7: the private help

Message the bot privately, anything.

Expect: `Qcrumb in 3 lines:` with the three rules (start, reply with your items, options as
their own lines). Nothing about reposting lists.

## Done

Nothing to undo if you keep testing. Before the real group: remove `BUILD_TARGET`,
`DEV_IMPERSONATE` and the short `DEFAULT_CUTOFF_MINUTES` from `.env`, then
`docker compose up -d --build`.

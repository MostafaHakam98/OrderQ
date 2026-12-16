# Data retention

The bot keeps as little as it can, for as short a time as it can. An order exists to
collect what people want and who owes what. Two days after nobody owes anything, it is
deleted.

## Orders

Each order is one row in the `orders` table: the whole order (items, names, prices,
total, shares, who has paid) as JSON. The running bot also keeps a copy in memory.

| Order state | Deleted |
| --- | --- |
| Split and everyone has paid | 2 days after the last payment |
| Cancelled, by the initiator or because it closed with no items | 2 days after it was cancelled |
| Done: closed with only the initiator's items, so nothing to split | 2 days after it closed |
| Open or closed, never split | One week after it was opened |
| Split and someone still owes | Never automatically. It stays, with two reminders a day, until everyone has paid |

During those 2 days, removing a 👍 still marks that person unpaid again and stops the
clock (it restarts when everyone has paid again). Prices, the total and the receipt can't
be changed once the split is posted.

The bot deletes an order from the database and from memory together. Nothing about a
deleted order is kept, and the bot can't restore it. After deletion:

- The split message stays in the chat, but the bot no longer tracks reactions to it.
  Removing a 👍 no longer marks anyone unpaid.

## Instapay requests

Each request is one row in the `requests` table. It holds the chat, the message ID, who
sent it, who gets paid, the amount, and the IDs of the reminders the bot posted. The
message text isn't stored. The row is deleted as soon as the person being paid (or the
sender) reacts 👍. A request nobody closes keeps reminding and is never deleted
automatically.

## Payment links

When someone posts an InstaPay link (`https://ipn.eg/S/<handle>/instapay/<code>`), the
bot saves it in the `pay_links` table: the chat, the account it belongs to (the sender, or
the person the message mentions), the link, and when it was saved. The bot reacts 💳 so
people can see it was kept. Only the link is stored. The message around it isn't, and
neither are `@instapay` addresses or wallet numbers.

The link is shown in that chat whenever its owner is owed money: on their split, in
payment reminders and in Instapay reminders. It is never shown in another chat. One link
is kept per person per chat, and a new link replaces the old one. It is deleted when the
person writes "forget my link". Otherwise it is kept permanently. Logs record that a link
was saved or forgotten, and for which account, but never the link itself.

## Kept permanently

These are needed for the bot to learn. They contain no amounts and no record of who
ordered what.

| Table | Contents |
| --- | --- |
| `restaurants` | Restaurant names |
| `items` | Official item names per restaurant, taken from receipts and orders that got a total |
| `aliases` | How the group writes an item ("cappuccino M") and the item it means |
| `name_links` | Per chat: a name people write ("Marven") and the chat account it belongs to |
| `tips` | Per account: which ordering tips the bot sent them privately, and when, so each is sent once |
| `last_reminder` | One time: when the scheduled payment reminders were last sent, so a restart doesn't send them twice in a day |

## Never stored

- **Chat messages.** The bot reads each message and keeps only what it changes in an
  order.
- **Receipt photos.** The bot downloads the photo, sends it to Gemini, and discards it. It
  keeps only the prices and fees it read.
- **Group members.** Display names and usernames are kept in memory while the bot runs,
  and lost on restart.
- **Recent messages** (only with `LLM_READS_ALL=1`). The last 12 messages of each group,
  from the last 3 hours, are kept in memory to give the model context, and lost on
  restart. The model sees them with people as "sender" / "person 1", never their names.

## Elsewhere

- **Google Gemini** receives the messages the bot can't read without it, and receipt
  photos. Google's API terms govern what Google keeps. Plain chatter is never sent to it.
- **A local model** (`MODEL_PROVIDER=openai`) receives the same, or with `LLM_READS_ALL=1`
  every group message and the recent ones before it. The bot only allows that when the
  model's address is on this machine or the local network.
- **WhatsApp login.** The WhatsApp session is kept in `WHATSAPP_DB`
  (`/data/whatsapp.db`) until you unlink the device.
- **OrderQ** (only with `ORDERQ_URL`) gets a copy of each order: restaurant, cutoff, and
  once split each person's items, amounts and whether they paid. People whose WhatsApp
  number is on an OrderQ profile are that OrderQ user (the bot reads the profiles and
  compares numbers itself). Everyone else is a user with their display name (or the name
  written in the order) and a hashed username. The bot never sends OrderQ a phone number
  or chat id. The copy is deleted when the bot deletes the order or cancels
  it, but newer OrderQ versions only mark a deleted order `DELETED` and keep it,
  with its items and amounts, in their database. Kept there permanently:
  restaurants, the learned item prices, and those users.
  The `orderq_orders` table remembers which OrderQ order mirrors which order, and goes
  with it.
- **Logs** record chat, message and account IDs, restaurant names, what the bot did
  (intents, counts of lines and shares), errors, and why it didn't apply a message (its own
  🤔 explanation, which can name an item or a person). They contain no message text or
  amounts, and are kept for as long as Docker keeps them. See [logging.md](logging.md).

## Where this is in the code

- `Service.Tick` (`api/jobs.go`) runs every 15 seconds. It stamps `SettledAt` when an
  order becomes `settled` (and clears it if a payment is undone), then deletes orders
  settled for `settledFor` (2 days), and orders never split after `retention` (7 days
  from opening). See `expired`.
- `Store.DeleteOrder` (`store/store.go`) removes the row.
- `closeRequest` (`api/instapay.go`) deletes an Instapay request with `Store.DeleteRequest`
  when it's closed.

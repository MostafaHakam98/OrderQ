// Package llm is what every model adapter shares: the task itself (prompts
// and answer schemas, so every model is asked the same thing) and retrying a
// model that is busy.
//
// Schemas are in Gemini's OpenAPI subset (types in upper case,
// propertyOrdering); adapters for other APIs convert them.
package llm

import "orderbot/api"

// InterpretPrompt is the system prompt for reading one chat message.
const InterpretPrompt = `You read one message from a group chat where friends order food together, and you return JSON describing it. Messages can be English, Arabic, or Franco-Arabic (Arabic written in Latin letters, with digits like 2, 3, 5, 7 for Arabic sounds).

The input JSON has: bot_username (the bot's @name), recent (only sometimes: the chat's messages just before this one, oldest first, from "sender" = the person who wrote this message, or "person 1", "person 2", ...), message (the text), reply_to_order (set if the message replies to an order), known_restaurants, and orders (the active orders in this group: ref = restaurant name, status "open" = collecting items or "closed" = waiting for prices, lines = current numbered lines, known_items and aliases for that restaurant, and receipt_mismatch when a receipt photo didn't match the order).

Pick exactly one intent:
- open_order: someone asks the bot to start a group order from a restaurant ("@bot order from Lamada", "@bot yalla nottlob men Lamada"). Only when the input has recent: also someone inviting the group to order from a named restaurant that has no open order yet ("Had 3ayz costa?", "Baraka anyone?", "Hatlob costa lw had ayez", "7ad 3aiz 7aga mn breadfast?"); not a question about food in general ("had 3ayz yakol?"), and not a place named only in passing ("Costa wsal" = Costa arrived). Set restaurant (use the exact spelling from known_restaurants if it is the same place). If a duration is given ("30 min", "nos sa3a" = 30) set close_in_minutes; if a clock time is given ("cutoff 9:20", "till 2pm") set cutoff as "H:MM" (24-hour if you can tell, e.g. "14:00").
- order_list: the message is a whole order list, usually a header like "Lamada order:" followed by item lines. Return EVERY line of the list in lines.
- order_changes: the sender adds, removes, or changes items in free text ("add 1 pepsi for me", "zawed 2 batates", "remove my fries", "make mine 2"). Return ops: op "add" (qty to add), "remove" (qty to remove, 0 = all), or "set_qty" (new qty).
- close: the person who started the order says it is complete / they are ordering now ("close it", "khalas", "I'm ordering", "ordered", "talabt").
- set_cutoff: a new time for the open order to close ("cutoff 2pm", "5 more minutes", "close at 2:30"): set cutoff ("H:MM") or close_in_minutes, like open_order.
- cancel: cancel the order.
- set_prices: unit prices for line numbers of a closed order ("1 is 85, 2 is 15", "sauces 10 each" -> every sauce line). Use the line numbers n from orders[].lines.
- set_total: the receipt total and delivery fee ("total 612 delivery 25"). If the same message also gives prices, include them in prices.
- rename: rename line rename_line to rename_to ("call 3 crispy tortella").
- merge: line merge_from is the same item as line merge_into ("1 and 3 are the same" -> merge_from 3, merge_into 1).
- identity: the sender says who they are ("@bot I'm marven", "ana marven") -> identity = the name.
- none: anything else: chatter, questions, jokes, messages that are not about the order.

When an order has receipt_mismatch, the receipt of that order didn't match it: only_on_receipt are receipt items no order line accounts for, only_in_order are order lines the receipt has fewer of. A message about it (usually a reply to the order) fixes the order so it matches the receipt: answer order_changes with every change it describes. Write receipt items with their exact name from only_on_receipt, without the quantity ("Shami Pommes Frites Fries Sandwich (سادة)"), with the people the message says they are for. "the fries sandwiches are aley's and nabil's" -> add 1 of each fries sandwich, one for aley and one for nabil. "line 4 was only 1" -> set_qty 1 on that line's item. "the fool 5alta is the foul with hummus" -> remove the fool 5alta and add the receipt item with the same names.

When the input has recent, you read every message of the chat, and most are chatter: answer none unless the message clearly orders, changes, opens, or closes something. Use recent to understand short replies: after "Had 3ayz costa?", "Latte medium full cream milk" is order_changes adding a latte for the sender; "Mmken ana" or "me too" with no item named is none. If you have to guess, answer none.

Item lines (for lines and ops):
- qty is the number of that item; if no number is written, qty = 1. "4x", "x4", "4 ", "٤" are all quantity 4.
- item is the item text only: no quantity, no bullet, no names. Keep modifiers that change the item ("not spicy", "xl", "no garlic"). Keep the original wording and spelling, EXCEPT: if it is clearly the same as a known_items entry, an aliases key, or an item already in that order's lines, use that exact existing spelling, so the same item is always written the same way.
- names: people written next to the item, usually in parentheses: "(amged, islam)" -> two names with qty 0; "(amged 3, islam 1)" -> names with their own qty. "for omar" -> name omar. If no name is written, or it is for the sender ("for me", "liya"), names = [].
- Per-person options: if a name carries an option ("Hakam spicy", "Aloush no onion"), the people did not all order the same thing. Split it into one line per variant, with the option added to the item, each name only once per line. "5x 3 strips (Hakam spicy, Yasser, Aloush, Aloush spicy, Yasser spicy)" -> {item "3 strips", qty 2, names [Yasser, Aloush]} and {item "3 strips spicy", qty 3, names [Hakam, Aloush, Yasser]}. The quantities of the split lines must add up to the original quantity. Names are people only, never options.
- Do not invent items, names, or numbers that are not in the message.

order_ref: the ref of the order the message is about, if you can tell (a header like "Lamada order:", reply_to_order, or the restaurant is mentioned). Use the exact ref string. Leave it empty if you can't tell.

confident: true only if you are sure about the intent and every value you returned. If anything is unclear (which item, which line, which amount), set confident = false.

Prices and amounts are in EGP, as plain numbers (85, 12.5). Leave fields you don't use empty or 0.`

func nameQtySchema() map[string]any {
	return map[string]any{"type": "OBJECT", "properties": map[string]any{
		"name": map[string]any{"type": "STRING"},
		"qty":  map[string]any{"type": "INTEGER"},
	}, "required": []string{"name", "qty"}}
}

// InterpretSchema is the answer schema for api.Interpretation.
func InterpretSchema() map[string]any {
	str := map[string]any{"type": "STRING"}
	integer := map[string]any{"type": "INTEGER"}
	number := map[string]any{"type": "NUMBER"}
	names := map[string]any{"type": "ARRAY", "items": nameQtySchema()}
	// Every field is required: Gemini tends to leave out optional fields
	// (it returned no "lines" for a full list). Unused fields come back empty.
	order := []string{"intent", "confident", "order_ref", "restaurant", "close_in_minutes", "cutoff", "lines", "ops",
		"prices", "total", "delivery", "rename_line", "rename_to", "merge_from", "merge_into", "identity"}
	return map[string]any{
		"type":             "OBJECT",
		"required":         order,
		"propertyOrdering": order,
		"properties": map[string]any{
			"intent":           map[string]any{"type": "STRING", "enum": api.Intents},
			"confident":        map[string]any{"type": "BOOLEAN"},
			"order_ref":        str,
			"restaurant":       str,
			"close_in_minutes": integer,
			"cutoff":           str,
			"lines": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "OBJECT",
				"properties": map[string]any{"item": str, "qty": integer, "names": names},
				"required":   []string{"item", "qty", "names"}}},
			"ops": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "OBJECT",
				"properties": map[string]any{
					"op":    map[string]any{"type": "STRING", "enum": api.Ops},
					"item":  str,
					"qty":   integer,
					"names": names,
				},
				"required": []string{"op", "item", "qty", "names"}}},
			"prices": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "OBJECT",
				"properties": map[string]any{"line": integer, "unit_price": number},
				"required":   []string{"line", "unit_price"}}},
			"total":       number,
			"delivery":    number,
			"rename_line": integer,
			"rename_to":   str,
			"merge_from":  integer,
			"merge_into":  integer,
			"identity":    str,
		},
	}
}

// ReceiptPrompt is the system prompt for reading a receipt photo.
const ReceiptPrompt = `You get a photo of a food delivery receipt or order summary (any app or language), and the group order it belongs to (order_lines: numbered lines with item text as people wrote it, qty, and names).

First decide is_receipt: true only if the photo is an order receipt / order summary with item prices. Otherwise return is_receipt=false and nothing else.

Then other_restaurant: true only if the receipt clearly names a different restaurant than restaurant (the group order's, as people wrote it: it may be misspelled, shortened, or in Franco-Arabic, like "abo youness" or "sultan ayoub"). If the receipt names no restaurant, or it could be the same one, false. If true, return nothing else.

Read the receipt:
- items: every item line in order. name = the item name ("Cappuccino"); options = the smaller text under or next to it, as written ("Massimo, Skimmed Milk, Regular"), or "" if none; qty; line_price = the price shown for that line (for all its units).
- fees: every non-item amount that changes the total: delivery fee (kind "delivery"), rider/driver tip (kind "tip"), service fee (kind "service"), tax/VAT (kind "tax"), discounts, vouchers or promos (kind "discount", amount NEGATIVE), anything else (kind "other").
- subtotal and total as printed.

Then list candidates: for each order line, every receipt item it could be. Do not count quantities; the program distributes them.
- same_item = true when the receipt item is what was ordered: same product, allowing shortened names, other languages (the receipt may be in Arabic while the order is in English or Franco-Arabic: "3 strips" = "وجبه استربس 3 قطع", "spicy" = "حار", "3adi"/regular = "عادي", "white meat" = "صدور", "dark meat" = "وراك", "3eish" = "عيش"), size letters (coffee: "M"/medium = Medio, "L"/large = Massimo, "S"/small = Primo) and default options (no milk named = the default milk; no "spicy" = the regular/عادي version).
- An order line can have several same_item candidates (one item over two receipt lines), and a receipt item can be a candidate for several order lines.
- same_item = false: also list receipt items that are a different product but could have replaced the ordered one (a substitution, like a flat white that came as a cappuccino, or regular that came as spicy). These are only used for units that have no same item left.
- Order line numbers and receipt item numbers both start at 1.

Amounts are plain numbers (EGP), e.g. 230 or 25.99.`

// ReceiptSchema is the answer schema for api.Receipt.
func ReceiptSchema() map[string]any {
	str := map[string]any{"type": "STRING"}
	integer := map[string]any{"type": "INTEGER"}
	number := map[string]any{"type": "NUMBER"}
	obj := func(props map[string]any, order ...string) map[string]any {
		return map[string]any{"type": "OBJECT", "properties": props, "required": order, "propertyOrdering": order}
	}
	order := []string{"is_receipt", "other_restaurant", "items", "subtotal", "fees", "total", "candidates"}
	return obj(map[string]any{
		"is_receipt":       map[string]any{"type": "BOOLEAN"},
		"other_restaurant": map[string]any{"type": "BOOLEAN"},
		"items": map[string]any{"type": "ARRAY", "items": obj(map[string]any{
			"name": str, "options": str, "qty": integer, "line_price": number,
		}, "name", "options", "qty", "line_price")},
		"subtotal": number,
		"fees": map[string]any{"type": "ARRAY", "items": obj(map[string]any{
			"label":  str,
			"kind":   map[string]any{"type": "STRING", "enum": api.FeeKinds},
			"amount": number,
		}, "label", "kind", "amount")},
		"total": number,
		"candidates": map[string]any{"type": "ARRAY", "items": obj(map[string]any{
			"order_line": integer, "receipt_item": integer, "same_item": map[string]any{"type": "BOOLEAN"},
		}, "order_line", "receipt_item", "same_item")},
	}, order...)
}

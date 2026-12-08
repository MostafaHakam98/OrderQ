package api

import "context"

// This file is the api's contract with the model (the LLM): what it is asked
// and what it answers. Model adapters (model/...) implement Model.

// Model turns a message into structured data (the LLM).
type Model interface {
	Interpret(ctx context.Context, c Context) (Interpretation, error)
	ReadReceipt(ctx context.Context, c ReceiptContext, image []byte, mime string) (Receipt, error)
}

// ReceiptContext is what the LLM sees next to a receipt photo.
type ReceiptContext struct {
	Restaurant string         `json:"restaurant"`
	OrderLines []CombinedLine `json:"order_lines"`
	KnownItems []string       `json:"known_items,omitempty"`
}

// Receipt is the LLM's reading of a receipt photo and its match to the order.
type Receipt struct {
	IsReceipt bool `json:"is_receipt"`
	// OtherRestaurant: the receipt is clearly from another restaurant than
	// the order's (a photo from someone who is in two orders).
	OtherRestaurant bool          `json:"other_restaurant"`
	Items           []ReceiptItem `json:"items"`
	Subtotal        float64       `json:"subtotal"`
	Fees            []Fee         `json:"fees"`
	Total           float64       `json:"total"`
	// Candidates says which receipt items each order line could be. Code
	// distributes the quantities, so the LLM never has to count.
	Candidates []Candidate `json:"candidates"`
}

// ReceiptItem is one line of a receipt.
type ReceiptItem struct {
	Name      string  `json:"name"`
	Options   string  `json:"options"`
	Qty       int     `json:"qty"`
	LinePrice float64 `json:"line_price"`
}

// Official is the item's full receipt name, e.g. "Cappuccino (Medio, Full Cream Milk, Regular)".
func (r ReceiptItem) Official() string {
	if o := clean(r.Options); o != "" {
		return clean(r.Name) + " (" + o + ")"
	}
	return clean(r.Name)
}

// Fee is a non-item receipt line.
type Fee struct {
	Label  string  `json:"label"`
	Kind   string  `json:"kind"` // one of FeeKinds
	Amount float64 `json:"amount"`
}

// Candidate says order line OrderLine (1-based) could be receipt item
// ReceiptItem (1-based). SameItem is false for a different product that could
// only be a substitution.
type Candidate struct {
	OrderLine   int  `json:"order_line"`
	ReceiptItem int  `json:"receipt_item"`
	SameItem    bool `json:"same_item"`
}

// Context is what the LLM sees. It never contains account names of senders.
type Context struct {
	BotUsername string `json:"bot_username"`
	// Recent are the chat's messages before this one, oldest first; only
	// when the bot reads every message (Config.ReadAll).
	Recent           []ChatLine     `json:"recent,omitempty"`
	Message          string         `json:"message"`
	ReplyToOrder     string         `json:"reply_to_order,omitempty"`
	KnownRestaurants []string       `json:"known_restaurants,omitempty"`
	Orders           []OrderContext `json:"orders,omitempty"`
}

// ChatLine is an earlier message. From is "sender" for the sender of the
// message being read, else "person 1", "person 2", ...: never account names.
type ChatLine struct {
	From string `json:"from"`
	Text string `json:"text"`
}

// OrderContext describes one active order to the LLM.
type OrderContext struct {
	Ref        string            `json:"ref"`
	Status     string            `json:"status"`
	Lines      []CombinedLine    `json:"lines"`
	KnownItems []string          `json:"known_items,omitempty"`
	Aliases    map[string]string `json:"aliases,omitempty"`
	// ReceiptMismatch is set while a receipt photo doesn't match the order.
	ReceiptMismatch *ReceiptMismatch `json:"receipt_mismatch,omitempty"`
}

// ReceiptMismatch is how a receipt and its order differ, as text.
type ReceiptMismatch struct {
	OnlyOnReceipt []string `json:"only_on_receipt"` // "1x Foul with Hummus Sandwich"
	OnlyInOrder   []string `json:"only_in_order"`   // "line 4: fool 5alta, 3 in the order, 1 on the receipt"
}

// CombinedLine is an item with all its quantities added up, numbered from 1.
type CombinedLine struct {
	N     int      `json:"n"`
	Item  string   `json:"item"`
	Qty   int      `json:"qty"`
	Names []string `json:"names,omitempty"`
}

// Interpretation is the LLM's answer.
type Interpretation struct {
	Intent         string     `json:"intent"`
	Confident      bool       `json:"confident"`
	OrderRef       string     `json:"order_ref"`
	Restaurant     string     `json:"restaurant"`
	CloseInMinutes int        `json:"close_in_minutes"`
	Cutoff         string     `json:"cutoff"` // "9:20"
	Lines          []ItemLine `json:"lines"`
	Ops            []Op       `json:"ops"`
	Prices         []Price    `json:"prices"`
	Total          float64    `json:"total"`
	Delivery       float64    `json:"delivery"`
	RenameLine     int        `json:"rename_line"`
	RenameTo       string     `json:"rename_to"`
	MergeFrom      int        `json:"merge_from"`
	MergeInto      int        `json:"merge_into"`
	Identity       string     `json:"identity"`
}

// Intents.
const (
	IntentNone         = "none"
	IntentOpenOrder    = "open_order"
	IntentOrderList    = "order_list"
	IntentOrderChanges = "order_changes"
	IntentClose        = "close"
	IntentSetCutoff    = "set_cutoff"
	IntentCancel       = "cancel"
	IntentSetPrices    = "set_prices"
	IntentSetTotal     = "set_total"
	IntentRename       = "rename"
	IntentMerge        = "merge"
	IntentIdentity     = "identity"
)

// Intents lists every intent, for the LLM schema.
var Intents = []string{IntentNone, IntentOpenOrder, IntentOrderList, IntentOrderChanges, IntentClose,
	IntentSetCutoff, IntentCancel, IntentSetPrices, IntentSetTotal, IntentRename, IntentMerge, IntentIdentity}

// ItemLine is a line of a full order list.
type ItemLine struct {
	Item  string    `json:"item"`
	Qty   int       `json:"qty"`
	Names []NameQty `json:"names"`
}

// Op is one change from a free-text message.
type Op struct {
	Op    string    `json:"op"` // one of Ops
	Item  string    `json:"item"`
	Qty   int       `json:"qty"`
	Names []NameQty `json:"names"`
}

// Price is a unit price for a combined line number.
type Price struct {
	Line      int     `json:"line"`
	UnitPrice float64 `json:"unit_price"`
}

// What an Op does.
const (
	OpAdd    = "add"     // add Qty
	OpRemove = "remove"  // remove Qty (0 = all)
	OpSetQty = "set_qty" // make it Qty
)

// Ops lists every Op, for the LLM schema.
var Ops = []string{OpAdd, OpRemove, OpSetQty}

// Fee kinds. Delivery and tips are split equally; the rest in proportion.
const (
	FeeDelivery = "delivery"
	FeeTip      = "tip"
	FeeService  = "service"
	FeeTax      = "tax"
	FeeDiscount = "discount" // a negative amount
	FeeOther    = "other"
)

// FeeKinds lists every fee kind, for the LLM schema.
var FeeKinds = []string{FeeDelivery, FeeTip, FeeService, FeeTax, FeeDiscount, FeeOther}

package api

import (
	"context"
	"strings"
	"time"
	"unicode"
)

// Order statuses.
const (
	StatusOpen      = "open"      // collecting items
	StatusClosed    = "closed"    // waiting for prices and total
	StatusSplit     = "split"     // split posted, collecting payments
	StatusCancelled = "cancelled" // cancelled by the initiator
)

// NameQty is a name written in an order line, optionally with its own quantity
// ("amged 3"). Qty 0 means "not given".
type NameQty struct {
	Name string `json:"name"`
	Qty  int    `json:"qty,omitempty"`
}

// Line is one item line of an order.
type Line struct {
	Item  string    `json:"item"`
	Qty   int       `json:"qty"`
	Names []NameQty `json:"names,omitempty"` // written names; empty means the line belongs to OwnerID
	// OwnerID/OwnerName are set for lines without written names.
	OwnerID   string `json:"owner_id,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	AddedBy   string `json:"added_by"`
	// Original is the item text when the line was first added (used to learn aliases).
	Original string `json:"original,omitempty"`
}

// Share is what one person owes for an order.
type Share struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	AccountID string `json:"account_id,omitempty"`
	Username  string `json:"username,omitempty"`
	Amount    int64  `json:"amount"` // piasters
	Paid      bool   `json:"paid"`
	// Reminders are the payment reminders that listed this share as unpaid;
	// a 👍 on one of them marks it paid.
	Reminders []string `json:"reminders,omitempty"`
}

// Order is a group order. It is stored as JSON.
type Order struct {
	ID            int64     `json:"-"`
	ChatID        string    `json:"chat_id"`
	Restaurant    string    `json:"restaurant"`
	InitiatorID   string    `json:"initiator_id"`
	InitiatorName string    `json:"initiator_name"`
	StartMsgID    string    `json:"start_msg_id"`
	Status        string    `json:"status"`
	ClosesAt      time.Time `json:"closes_at,omitzero"`
	CreatedAt     time.Time `json:"created_at"`
	ClosedAt      time.Time `json:"closed_at,omitzero"`
	SettledAt     time.Time `json:"settled_at,omitzero"` // when it became settled; zero while not
	Lines         []*Line   `json:"lines"`
	Edits         []string  `json:"edits,omitempty"`
	Prices        PriceMap  `json:"prices,omitempty"` // norm(item) -> exact unit price in piasters
	Total         int64     `json:"total,omitempty"`
	Delivery      int64     `json:"delivery,omitempty"`
	SummaryMsgID  string    `json:"summary_msg_id,omitempty"`
	SplitMsgID    string    `json:"split_msg_id,omitempty"`
	Shares        []*Share  `json:"shares,omitempty"`
	// Phrases maps phraseKey(item phrase as written) -> item, for this order,
	// so reposted lines are read without the LLM.
	Phrases map[string]string `json:"phrases,omitempty"`
	// Notes lists receipt substitutions, shown on the split.
	Notes []string `json:"notes,omitempty"`
}

// Member is a group member as seen by the bot.
type Member struct {
	ID       string
	Name     string // display name
	Username string // without '@'
}

// Message is an incoming chat message.
type Message struct {
	ChatID       string
	MsgID        string
	From         Member
	Text         string
	ReplyToMsgID string
	ReplyToBot   bool
	MentionsBot  bool
	// Mentions lists people the platform says were mentioned (not the bot).
	// Telegram @usernames are only in Text; the api reads those itself.
	Mentions []Member
	Private  bool
	ImageID  string // a photo attached to the message (fetched only if needed)
}

// Reaction is a reaction added to or removed from a message.
type Reaction struct {
	ChatID string
	MsgID  string
	From   Member
	Emoji  string
	Added  bool
}

// Chat sends things to a chat platform.
type Chat interface {
	SendText(ctx context.Context, chatID, text string) (msgID string, err error)
	EditText(ctx context.Context, chatID, msgID, text string) error
	React(ctx context.Context, chatID, msgID, emoji string) error
}

// Handler is what a chat platform calls with incoming events. *Service implements it.
type Handler interface {
	HandleMessage(ctx context.Context, m Message)
	HandleReaction(ctx context.Context, r Reaction)
}

// Typer is optional for a Chat: it shows "typing…" while the bot thinks.
type Typer interface {
	Typing(ctx context.Context, chatID string) error
}

// Store keeps orders and the few permanent things the bot learns.
type Store interface {
	SaveOrder(id int64, chatID string, created time.Time, data []byte) (int64, error)
	DeleteOrder(id int64) error
	LoadOrders() (map[int64][]byte, error)
	SaveRequest(id int64, chatID string, data []byte) (int64, error)
	DeleteRequest(id int64) error
	LoadRequests() (map[int64][]byte, error)
	Restaurants() ([]string, error)
	Items(restaurant string) ([]string, error)
	Aliases(restaurant string) (map[string]string, error)
	Learn(restaurant string, items []string, aliases map[string]string) error
	LinkName(chatID, name, accountID string) error
	NameLinks(chatID string) (map[string]string, error)
	SavePayLink(chatID, accountID, link string) error
	DeletePayLink(chatID, accountID string) error
	PayLinks(chatID string) (map[string]string, error)
}

// Mentioner is optional for a Chat: it sends messages whose mentions notify
// people, including everyone in the chat at once.
type Mentioner interface {
	// MentionText is how text refers to m so that, sent with SendMentions,
	// the mention notifies them.
	MentionText(m Member) string
	// SendMentions sends text that mentions the accounts in ids, and everyone
	// in the chat if all is set.
	SendMentions(ctx context.Context, chatID, text string, ids []string, all bool) (msgID string, err error)
}

// Roster is optional for a Chat: it lists the members of a group, so the bot
// knows (and can mention) people before they say anything. Name may be empty
// when the platform doesn't know it.
type Roster interface {
	Members(ctx context.Context, chatID string) ([]Member, error)
}

// ImageFetcher is optional for a Chat: it downloads a photo by id.
type ImageFetcher interface {
	FetchImage(ctx context.Context, imageID string) (data []byte, mime string, err error)
}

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
	IsReceipt bool          `json:"is_receipt"`
	Items     []ReceiptItem `json:"items"`
	Subtotal  float64       `json:"subtotal"`
	Fees      []Fee         `json:"fees"`
	Total     float64       `json:"total"`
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

// Fee is a non-item receipt line. Kind is delivery, tip, service, tax, discount or other.
type Fee struct {
	Label  string  `json:"label"`
	Kind   string  `json:"kind"`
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
	BotUsername      string         `json:"bot_username"`
	Message          string         `json:"message"`
	ReplyToOrder     string         `json:"reply_to_order,omitempty"`
	KnownRestaurants []string       `json:"known_restaurants,omitempty"`
	Orders           []OrderContext `json:"orders,omitempty"`
}

// OrderContext describes one active order to the LLM.
type OrderContext struct {
	Ref        string            `json:"ref"`
	Status     string            `json:"status"`
	Lines      []CombinedLine    `json:"lines"`
	KnownItems []string          `json:"known_items,omitempty"`
	Aliases    map[string]string `json:"aliases,omitempty"`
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
	IntentCancel       = "cancel"
	IntentSetPrices    = "set_prices"
	IntentSetTotal     = "set_total"
	IntentRename       = "rename"
	IntentMerge        = "merge"
	IntentIdentity     = "identity"
)

// Intents lists every intent, for the LLM schema.
var Intents = []string{IntentNone, IntentOpenOrder, IntentOrderList, IntentOrderChanges, IntentClose,
	IntentCancel, IntentSetPrices, IntentSetTotal, IntentRename, IntentMerge, IntentIdentity}

// ItemLine is a line of a full order list.
type ItemLine struct {
	Item  string    `json:"item"`
	Qty   int       `json:"qty"`
	Names []NameQty `json:"names"`
}

// Op is one change from a free-text message.
type Op struct {
	Op    string    `json:"op"` // add, remove, set_qty
	Item  string    `json:"item"`
	Qty   int       `json:"qty"`
	Names []NameQty `json:"names"`
}

// Price is a unit price for a combined line number.
type Price struct {
	Line      int     `json:"line"`
	UnitPrice float64 `json:"unit_price"`
}

// norm makes text comparable: lower case, no invisible characters, single spaces.
func norm(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) { // format chars: U+2060, U+200B-U+200F, U+FEFF, ...
			return -1
		}
		return unicode.ToLower(r)
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// clean removes invisible characters and extra spaces but keeps case.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

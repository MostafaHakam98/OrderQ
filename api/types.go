package api

import (
	"context"
	"math/big"
	"time"
)

// Order statuses.
const (
	StatusOpen      = "open"      // collecting items
	StatusClosed    = "closed"    // waiting for prices and total
	StatusSplit     = "split"     // split posted, collecting payments
	StatusCancelled = "cancelled" // by the initiator, or empty at the cutoff
	StatusDone      = "done"      // closed with only its initiator in it: nothing to split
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
	// Items is what the share pays for, before fees. Orders split before
	// 2026-12-08 have none.
	Items []*ShareItem `json:"items,omitempty"`
}

// ShareItem is one item of a share: how many units (a fraction when a line
// is split between names) and what they cost, in piasters, both exact.
type ShareItem struct {
	Item  string   `json:"item"`
	Units *big.Rat `json:"units"`
	Cost  *big.Rat `json:"cost"`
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
	SummaryAt     time.Time `json:"summary_at,omitzero"`   // when it was posted
	ListMsgID     string    `json:"list_msg_id,omitempty"` // the running list while open
	ListAt        time.Time `json:"list_at,omitzero"`      // when it was posted
	// MsgIDs are the other messages a reply can point at to mean this order:
	// people's items and changes, and the bot's earlier lists.
	MsgIDs     []string  `json:"msg_ids,omitempty"`
	SplitMsgID string    `json:"split_msg_id,omitempty"`
	SplitAt    time.Time `json:"split_at,omitzero"` // when it was posted
	Shares     []*Share  `json:"shares,omitempty"`
	// Phrases maps phraseKey(item phrase as written) -> item, for this order,
	// so reposted lines are read without the LLM.
	Phrases map[string]string `json:"phrases,omitempty"`
	// Notes lists receipt substitutions, shown on the split.
	Notes []string `json:"notes,omitempty"`
	// Unlisted lists receipt items nobody wrote in the chat, put on the
	// initiator, shown on the split.
	Unlisted []string `json:"unlisted,omitempty"`
	// Receipt is a receipt that didn't match, kept until the split so a reply
	// that fixes the order can match it again without the photo.
	Receipt *PendingReceipt `json:"receipt,omitempty"`
	// ReceiptRemindedAt is when the initiator was last reminded privately to
	// send the receipt of the closed order; zero while not yet.
	ReceiptRemindedAt time.Time `json:"receipt_reminded_at,omitzero"`
	// AskedRemindAt is when the payment reminder was last posted because
	// someone owed in the chat sent the bot "remind" privately; zero while
	// never.
	AskedRemindAt time.Time `json:"asked_remind_at,omitzero"`
}

// PendingReceipt is a receipt as the model read it. Its candidates are kept
// by item instead of line number, since a fix renumbers the lines.
type PendingReceipt struct {
	Receipt    Receipt         `json:"receipt"` // without Candidates
	Matches    []receiptMatch  `json:"matches"`
	PhotoMsgID string          `json:"photo_msg_id"`
	MsgID      string          `json:"msg_id"` // the bot's message saying what didn't match
	Mismatch   ReceiptMismatch `json:"mismatch"`
}

type receiptMatch struct {
	Item        string `json:"item"` // norm(order item)
	ReceiptItem int    `json:"receipt_item"`
	SameItem    bool   `json:"same_item"`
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
	// FromAlt is, in a private chat, the sender's other account id when the
	// platform has two (WhatsApp: phone number and LID), since a group may
	// know them by either.
	FromAlt string
	ImageID string // a photo attached to the message (fetched only if needed)
	// quiet: a message nobody addressed to the bot, read only because it
	// reads every message. Nothing that goes wrong with it is shown.
	quiet bool
	// payee: a receipt photo came with this person's payment link, so they
	// paid the restaurant and are paid in place of the initiator.
	payee *Member
}

// Reaction is a reaction added to or removed from a message.
type Reaction struct {
	ChatID string
	MsgID  string
	From   Member
	Emoji  string
	Added  bool
}

// Chat is what the api asks of a chat platform.
type Chat interface {
	SendText(ctx context.Context, chatID, text string) (msgID string, err error)
	EditText(ctx context.Context, chatID, msgID, text string) error
	React(ctx context.Context, chatID, msgID, emoji string) error
	// Typing shows "typing…" for a few seconds.
	Typing(ctx context.Context, chatID string) error
	// FetchImage downloads a photo by Message.ImageID.
	FetchImage(ctx context.Context, imageID string) (data []byte, mime string, err error)
	// MentionText is how text refers to m so that, sent with SendMentions,
	// the mention notifies them.
	MentionText(m Member) string
	// SendMentions sends text that mentions the accounts in ids, and everyone
	// in the chat if all is set, as far as the platform can.
	SendMentions(ctx context.Context, chatID, text string, ids []string, all bool) (msgID string, err error)
	// EditMentions edits a message to text that mentions the accounts in ids,
	// so mentions written with MentionText stay mentions.
	EditMentions(ctx context.Context, chatID, msgID, text string, ids []string) error
}

// Roster is optional for a Chat: it lists the members of a group, so the bot
// knows (and can mention) people before they say anything. Name may be empty
// when the platform doesn't know it.
type Roster interface {
	Members(ctx context.Context, chatID string) ([]Member, error)
}

// Handler is what a chat platform calls with incoming events. *Service implements it.
type Handler interface {
	HandleMessage(ctx context.Context, m Message)
	HandleReaction(ctx context.Context, r Reaction)
}

// Store keeps orders and the few permanent things the bot learns.
type Store interface {
	SaveOrder(id int64, chatID string, created time.Time, data []byte) (int64, error)
	DeleteOrder(id int64) error
	LoadOrders() (map[int64][]byte, error)
	SaveRequest(id int64, chatID string, data []byte) (int64, error)
	DeleteRequest(id int64) error
	LoadRequests() (map[int64][]byte, error)
	// What the bot learned about restaurants, keyed by norm(restaurant) and
	// norm(item); aliases map phraseKey(phrase) -> item name.
	Restaurants() ([]string, error)
	Items(restaurantKey string) ([]string, error)
	Aliases(restaurantKey string) (map[string]string, error)
	Learn(restaurantKey, restaurant string, items, aliases map[string]string) error
	// Name links map norm(written name) -> account id, per chat.
	LinkName(chatID, nameKey, accountID string) error
	NameLinks(chatID string) (map[string]string, error)
	SavePayLink(chatID, accountID, link string) error
	DeletePayLink(chatID, accountID string) error
	PayLinks(chatID string) (map[string]string, error)
	// Ordering tips sent to a person privately (see tips.go).
	TipsSent(accountID string) ([]string, error)
	MarkTip(accountID, tip string) error
	// When the scheduled payment reminders were last sent (zero if never).
	LastReminder() (time.Time, error)
	SetLastReminder(t time.Time) error
}

// PriceLearner is optional for a Store: it also keeps the unit prices (exact,
// in piasters) of the items Learn is given, by item name.
type PriceLearner interface {
	LearnPrices(restaurant string, prices map[string]*big.Rat) error
}

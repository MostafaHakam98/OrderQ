-- Temporary: deleted by the bot (see docs/data-retention.md).
CREATE TABLE IF NOT EXISTS orders (
    id         INTEGER PRIMARY KEY,
    chat_id    TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    data       TEXT    NOT NULL
);

-- Temporary: an Instapay request reminding a group to pay someone. Deleted when closed.
CREATE TABLE IF NOT EXISTS requests (
    id      INTEGER PRIMARY KEY,
    chat_id TEXT    NOT NULL,
    data    TEXT    NOT NULL
);

-- Permanent.
CREATE TABLE IF NOT EXISTS restaurants (
    key  TEXT PRIMARY KEY,
    name TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS items (
    restaurant TEXT NOT NULL,
    key        TEXT NOT NULL,
    name       TEXT NOT NULL,
    PRIMARY KEY (restaurant, key)
);

CREATE TABLE IF NOT EXISTS aliases (
    restaurant TEXT NOT NULL,
    phrase     TEXT NOT NULL,
    item       TEXT NOT NULL,
    PRIMARY KEY (restaurant, phrase)
);

CREATE TABLE IF NOT EXISTS name_links (
    chat_id    TEXT NOT NULL,
    name       TEXT NOT NULL,
    account_id TEXT NOT NULL,
    PRIMARY KEY (chat_id, name)
);

-- Per chat: a person's InstaPay payment link (ipn.eg), shown when they are owed money.
-- Replaced when they send a new one; deleted when they say "forget my link".
CREATE TABLE IF NOT EXISTS pay_links (
    chat_id    TEXT    NOT NULL,
    account_id TEXT    NOT NULL,
    link       TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (chat_id, account_id)
);

-- Groups the bot has introduced itself in, so it does so only once.
CREATE TABLE IF NOT EXISTS introduced (
    chat_id TEXT PRIMARY KEY,
    at      INTEGER NOT NULL
);

-- Per person: which ordering tips the bot sent them privately, so each is sent once.
CREATE TABLE IF NOT EXISTS tips (
    account_id TEXT    NOT NULL,
    tip        TEXT    NOT NULL,
    at         INTEGER NOT NULL,
    PRIMARY KEY (account_id, tip)
);

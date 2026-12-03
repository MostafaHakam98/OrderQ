-- Temporary: deleted by the bot one week after opening, once nobody owes anything.
CREATE TABLE IF NOT EXISTS orders (
    id         INTEGER PRIMARY KEY,
    chat_id    TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    data       TEXT    NOT NULL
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

-- How long orders from a restaurant usually stay open (moving average), to close stale ones.
CREATE TABLE IF NOT EXISTS restaurant_stats (
    restaurant   TEXT PRIMARY KEY,
    open_minutes REAL NOT NULL
);

CREATE TABLE IF NOT EXISTS name_links (
    chat_id    TEXT NOT NULL,
    name       TEXT NOT NULL,
    account_id TEXT NOT NULL,
    PRIMARY KEY (chat_id, name)
);

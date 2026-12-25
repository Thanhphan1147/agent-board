-- All application SQL lives here; sqlc generates ../boarddb from it.
-- (The two sqlite_master inspection queries cannot be analyzed by sqlc and
-- live in ../board.go.)

-- name: SeedAccount :exec
INSERT OR IGNORE INTO accounts (id, created_at) VALUES (?, ?);

-- name: Accounts :many
SELECT id FROM accounts ORDER BY rowid;

-- name: AccountExists :one
SELECT count(*) FROM accounts WHERE id = ?;

-- name: CreateMessage :one
INSERT INTO messages (sender_id, body, created_at)
VALUES (?, ?, ?)
RETURNING id, sender_id, body, created_at;

-- name: LastMessages :many
SELECT id, sender_id, body, created_at
FROM messages
ORDER BY id DESC
LIMIT ?;

-- name: CountMessages :one
SELECT count(*) FROM messages;

-- name: MessagesPage :many
-- One page of the feed, newest first: offset counts back from the newest message.
SELECT id, sender_id, body, created_at
FROM messages
ORDER BY id DESC
LIMIT ? OFFSET ?;

-- name: LatestMessageTime :one
SELECT created_at FROM messages ORDER BY id DESC LIMIT 1;

// Package store is the SQLite archive: messages, deduplicated image blobs, and the sync boundary.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY,
  chat_id INTEGER NOT NULL,
  message_id INTEGER NOT NULL,
  date_unix INTEGER NOT NULL,
  author_id INTEGER NOT NULL DEFAULT 0,
  author_name TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  reply_to_message_id INTEGER,
  grouped_id INTEGER,
  kind TEXT NOT NULL,
  service_action TEXT NOT NULL DEFAULT '',
  UNIQUE (chat_id, message_id)
);
CREATE INDEX IF NOT EXISTS idx_messages_chrono ON messages(date_unix, message_id);

CREATE TABLE IF NOT EXISTS media (
  id INTEGER PRIMARY KEY,
  sha256 TEXT NOT NULL UNIQUE,
  mime TEXT NOT NULL,
  size INTEGER NOT NULL,
  bytes BLOB NOT NULL,
  thumb BLOB,
  thumb_mime TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS attachments (
  id INTEGER PRIMARY KEY,
  message_row_id INTEGER NOT NULL REFERENCES messages(id),
  media_id INTEGER REFERENCES media(id),
  kind TEXT NOT NULL,
  file_name TEXT NOT NULL DEFAULT '',
  mime TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0,
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  absent INTEGER NOT NULL DEFAULT 0,
  absent_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_attachments_message ON attachments(message_row_id);

CREATE TABLE IF NOT EXISTS runs (
  id INTEGER PRIMARY KEY,
  started_unix INTEGER NOT NULL,
  finished_unix INTEGER,
  status TEXT NOT NULL CHECK (status IN ('running', 'ok', 'fail')),
  found INTEGER NOT NULL DEFAULT 0,
  added INTEGER NOT NULL DEFAULT 0,
  error TEXT
);

CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

const messageCols = `id, chat_id, message_id, date_unix, author_id, author_name, text, reply_to_message_id, grouped_id, kind, service_action`

const attachmentCols = `id, message_row_id, media_id, kind, file_name, mime, size, width, height, absent, absent_reason`

const (
	metaSyncBoundary    = "sync_boundary_id"
	metaHistoryComplete = "history_complete"
)

// Message is one archived Telegram message. Text may be empty.
type Message struct {
	ID               int64
	ChatID           int64
	MessageID        int64
	DateUnix         int64
	AuthorID         int64
	AuthorName       string
	Text             string
	ReplyToMessageID *int64
	GroupedID        *int64
	Kind             string
	ServiceAction    string
	Attachments      []Attachment
}

// Attachment is a photo, an image sent as a document, or another file.
// Image bytes live in Media when MediaID is set. Identical files share one media row.
type Attachment struct {
	ID           int64
	MessageRowID int64
	MediaID      *int64
	Kind         string
	FileName     string
	Mime         string
	Size         int64
	Width        int
	Height       int
	Absent       bool
	AbsentReason string
	// Description is copied from the shared media row. Empty means not described yet.
	Description string
}

// Incoming is a message to insert or merge by chat id and message id.
type Incoming struct {
	ChatID           int64
	MessageID        int64
	DateUnix         int64
	AuthorID         int64
	AuthorName       string
	Text             string
	ReplyToMessageID *int64
	GroupedID        *int64
	Kind             string
	ServiceAction    string
	Attachments      []IncomingAttachment
}

// IncomingAttachment is metadata plus optional image bytes.
// Bytes are stored once per sha256. Absent records a file the export did not include
// or that was not on disk. A later upsert with bytes attaches them to the same message.
type IncomingAttachment struct {
	Kind         string
	FileName     string
	Mime         string
	Size         int64
	Width        int
	Height       int
	Absent       bool
	AbsentReason string
	Bytes        []byte
	Thumb        []byte
	ThumbMime    string
}

// UpsertResult describes hard dedup on chat id + message id.
type UpsertResult struct {
	Message  Message
	Created  bool
	Attached int
}

// Run is one sync or import attempt recorded for the status page.
type Run struct {
	ID           int64
	StartedUnix  int64
	FinishedUnix *int64
	Status       string
	Found        int
	Added        int
	Error        string
}

// Counts is the archive summary. It does not include message text.
type Counts struct {
	Messages int
	Media    int
	Absent   int
}

// SyncState is the successful-sync boundary.
// HistoryComplete is set only after a walk that reached the start of the chat
// (or overlapped the previous boundary) without a failed read or image download.
// Boundary is the newest message id covered by that walk.
type SyncState struct {
	Boundary        int64
	HistoryComplete bool
}

// Store is a single-connection SQLite database.
type Store struct {
	db *sql.DB
}

// Open creates the file and schema. Paths are cleaned; parent directories are created.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("db_path пуст")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + abs + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

const schemaVersion = 2

// migrate brings a v0.1.0 database (user_version 1, media without description)
// up to the current schema. Messages and image bytes are left in place.
// A database newer than this program is refused so it is not rewritten.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("база новее этой программы (user_version %d)", version)
	}
	if version < schemaVersion {
		var has int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('media') WHERE name = 'description'`).Scan(&has); err != nil {
			return err
		}
		if has == 0 {
			if _, err := db.Exec(`ALTER TABLE media ADD COLUMN description TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("миграция описаний: %w", err)
			}
		}
		if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// Upsert inserts a message or refreshes the existing chat_id + message_id row.
// Empty text is stored. Image bytes are deduplicated by sha256.
// If the row already exists without its image and Bytes is present, the image is attached.
// An absent flag does not remove an image that is already stored.
func (s *Store) Upsert(ctx context.Context, in Incoming) (UpsertResult, error) {
	if in.ChatID == 0 || in.MessageID <= 0 {
		return UpsertResult{}, fmt.Errorf("нужны chat_id и положительный message_id")
	}
	if strings.TrimSpace(in.Kind) == "" {
		in.Kind = "message"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UpsertResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	rowID, created, err := upsertMessage(ctx, tx, in)
	if err != nil {
		return UpsertResult{}, err
	}
	attached, err := mergeAttachments(ctx, tx, rowID, in.Attachments)
	if err != nil {
		return UpsertResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return UpsertResult{}, err
	}
	msg, err := s.get(ctx, rowID)
	if err != nil {
		return UpsertResult{}, err
	}
	return UpsertResult{Message: msg, Created: created, Attached: attached}, nil
}

func upsertMessage(ctx context.Context, tx *sql.Tx, in Incoming) (int64, bool, error) {
	var id int64
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM messages WHERE chat_id = ? AND message_id = ?`,
		in.ChatID, in.MessageID).Scan(&id)
	if err == nil {
		_, err = tx.ExecContext(ctx, `
UPDATE messages
SET date_unix = ?, author_id = ?, author_name = ?, text = ?,
    reply_to_message_id = ?, grouped_id = ?, kind = ?, service_action = ?
WHERE id = ?`,
			in.DateUnix, in.AuthorID, in.AuthorName, in.Text,
			nullInt(in.ReplyToMessageID), nullInt(in.GroupedID), in.Kind, in.ServiceAction, id)
		return id, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO messages (
  chat_id, message_id, date_unix, author_id, author_name, text,
  reply_to_message_id, grouped_id, kind, service_action
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.ChatID, in.MessageID, in.DateUnix, in.AuthorID, in.AuthorName, in.Text,
		nullInt(in.ReplyToMessageID), nullInt(in.GroupedID), in.Kind, in.ServiceAction)
	if err != nil {
		return 0, false, err
	}
	id, err = res.LastInsertId()
	return id, true, err
}

func mergeAttachments(ctx context.Context, tx *sql.Tx, messageRowID int64, incoming []IncomingAttachment) (int, error) {
	existing, err := listAttachments(ctx, tx, messageRowID)
	if err != nil {
		return 0, err
	}
	used := make([]bool, len(existing))
	attached := 0
	for _, item := range incoming {
		idx := -1
		for i, have := range existing {
			if used[i] || have.Kind != item.Kind {
				continue
			}
			idx = i
			break
		}
		if idx == -1 {
			n, err := insertAttachment(ctx, tx, messageRowID, item)
			if err != nil {
				return 0, err
			}
			attached += n
			continue
		}
		used[idx] = true
		n, err := fillAttachment(ctx, tx, existing[idx], item)
		if err != nil {
			return 0, err
		}
		attached += n
	}
	return attached, nil
}

func insertAttachment(ctx context.Context, tx *sql.Tx, messageRowID int64, item IncomingAttachment) (int, error) {
	var mediaID any
	attached := 0
	if len(item.Bytes) > 0 {
		id, err := putMedia(ctx, tx, item)
		if err != nil {
			return 0, err
		}
		mediaID = id
		attached = 1
		item.Absent = false
		item.AbsentReason = ""
		item.Size = int64(len(item.Bytes))
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO attachments (
  message_row_id, media_id, kind, file_name, mime, size, width, height, absent, absent_reason
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		messageRowID, mediaID, item.Kind, item.FileName, item.Mime, itemSize(item),
		item.Width, item.Height, boolInt(item.Absent), item.AbsentReason)
	return attached, err
}

func fillAttachment(ctx context.Context, tx *sql.Tx, have Attachment, item IncomingAttachment) (int, error) {
	if have.MediaID != nil {
		return 0, nil
	}
	if len(item.Bytes) == 0 {
		if item.Absent && !have.Absent {
			_, err := tx.ExecContext(ctx,
				`UPDATE attachments SET absent = 1, absent_reason = ?, file_name = CASE WHEN ? != '' THEN ? ELSE file_name END WHERE id = ?`,
				item.AbsentReason, item.FileName, item.FileName, have.ID)
			return 0, err
		}
		return 0, nil
	}
	mediaID, err := putMedia(ctx, tx, item)
	if err != nil {
		return 0, err
	}
	mime := item.Mime
	if mime == "" {
		mime = have.Mime
	}
	name := item.FileName
	if name == "" {
		name = have.FileName
	}
	_, err = tx.ExecContext(ctx, `
UPDATE attachments
SET media_id = ?, mime = ?, size = ?, width = ?, height = ?, file_name = ?,
    absent = 0, absent_reason = ''
WHERE id = ?`,
		mediaID, mime, len(item.Bytes), pickPos(item.Width, have.Width), pickPos(item.Height, have.Height), name, have.ID)
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func putMedia(ctx context.Context, tx *sql.Tx, item IncomingAttachment) (int64, error) {
	sum := sha256.Sum256(item.Bytes)
	hash := hex.EncodeToString(sum[:])
	mime := item.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	var id int64
	var thumbLen int
	err := tx.QueryRowContext(ctx, `SELECT id, COALESCE(length(thumb), 0) FROM media WHERE sha256 = ?`, hash).Scan(&id, &thumbLen)
	if err == nil {
		if thumbLen == 0 && len(item.Thumb) > 0 {
			_, err = tx.ExecContext(ctx, `UPDATE media SET thumb = ?, thumb_mime = ? WHERE id = ?`, item.Thumb, item.ThumbMime, id)
		}
		return id, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var thumb any
	if len(item.Thumb) > 0 {
		thumb = item.Thumb
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO media (sha256, mime, size, bytes, thumb, thumb_mime)
VALUES (?, ?, ?, ?, ?, ?)`,
		hash, mime, len(item.Bytes), item.Bytes, thumb, item.ThumbMime)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func itemSize(item IncomingAttachment) int64 {
	if len(item.Bytes) > 0 {
		return int64(len(item.Bytes))
	}
	if item.Size > 0 {
		return item.Size
	}
	return 0
}

func pickPos(next, prev int) int {
	if next > 0 {
		return next
	}
	return prev
}

// ListMessages returns messages in chronological order (oldest first).
func (s *Store) ListMessages(ctx context.Context, limit, offset int) ([]Message, int, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT `+messageCols+`
FROM messages
ORDER BY date_unix ASC, message_id ASC
LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		msg, err := scanMessage(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == 0 {
		return []Message{}, total, nil
	}
	ids := make([]any, len(out))
	index := map[int64]int{}
	marks := make([]string, len(out))
	for i, msg := range out {
		ids[i] = msg.ID
		index[msg.ID] = i
		marks[i] = "?"
		out[i].Attachments = []Attachment{}
	}
	query := `SELECT ` + attachmentCols + ` FROM attachments WHERE message_row_id IN (` + strings.Join(marks, ",") + `) ORDER BY id ASC`
	arows, err := s.db.QueryContext(ctx, query, ids...)
	if err != nil {
		return nil, 0, err
	}
	defer arows.Close()
	for arows.Next() {
		att, err := scanAttachment(arows)
		if err != nil {
			return nil, 0, err
		}
		i, ok := index[att.MessageRowID]
		if !ok {
			continue
		}
		out[i].Attachments = append(out[i].Attachments, att)
	}
	if err := arows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.fillDescriptions(ctx, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// Media returns the original bytes of one stored file.
func (s *Store) Media(ctx context.Context, id int64) (string, []byte, error) {
	var mime string
	var body []byte
	err := s.db.QueryRowContext(ctx, `SELECT mime, bytes FROM media WHERE id = ?`, id).Scan(&mime, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	return mime, body, err
}

// ImageBytes returns the original file and its thumbnail.
// Thumb is nil when the row has none. A missing id returns ErrNotFound.
func (s *Store) ImageBytes(ctx context.Context, id int64) (mime string, body, thumb []byte, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT mime, bytes, thumb FROM media WHERE id = ?`, id).Scan(&mime, &body, &thumb)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil, ErrNotFound
	}
	return mime, body, thumb, err
}

// ErrNotFound is returned when a media id does not exist.
var ErrNotFound = errors.New("не найдено")

// UndescribedImageIDs lists image blobs that do not yet have a description.
// Non-images, including SVG, are skipped. Order is stable by id.
func (s *Store) UndescribedImageIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id FROM media
WHERE TRIM(description) = ''
  AND lower(mime) LIKE 'image/%'
  AND lower(mime) NOT LIKE 'image/svg%'
ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// MediaDescription reads the stored description. An empty string means none yet.
func (s *Store) MediaDescription(ctx context.Context, id int64) (string, error) {
	var desc string
	err := s.db.QueryRowContext(ctx, `SELECT description FROM media WHERE id = ?`, id).Scan(&desc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return desc, err
}

// SetImageDescription stores text for one image only when it has none.
// A second call does not replace an existing description. Empty text is ignored.
func (s *Store) SetImageDescription(ctx context.Context, id int64, description string) (bool, error) {
	description = strings.TrimSpace(description)
	if id <= 0 || description == "" {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE media SET description = ?
WHERE id = ? AND TRIM(description) = ''`, description, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Counts summarizes the archive without reading message text.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.db.QueryRowContext(ctx, `
SELECT
  (SELECT COUNT(*) FROM messages),
  (SELECT COUNT(*) FROM media),
  (SELECT COUNT(*) FROM attachments WHERE absent = 1)`).Scan(&c.Messages, &c.Media, &c.Absent)
	return c, err
}

// SyncState reads the successful-sync boundary.
func (s *Store) SyncState(ctx context.Context) (SyncState, error) {
	raw, ok, err := s.Meta(ctx, metaSyncBoundary)
	if err != nil {
		return SyncState{}, err
	}
	var state SyncState
	if ok && raw != "" {
		var n int64
		_, err := fmt.Sscan(raw, &n)
		if err != nil {
			return SyncState{}, err
		}
		state.Boundary = n
	}
	done, _, err := s.Meta(ctx, metaHistoryComplete)
	if err != nil {
		return SyncState{}, err
	}
	state.HistoryComplete = done == "1"
	return state, nil
}

// CommitSync records a finished walk. Call it only after history and image
// downloads completed. A failed or partial walk must leave the previous values.
func (s *Store) CommitSync(ctx context.Context, boundary int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaSyncBoundary, fmt.Sprintf("%d", boundary)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO meta (key, value) VALUES (?, '1')
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaHistoryComplete); err != nil {
		return err
	}
	return tx.Commit()
}

// Meta reads one meta value.
func (s *Store) Meta(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

// SetMeta writes one meta value.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// StartRun opens a run row.
func (s *Store) StartRun(ctx context.Context, started time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO runs (started_unix, status) VALUES (?, 'running')`, started.Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishRun closes a run row.
func (s *Store) FinishRun(ctx context.Context, id int64, finished time.Time, status string, found, added int, errText string) (Run, error) {
	if status != "ok" && status != "fail" {
		return Run{}, fmt.Errorf("статус запуска %q", status)
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE runs SET finished_unix = ?, status = ?, found = ?, added = ?, error = ?
WHERE id = ?`, finished.Unix(), status, found, added, nullString(errText), id)
	if err != nil {
		return Run{}, err
	}
	return s.runByID(ctx, id)
}

// LastRun returns the newest run, if any.
func (s *Store) LastRun(ctx context.Context) (Run, bool, error) {
	row, err := scanRun(s.db.QueryRowContext(ctx, `
SELECT id, started_unix, finished_unix, status, found, added, error
FROM runs ORDER BY id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	return row, err == nil, err
}

func (s *Store) runByID(ctx context.Context, id int64) (Run, error) {
	return scanRun(s.db.QueryRowContext(ctx, `
SELECT id, started_unix, finished_unix, status, found, added, error
FROM runs WHERE id = ?`, id))
}

func (s *Store) get(ctx context.Context, id int64) (Message, error) {
	msg, err := scanMessage(s.db.QueryRowContext(ctx, `SELECT `+messageCols+` FROM messages WHERE id = ?`, id))
	if err != nil {
		return Message{}, err
	}
	atts, err := listAttachments(ctx, s.db, id)
	if err != nil {
		return Message{}, err
	}
	msg.Attachments = atts
	msgs := []Message{msg}
	if err := s.fillDescriptions(ctx, msgs); err != nil {
		return Message{}, err
	}
	return msgs[0], nil
}

func (s *Store) fillDescriptions(ctx context.Context, msgs []Message) error {
	var ids []any
	marks := make([]string, 0)
	type ref struct{ mi, ai int }
	index := map[int64][]ref{}
	for mi := range msgs {
		for ai := range msgs[mi].Attachments {
			if msgs[mi].Attachments[ai].MediaID == nil {
				continue
			}
			id := *msgs[mi].Attachments[ai].MediaID
			if _, ok := index[id]; !ok {
				ids = append(ids, id)
				marks = append(marks, "?")
			}
			index[id] = append(index[id], ref{mi, ai})
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, description FROM media WHERE id IN (`+strings.Join(marks, ",")+`)`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var desc string
		if err := rows.Scan(&id, &desc); err != nil {
			return err
		}
		for _, r := range index[id] {
			msgs[r.mi].Attachments[r.ai].Description = desc
		}
	}
	return rows.Err()
}

type attQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listAttachments(ctx context.Context, q attQuerier, messageRowID int64) ([]Attachment, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+attachmentCols+` FROM attachments WHERE message_row_id = ? ORDER BY id ASC`, messageRowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		att, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, att)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanMessage(sc scanner) (Message, error) {
	var msg Message
	var reply, grouped sql.NullInt64
	err := sc.Scan(
		&msg.ID, &msg.ChatID, &msg.MessageID, &msg.DateUnix, &msg.AuthorID, &msg.AuthorName, &msg.Text,
		&reply, &grouped, &msg.Kind, &msg.ServiceAction,
	)
	if err != nil {
		return Message{}, err
	}
	if reply.Valid {
		v := reply.Int64
		msg.ReplyToMessageID = &v
	}
	if grouped.Valid {
		v := grouped.Int64
		msg.GroupedID = &v
	}
	return msg, nil
}

func scanAttachment(sc scanner) (Attachment, error) {
	var att Attachment
	var media sql.NullInt64
	var absent int
	err := sc.Scan(
		&att.ID, &att.MessageRowID, &media, &att.Kind, &att.FileName, &att.Mime,
		&att.Size, &att.Width, &att.Height, &absent, &att.AbsentReason,
	)
	if err != nil {
		return Attachment{}, err
	}
	if media.Valid {
		v := media.Int64
		att.MediaID = &v
	}
	att.Absent = absent != 0
	return att, nil
}

func scanRun(sc scanner) (Run, error) {
	var run Run
	var finished sql.NullInt64
	var errText sql.NullString
	err := sc.Scan(&run.ID, &run.StartedUnix, &finished, &run.Status, &run.Found, &run.Added, &errText)
	if err != nil {
		return Run{}, err
	}
	if finished.Valid {
		v := finished.Int64
		run.FinishedUnix = &v
	}
	if errText.Valid {
		run.Error = errText.String
	}
	return run, nil
}

func nullInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

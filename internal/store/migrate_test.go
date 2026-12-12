package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// v1Schema is the published v0.1.0 database: user_version 1 and no description column.
const v1Schema = `
CREATE TABLE messages (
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
CREATE INDEX idx_messages_chrono ON messages(date_unix, message_id);
CREATE TABLE media (
  id INTEGER PRIMARY KEY,
  sha256 TEXT NOT NULL UNIQUE,
  mime TEXT NOT NULL,
  size INTEGER NOT NULL,
  bytes BLOB NOT NULL,
  thumb BLOB,
  thumb_mime TEXT NOT NULL DEFAULT ''
);
CREATE TABLE attachments (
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
CREATE INDEX idx_attachments_message ON attachments(message_row_id);
CREATE TABLE runs (
  id INTEGER PRIMARY KEY,
  started_unix INTEGER NOT NULL,
  finished_unix INTEGER,
  status TEXT NOT NULL CHECK (status IN ('running', 'ok', 'fail')),
  found INTEGER NOT NULL DEFAULT 0,
  added INTEGER NOT NULL DEFAULT 0,
  error TEXT
);
CREATE TABLE meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

func TestMigrateV1KeepsMessagesAndImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eugene.sqlite")
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	thumb := []byte{1, 2, 3, 4}
	createV1(t, path, jpeg, thumb)

	st := openPath(t, path)
	ctx := context.Background()
	if version(t, st) != schemaVersion {
		t.Fatalf("version %d", version(t, st))
	}
	msgs, total, err := st.ListMessages(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(msgs) != 2 {
		t.Fatalf("messages %d %+v", total, msgs)
	}
	if msgs[0].Text != "не потерять" || msgs[0].MessageID != 7 || len(msgs[0].Attachments) != 1 {
		t.Fatalf("photo message %+v", msgs[0])
	}
	att := msgs[0].Attachments[0]
	if att.MediaID == nil || att.Description != "" || att.Kind != "photo" {
		t.Fatalf("attachment %+v", att)
	}
	if msgs[1].Text != "только текст" || len(msgs[1].Attachments) != 0 {
		t.Fatalf("text message %+v", msgs[1])
	}
	mime, body, err := st.Media(ctx, *att.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/jpeg" || string(body) != string(jpeg) {
		t.Fatalf("blob %s %q", mime, body)
	}
	var gotThumb []byte
	if err := st.db.QueryRow(`SELECT thumb FROM media WHERE id = ?`, *att.MediaID).Scan(&gotThumb); err != nil {
		t.Fatal(err)
	}
	if string(gotThumb) != string(thumb) {
		t.Fatalf("thumb %q", gotThumb)
	}
	state, err := st.SyncState(ctx)
	if err != nil || state.Boundary != 7 {
		t.Fatalf("boundary %+v %v", state, err)
	}
	ok, err := st.SetImageDescription(ctx, *att.MediaID, "тетрадь")
	if err != nil || !ok {
		t.Fatalf("set %v %v", ok, err)
	}
	again, err := st.SetImageDescription(ctx, *att.MediaID, "другое")
	if err != nil || again {
		t.Fatalf("overwrite %v %v", again, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if version(t, reopened) != schemaVersion {
		t.Fatalf("reopen version %d", version(t, reopened))
	}
	msgs, total, err = reopened.ListMessages(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || msgs[0].Text != "не потерять" || msgs[0].Attachments[0].Description != "тетрадь" {
		t.Fatalf("after reopen %+v", msgs)
	}
	mime, body, err = reopened.Media(ctx, *msgs[0].Attachments[0].MediaID)
	if err != nil || mime != "image/jpeg" || string(body) != string(jpeg) {
		t.Fatalf("blob after reopen %s %q %v", mime, body, err)
	}
	ids, err := reopened.UndescribedImageIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Fatalf("described image listed again %v", ids)
	}
}

func TestFreshDatabaseIsCurrentVersion(t *testing.T) {
	st := openPath(t, filepath.Join(t.TempDir(), "eugene.sqlite"))
	if version(t, st) != schemaVersion {
		t.Fatalf("version %d", version(t, st))
	}
	var has int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('media') WHERE name = 'description'`).Scan(&has); err != nil || has != 1 {
		t.Fatalf("column %d %v", has, err)
	}
}

func TestNewerDatabaseIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eugene.sqlite")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(v1Schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (chat_id, message_id, date_unix, text, kind) VALUES (1, 1, 10, 'сохранить', 'message')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("newer database should be refused")
	}
	db, err = sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var text string
	var userVersion int
	if err := db.QueryRow(`SELECT text FROM messages WHERE message_id = 1`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if text != "сохранить" {
		t.Fatalf("text %q", text)
	}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil || userVersion != 3 {
		t.Fatalf("version %d %v", userVersion, err)
	}
}

func createV1(t *testing.T, path string, jpeg, thumb []byte) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(v1Schema); err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec(`INSERT INTO messages (chat_id, message_id, date_unix, author_id, author_name, text, kind) VALUES (424242, 7, 100, 3, 'Tutor', 'не потерять', 'message')`)
	if err != nil {
		t.Fatal(err)
	}
	messageID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	res, err = db.Exec(`INSERT INTO media (sha256, mime, size, bytes, thumb, thumb_mime) VALUES ('abc', 'image/jpeg', ?, ?, ?, 'image/jpeg')`, len(jpeg), jpeg, thumb)
	if err != nil {
		t.Fatal(err)
	}
	mediaID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO attachments (message_row_id, media_id, kind, file_name, mime, size, width, height) VALUES (?, ?, 'photo', 'a.jpg', 'image/jpeg', ?, 2, 2)`, messageID, mediaID, len(jpeg)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages (chat_id, message_id, date_unix, author_name, text, kind) VALUES (424242, 8, 110, 'Tutor', 'только текст', 'message')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta (key, value) VALUES ('sync_boundary_id', '7')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
}

func openPath(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func version(t *testing.T, st *Store) int {
	t.Helper()
	var v int
	if err := st.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

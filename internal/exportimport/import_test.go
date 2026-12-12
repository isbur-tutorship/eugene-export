package exportimport

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/isbur-tutorship/eugene-export/internal/store"
)

const sampleJSON = `{
  "name": "lesson",
  "type": "personal_chat",
  "id": 424242,
  "messages": [
    {
      "id": 1,
      "type": "message",
      "date_unixtime": "100",
      "from": "Tutor",
      "from_id": "user7",
      "text": "hello"
    },
    {
      "id": 2,
      "type": "message",
      "date_unixtime": "110",
      "from": "Tutor",
      "from_id": "user7",
      "reply_to_message_id": 1,
      "text": ["see ", {"type": "link", "text": "https://example.com/a"}]
    },
    {
      "id": 3,
      "type": "message",
      "date_unixtime": "120",
      "from": "Tutor",
      "from_id": "user7",
      "photo": "photos/a.jpg",
      "photo_file_size": 4,
      "width": 8,
      "height": 6,
      "text": ""
    },
    {
      "id": 5,
      "type": "message",
      "date_unixtime": "130",
      "from": "Tutor",
      "from_id": "user7",
      "photo": "photos/a.jpg",
      "text": "same file"
    },
    {
      "id": 4,
      "type": "message",
      "date_unixtime": "140",
      "from": "Tutor",
      "from_id": "user7",
      "file": "(File not included. Change data exporting settings to download.)",
      "file_name": "AnimatedSticker.tgs",
      "media_type": "sticker",
      "mime_type": "application/x-tgsticker",
      "text": ""
    }
  ]
}`

func TestImportDedupAndLaterImage(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "result.json"), []byte(sampleJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	ctx := context.Background()

	first, err := ImportDir(ctx, st, 424242, root)
	if err != nil {
		t.Fatal(err)
	}
	if first.Seen != 5 || first.Added != 5 || first.Attached != 0 {
		t.Fatalf("first %+v", first)
	}
	msgs, total, err := st.ListMessages(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 5 {
		t.Fatal(total)
	}
	byID := map[int64]store.Message{}
	for _, msg := range msgs {
		byID[msg.MessageID] = msg
	}
	if byID[1].Text != "hello" || byID[2].Text != "see https://example.com/a" {
		t.Fatalf("text %+v %+v", byID[1].Text, byID[2].Text)
	}
	if byID[2].ReplyToMessageID == nil || *byID[2].ReplyToMessageID != 1 {
		t.Fatal("reply")
	}
	if byID[3].Text != "" || len(byID[3].Attachments) != 1 || !byID[3].Attachments[0].Absent || byID[3].Attachments[0].AbsentReason != ReasonMissing {
		t.Fatalf("missing photo %+v", byID[3])
	}
	if byID[4].Attachments[0].AbsentReason != ReasonNotIncluded || byID[4].Attachments[0].Kind != "sticker" {
		t.Fatalf("sticker %+v", byID[4].Attachments)
	}

	if err := os.MkdirAll(filepath.Join(root, "photos"), 0o755); err != nil {
		t.Fatal(err)
	}
	jpeg := []byte{0xff, 0xd8, 0xff, 0x00, 'a'}
	if err := os.WriteFile(filepath.Join(root, "photos", "a.jpg"), jpeg, 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := ImportDir(ctx, st, 424242, root)
	if err != nil {
		t.Fatal(err)
	}
	if second.Added != 0 || second.Attached != 2 {
		t.Fatalf("second %+v", second)
	}
	counts, err := st.Counts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Messages != 5 || counts.Media != 1 {
		t.Fatalf("dedup counts %+v", counts)
	}
	msgs, _, err = st.ListMessages(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	for _, msg := range msgs {
		if msg.MessageID != 3 && msg.MessageID != 5 {
			continue
		}
		if len(msg.Attachments) != 1 || msg.Attachments[0].MediaID == nil || msg.Attachments[0].Absent {
			t.Fatalf("not attached %+v", msg)
		}
		if mediaID == 0 {
			mediaID = *msg.Attachments[0].MediaID
		} else if *msg.Attachments[0].MediaID != mediaID {
			t.Fatal("identical files were stored twice")
		}
	}
	mime, body, err := st.Media(ctx, mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/jpeg" || string(body) != string(jpeg) {
		t.Fatalf("blob %s %q", mime, body)
	}

	third, err := ImportDir(ctx, st, 424242, root)
	if err != nil {
		t.Fatal(err)
	}
	if third.Added != 0 || third.Attached != 0 {
		t.Fatalf("third %+v", third)
	}
	counts, err = st.Counts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Messages != 5 || counts.Media != 1 {
		t.Fatalf("after reimport %+v", counts)
	}
}

func TestImportZipAndChatMismatch(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "ChatExport")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "result.json"), []byte(sampleJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(dir, "export.zip")
	if err := writeZip(zipPath, folder, dir); err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	if _, err := ImportPath(context.Background(), st, 999, zipPath); err == nil {
		t.Fatal("mismatch should fail")
	}
	report, err := ImportPath(context.Background(), st, 424242, zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if report.Added != 5 || report.ChatID != 424242 {
		t.Fatalf("%+v", report)
	}
}

func TestZipSlipRejected(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "bad.zip")
	file, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(file)
	w, err := zw.Create("../result.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(`{"id":1,"messages":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractZip(zipPath, filepath.Join(dir, "out")); err == nil {
		t.Fatal("zip slip")
	}
}

func writeZip(zipPath, folder, base string) error {
	file, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer file.Close()
	zw := zip.NewWriter(file)
	defer zw.Close()
	return filepath.Walk(folder, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	})
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "archive.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

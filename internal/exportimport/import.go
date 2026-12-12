package exportimport

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/isbur-tutorship/eugene-export/internal/store"
)

// Report is the outcome of one import. It does not include message text.
type Report struct {
	ChatID         int64 `json:"chat_id"`
	Seen           int   `json:"seen"`
	Added          int   `json:"added"`
	Attached       int   `json:"attached"`
	Absent         int   `json:"absent"`
	Described      int   `json:"described,omitempty"`
	DescribeFailed int   `json:"describe_failed,omitempty"`
	// TouchedMedia lists image rows written or already linked by this import.
	// It is not part of the HTTP payload. The caller describes only these rows.
	TouchedMedia []int64 `json:"-"`
}

// ImportPath reads a folder, a zip, or a result.json file into the archive.
// expectedChatID, when not zero, must match the id in result.json so a later
// Telegram sync deduplicates against the same chat.
func ImportPath(ctx context.Context, st *store.Store, expectedChatID int64, source string) (Report, error) {
	info, err := os.Stat(source)
	if err != nil {
		return Report{}, fmt.Errorf("импорт: %w", err)
	}
	if info.IsDir() {
		root := source
		if _, err := os.Stat(filepath.Join(source, "result.json")); err != nil {
			found, findErr := findResultDir(source)
			if findErr != nil {
				return Report{}, findErr
			}
			root = found
		}
		return ImportDir(ctx, st, expectedChatID, root)
	}
	lower := strings.ToLower(source)
	if strings.HasSuffix(lower, ".zip") {
		dir, err := os.MkdirTemp("", "eugene-export-")
		if err != nil {
			return Report{}, err
		}
		defer os.RemoveAll(dir)
		root, err := ExtractZip(source, dir)
		if err != nil {
			return Report{}, err
		}
		return ImportDir(ctx, st, expectedChatID, root)
	}
	if strings.EqualFold(filepath.Base(source), "result.json") {
		return ImportDir(ctx, st, expectedChatID, filepath.Dir(source))
	}
	return Report{}, fmt.Errorf("импорт: нужен каталог экспорта, result.json или zip")
}

// ImportDir reads root/result.json and the media paths next to it.
func ImportDir(ctx context.Context, st *store.Store, expectedChatID int64, root string) (Report, error) {
	data, err := os.ReadFile(filepath.Join(root, "result.json"))
	if err != nil {
		return Report{}, fmt.Errorf("result.json: %w", err)
	}
	doc, err := Parse(data)
	if err != nil {
		return Report{}, err
	}
	if expectedChatID != 0 && doc.ChatID != expectedChatID {
		return Report{}, fmt.Errorf("id чата в экспорте (%d) не совпадает с chat_id в конфиге (%d)", doc.ChatID, expectedChatID)
	}
	report := Report{ChatID: doc.ChatID, Seen: len(doc.Messages)}
	for _, msg := range doc.Messages {
		in := store.Incoming{
			ChatID:           doc.ChatID,
			MessageID:        msg.MessageID,
			DateUnix:         msg.DateUnix,
			AuthorID:         msg.AuthorID,
			AuthorName:       msg.AuthorName,
			Text:             msg.Text,
			ReplyToMessageID: msg.ReplyToMessageID,
			GroupedID:        msg.GroupedID,
			Kind:             msg.Type,
			ServiceAction:    msg.ServiceAction,
		}
		if in.Kind == "" {
			in.Kind = "message"
		}
		for _, att := range msg.Attachments {
			ready, body, thumb, err := ReadAttachment(root, att)
			if err != nil {
				return report, fmt.Errorf("сообщение %d: %w", msg.MessageID, err)
			}
			out := store.IncomingAttachment{
				Kind:         ready.Kind,
				FileName:     ready.FileName,
				Mime:         ready.Mime,
				Size:         ready.Size,
				Width:        ready.Width,
				Height:       ready.Height,
				Absent:       ready.Absent,
				AbsentReason: ready.AbsentReason,
				Bytes:        body,
				Thumb:        thumb,
			}
			if len(thumb) > 0 {
				out.ThumbMime = "image/jpeg"
			}
			if ready.Absent {
				report.Absent++
			}
			in.Attachments = append(in.Attachments, out)
		}
		res, err := st.Upsert(ctx, in)
		if err != nil {
			return report, err
		}
		if res.Created {
			report.Added++
		}
		report.Attached += res.Attached
		for _, att := range res.Message.Attachments {
			if att.MediaID != nil {
				report.TouchedMedia = append(report.TouchedMedia, *att.MediaID)
			}
		}
	}
	return report, nil
}

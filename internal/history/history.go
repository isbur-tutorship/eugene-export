// Package history walks a chat from the newest message backward and stores every
// message. The sync boundary moves only after the walk finishes, including image downloads.
package history

import (
	"context"
	"fmt"

	"github.com/isbur-tutorship/eugene-export/internal/store"
)

// Item is one message from a history page. Text may be empty.
// Image bytes are either already in the attachment or loaded by Load.
// A failing Load aborts the walk and does not advance the sync boundary.
type Item struct {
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

// Attachment is one piece of media on a message.
type Attachment struct {
	Kind         string
	FileName     string
	Mime         string
	Size         int64
	Width        int
	Height       int
	Absent       bool
	AbsentReason string
	Image        bool
	Bytes        []byte
	Thumb        []byte
	ThumbMime    string
	// Load downloads an image. It is called only when Image is set, the file is
	// not marked absent, and Bytes is empty.
	Load func(ctx context.Context) (Blob, error)
}

// Blob is a downloaded image and an optional thumbnail.
type Blob struct {
	Bytes     []byte
	Mime      string
	Thumb     []byte
	ThumbMime string
}

// Pager returns one page of messages older than offsetID.
// offsetID 0 asks for the newest page. A short page (len < limit) means the
// beginning of the chat was reached. The implementation must not drop older
// messages by a time window; stopping early is the collector's job only when
// the previous successful boundary is overlapped.
type Pager interface {
	Page(ctx context.Context, offsetID int, limit int) ([]Item, error)
}

// Result counts one finished or failed walk. On error the boundary is unchanged.
type Result struct {
	Examined int
	Added    int
	Attached int
}

// Collect reads history until the chat begins or, on a later pass, until it
// overlaps the previous successful boundary. Every message is saved, including
// empty text and service messages. Image download errors and short reads return
// an error and leave the boundary where it was.
func Collect(ctx context.Context, st *store.Store, pageLimit int, pager Pager) (Result, error) {
	if pageLimit < 1 || pageLimit > 100 {
		pageLimit = 100
	}
	state, err := st.SyncState(ctx)
	if err != nil {
		return Result{}, err
	}
	var result Result
	var maxSeen int64
	offset := 0
	for page := 0; page < 100000; page++ {
		items, err := pager.Page(ctx, offset, pageLimit)
		if err != nil {
			return result, err
		}
		if len(items) == 0 {
			return finish(ctx, st, result, maxSeen, state.Boundary)
		}
		oldest := items[0].MessageID
		overlapped := false
		for _, item := range items {
			if item.MessageID <= 0 {
				return result, fmt.Errorf("история: сообщение без id")
			}
			if item.MessageID < oldest {
				oldest = item.MessageID
			}
			if item.MessageID > maxSeen {
				maxSeen = item.MessageID
			}
			if state.HistoryComplete && item.MessageID <= state.Boundary {
				overlapped = true
				continue
			}
			created, attached, err := save(ctx, st, item)
			if err != nil {
				return result, err
			}
			result.Examined++
			if created {
				result.Added++
			}
			result.Attached += attached
		}
		if state.HistoryComplete && overlapped {
			return finish(ctx, st, result, maxSeen, state.Boundary)
		}
		if len(items) < pageLimit {
			return finish(ctx, st, result, maxSeen, state.Boundary)
		}
		if offset != 0 && oldest >= int64(offset) {
			return result, fmt.Errorf("история не дочитана: страница не сдвинулась с %d", offset)
		}
		if oldest > int64(int(oldest)) {
			return result, fmt.Errorf("история не дочитана: id %d не помещается в offset", oldest)
		}
		next := int(oldest)
		if next == offset {
			return result, fmt.Errorf("история не дочитана: страница не сдвинулась с %d", offset)
		}
		offset = next
	}
	return result, fmt.Errorf("история не дочитана: слишком много страниц")
}

func finish(ctx context.Context, st *store.Store, result Result, maxSeen, previous int64) (Result, error) {
	if maxSeen < previous {
		maxSeen = previous
	}
	if err := st.CommitSync(ctx, maxSeen); err != nil {
		return result, err
	}
	return result, nil
}

func save(ctx context.Context, st *store.Store, item Item) (bool, int, error) {
	in := store.Incoming{
		ChatID:           item.ChatID,
		MessageID:        item.MessageID,
		DateUnix:         item.DateUnix,
		AuthorID:         item.AuthorID,
		AuthorName:       item.AuthorName,
		Text:             item.Text,
		ReplyToMessageID: item.ReplyToMessageID,
		GroupedID:        item.GroupedID,
		Kind:             item.Kind,
		ServiceAction:    item.ServiceAction,
	}
	for _, att := range item.Attachments {
		out := store.IncomingAttachment{
			Kind:         att.Kind,
			FileName:     att.FileName,
			Mime:         att.Mime,
			Size:         att.Size,
			Width:        att.Width,
			Height:       att.Height,
			Absent:       att.Absent,
			AbsentReason: att.AbsentReason,
			Bytes:        att.Bytes,
			Thumb:        att.Thumb,
			ThumbMime:    att.ThumbMime,
		}
		if att.Image && !att.Absent && len(out.Bytes) == 0 {
			if att.Load == nil {
				return false, 0, fmt.Errorf("сообщение %d: нет загрузчика изображения", item.MessageID)
			}
			blob, err := att.Load(ctx)
			if err != nil {
				return false, 0, fmt.Errorf("сообщение %d: не удалось скачать изображение: %w", item.MessageID, err)
			}
			if len(blob.Bytes) == 0 {
				return false, 0, fmt.Errorf("сообщение %d: пустое изображение", item.MessageID)
			}
			out.Bytes = blob.Bytes
			if blob.Mime != "" {
				out.Mime = blob.Mime
			}
			if len(blob.Thumb) > 0 {
				out.Thumb = blob.Thumb
				out.ThumbMime = blob.ThumbMime
			}
		}
		in.Attachments = append(in.Attachments, out)
	}
	res, err := st.Upsert(ctx, in)
	if err != nil {
		return false, 0, err
	}
	return res.Created, res.Attached, nil
}

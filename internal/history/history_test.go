package history

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/isbur-tutorship/eugene-export/internal/store"
)

func TestCollectKeepsEveryMessageIncludingEmptyText(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd8, 'o', 'l', 'd'}
	pager := &memPager{all: []Item{
		item(30, 1_700_000_000, "новое", nil),
		photoItem(20, 1_600_000_000, "", jpeg),
		serviceItem(10, 1_577_836_800),
		item(9, 1_450_000_000, "совсем старое", nil),
		item(8, 1_400_000_000, "ещё старше", nil),
	}}

	result, err := Collect(ctx, st, 2, pager)
	if err != nil {
		t.Fatal(err)
	}
	if result.Examined != 5 || result.Added != 5 || result.Attached != 1 {
		t.Fatalf("%+v", result)
	}
	if len(pager.calls) < 3 {
		t.Fatalf("pages %v", pager.calls)
	}
	state, err := st.SyncState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !state.HistoryComplete || state.Boundary != 30 {
		t.Fatalf("state %+v", state)
	}
	msgs, total, err := st.ListMessages(ctx, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 5 || len(msgs) != 5 {
		t.Fatalf("total %d len %d", total, len(msgs))
	}
	if msgs[0].MessageID != 8 || msgs[0].Text != "ещё старше" {
		t.Fatalf("oldest %+v", msgs[0])
	}
	var photo store.Message
	for _, msg := range msgs {
		if msg.MessageID == 20 {
			photo = msg
		}
	}
	if photo.Text != "" || photo.Kind != "message" {
		t.Fatalf("empty text dropped: %+v", photo)
	}
	if len(photo.Attachments) != 1 || photo.Attachments[0].MediaID == nil {
		t.Fatalf("photo %+v", photo.Attachments)
	}
	var service store.Message
	for _, msg := range msgs {
		if msg.Kind == "service" {
			service = msg
		}
	}
	if service.MessageID != 10 || service.ServiceAction != "HistoryClear" {
		t.Fatalf("service %+v", service)
	}

	pager.all = append([]Item{item(40, 1_800_000_000, "после границы", nil)}, pager.all...)
	pager.calls = nil
	again, err := Collect(ctx, st, 2, pager)
	if err != nil {
		t.Fatal(err)
	}
	if again.Added != 1 || again.Examined != 1 {
		t.Fatalf("incremental %+v", again)
	}
	if len(pager.calls) != 1 {
		t.Fatalf("later pass should stop at the boundary, calls %v", pager.calls)
	}
	state, err = st.SyncState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Boundary != 40 || !state.HistoryComplete {
		t.Fatalf("state %+v", state)
	}
	if _, total, err = st.ListMessages(ctx, 20, 0); err != nil || total != 6 {
		t.Fatalf("total %d %v", total, err)
	}
}

func TestInterruptedDownloadDoesNotAdvanceBoundary(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	pager := &memPager{all: []Item{
		item(3, 300, "текст", nil),
		photoItem(2, 200, "", nil),
		item(1, 100, "старое", nil),
	}}
	pager.failID = 2
	_, err := Collect(ctx, st, 10, pager)
	if err == nil {
		t.Fatal("expected download error")
	}
	state, err := st.SyncState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.HistoryComplete || state.Boundary != 0 {
		t.Fatalf("boundary moved: %+v", state)
	}
	msgs, total, err := st.ListMessages(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || msgs[0].MessageID != 3 {
		t.Fatalf("partial save %+v total %d", msgs, total)
	}

	pager.failID = 0
	pager.all[1] = photoItem(2, 200, "", []byte{0xff, 0xd8, 'o', 'k'})
	result, err := Collect(ctx, st, 10, pager)
	if err != nil {
		t.Fatal(err)
	}
	if result.Added != 2 || result.Attached != 1 {
		t.Fatalf("%+v", result)
	}
	state, err = st.SyncState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !state.HistoryComplete || state.Boundary != 3 {
		t.Fatalf("state %+v", state)
	}
	msgs, total, err = st.ListMessages(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatal(total)
	}
	for _, msg := range msgs {
		if msg.MessageID == 2 && msg.Text != "" {
			t.Fatalf("caption %q", msg.Text)
		}
		if msg.MessageID == 2 && (len(msg.Attachments) != 1 || msg.Attachments[0].MediaID == nil) {
			t.Fatalf("image not attached: %+v", msg.Attachments)
		}
	}
}

func TestShortReadDoesNotAdvanceBoundary(t *testing.T) {
	st := openStore(t)
	pager := &memPager{
		all:   []Item{item(5, 50, "один", nil), item(4, 40, "два", nil)},
		errOn: 4,
	}
	if _, err := Collect(context.Background(), st, 1, pager); err == nil {
		t.Fatal("expected read error")
	}
	state, err := st.SyncState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.HistoryComplete || state.Boundary != 0 {
		t.Fatalf("%+v", state)
	}
}

type memPager struct {
	all    []Item
	calls  []int
	failID int64
	errOn  int64
}

func (p *memPager) Page(ctx context.Context, offsetID int, limit int) ([]Item, error) {
	p.calls = append(p.calls, offsetID)
	var batch []Item
	for _, item := range p.all {
		if offsetID != 0 && item.MessageID >= int64(offsetID) {
			continue
		}
		if item.MessageID == p.errOn {
			return nil, errors.New("обрыв чтения")
		}
		copied := item
		if copied.MessageID == p.failID {
			copied.Attachments = append([]Attachment(nil), item.Attachments...)
			if len(copied.Attachments) > 0 {
				copied.Attachments[0].Bytes = nil
				copied.Attachments[0].Load = func(context.Context) (Blob, error) {
					return Blob{}, errors.New("обрыв скачивания")
				}
			}
		}
		batch = append(batch, copied)
		if len(batch) == limit {
			break
		}
	}
	return batch, nil
}

func item(id int64, unix int64, text string, reply *int64) Item {
	return Item{
		ChatID: 424242, MessageID: id, DateUnix: unix, AuthorID: 7, AuthorName: "Tutor",
		Text: text, ReplyToMessageID: reply, Kind: "message",
	}
}

func photoItem(id, unix int64, text string, jpeg []byte) Item {
	att := Attachment{
		Kind: "photo", FileName: "photo.jpg", Mime: "image/jpeg", Width: 4, Height: 2,
		Image: true, Bytes: jpeg,
	}
	if jpeg == nil {
		att.Load = func(context.Context) (Blob, error) {
			return Blob{}, errors.New("нет байтов")
		}
	}
	return Item{
		ChatID: 424242, MessageID: id, DateUnix: unix, AuthorID: 7, AuthorName: "Tutor",
		Text: text, Kind: "message", Attachments: []Attachment{att},
	}
}

func serviceItem(id, unix int64) Item {
	return Item{
		ChatID: 424242, MessageID: id, DateUnix: unix, AuthorID: 7, AuthorName: "Tutor",
		Kind: "service", ServiceAction: "HistoryClear",
	}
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

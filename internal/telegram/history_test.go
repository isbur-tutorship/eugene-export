package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/peer"
)

func TestHistoryPageKeepsEmptyTextAndUsesGetHistory(t *testing.T) {
	user := &tg.User{ID: 424242}
	user.SetFirstName("Ann")
	photo := &tg.Photo{ID: 9, Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", W: 8, H: 4, Size: 10}}}
	media := &tg.MessageMediaPhoto{}
	media.SetPhoto(photo)
	empty := &tg.Message{ID: 3, Date: 50, Message: ""}
	empty.SetMedia(media)
	text := &tg.Message{ID: 4, Date: 60, Message: "hello"}
	text.SetFromID(&tg.PeerUser{UserID: 424242})
	header := &tg.MessageReplyHeader{}
	header.SetReplyToMsgID(3)
	text.SetReplyTo(header)
	text.SetGroupedID(88)
	service := &tg.MessageService{
		ID: 2, Date: 40, PeerID: &tg.PeerUser{UserID: 424242},
		Action: &tg.MessageActionHistoryClear{},
	}

	fake := &fakeHistory{resp: &tg.MessagesMessages{
		Messages: []tg.MessageClass{text, empty, service},
		Users:    []tg.UserClass{user},
	}}
	pager := &historyPager{
		rpc:    fake,
		peer:   &tg.InputPeerUser{UserID: 424242, AccessHash: 5},
		chatID: 424242,
		kind:   peer.KindUser,
		bareID: 424242,
		selfID: 1,
	}
	items, err := pager.Page(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.history) != 1 || len(fake.replies) != 0 {
		t.Fatalf("history %d replies %d", len(fake.history), len(fake.replies))
	}
	req := fake.history[0]
	input, ok := req.Peer.(*tg.InputPeerUser)
	if !ok || input.UserID != 424242 || req.Limit != 100 || req.OffsetID != 0 {
		t.Fatalf("%#v", req)
	}
	if len(items) != 3 {
		t.Fatalf("dropped messages: %d", len(items))
	}
	byID := map[int64]int{}
	for i, item := range items {
		byID[item.MessageID] = i
	}
	caption := items[byID[3]]
	if caption.Text != "" || caption.Kind != "message" || len(caption.Attachments) != 1 || !caption.Attachments[0].Image {
		t.Fatalf("empty photo %+v", caption)
	}
	if caption.AuthorID != 424242 || caption.AuthorName != "Ann" {
		t.Fatalf("personal author %+v %q", caption.AuthorID, caption.AuthorName)
	}
	hello := items[byID[4]]
	if hello.Text != "hello" || hello.ReplyToMessageID == nil || *hello.ReplyToMessageID != 3 {
		t.Fatalf("text %+v", hello)
	}
	if hello.GroupedID == nil || *hello.GroupedID != 88 {
		t.Fatalf("album %+v", hello.GroupedID)
	}
	if items[byID[2]].Kind != "service" || items[byID[2]].ServiceAction != "HistoryClear" {
		t.Fatalf("service %+v", items[byID[2]])
	}
}

func TestTopicUsesGetReplies(t *testing.T) {
	fake := &fakeHistory{resp: &tg.MessagesMessages{}}
	pager := &historyPager{
		rpc:    fake,
		peer:   &tg.InputPeerChannel{ChannelID: 111, AccessHash: 3},
		topic:  513,
		kind:   peer.KindChannel,
		bareID: 111,
	}
	if _, err := pager.Page(context.Background(), 9, 50); err != nil {
		t.Fatal(err)
	}
	if len(fake.history) != 0 || len(fake.replies) != 1 {
		t.Fatalf("history %d replies %d", len(fake.history), len(fake.replies))
	}
	req := fake.replies[0]
	if req.MsgID != 513 || req.OffsetID != 9 || req.Limit != 50 {
		t.Fatalf("%#v", req)
	}
	if _, ok := req.Peer.(*tg.InputPeerChannel); !ok {
		t.Fatalf("%#v", req.Peer)
	}
}

type fakeHistory struct {
	history []*tg.MessagesGetHistoryRequest
	replies []*tg.MessagesGetRepliesRequest
	resp    tg.MessagesMessagesClass
}

func (f *fakeHistory) MessagesGetHistory(ctx context.Context, request *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error) {
	f.history = append(f.history, request)
	return f.resp, nil
}

func (f *fakeHistory) MessagesGetReplies(ctx context.Context, request *tg.MessagesGetRepliesRequest) (tg.MessagesMessagesClass, error) {
	f.replies = append(f.replies, request)
	return f.resp, nil
}

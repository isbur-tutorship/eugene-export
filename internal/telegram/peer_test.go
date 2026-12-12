package telegram

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/store"
)

func TestPersonalChatPeerFromDialogs(t *testing.T) {
	st := openStore(t)
	user := &tg.User{ID: 424242}
	user.SetAccessHash(77)
	user.SetFirstName("Ann")
	api := &fakeDialogs{resp: &tg.MessagesDialogs{
		Dialogs: []tg.DialogClass{
			&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 9}, TopMessage: 1},
			&tg.Dialog{Peer: &tg.PeerUser{UserID: 424242}, TopMessage: 4},
		},
		Users: []tg.UserClass{user},
	}}
	cfg := config.Config{ChatID: 424242, History: config.History{FloodWaitMaxSeconds: 1}}
	got, cached, err := resolvePeer(context.Background(), api, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if cached {
		t.Fatal("first resolve should hit dialogs")
	}
	input, ok := got.(*tg.InputPeerUser)
	if !ok || input.UserID != 424242 || input.AccessHash != 77 {
		t.Fatalf("%#v", got)
	}
	if _, isChannel := got.(*tg.InputPeerChannel); isChannel {
		t.Fatal("personal chat resolved as a channel")
	}
	if api.calls != 1 {
		t.Fatalf("calls %d", api.calls)
	}

	again, cached, err := resolvePeer(context.Background(), api, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !cached || api.calls != 1 {
		t.Fatalf("cache cached=%v calls=%d", cached, api.calls)
	}
	input, ok = again.(*tg.InputPeerUser)
	if !ok || input.AccessHash != 77 {
		t.Fatalf("cached %#v", again)
	}
}

func TestBasicGroupPeer(t *testing.T) {
	st := openStore(t)
	api := &fakeDialogs{resp: &tg.MessagesDialogs{
		Dialogs: []tg.DialogClass{&tg.Dialog{Peer: &tg.PeerChat{ChatID: 555}, TopMessage: 2}},
		Chats:   []tg.ChatClass{&tg.Chat{ID: 555}},
	}}
	got, _, err := resolvePeer(context.Background(), api, st, config.Config{ChatID: -555})
	if err != nil {
		t.Fatal(err)
	}
	input, ok := got.(*tg.InputPeerChat)
	if !ok || input.ChatID != 555 {
		t.Fatalf("%#v", got)
	}
}

type fakeDialogs struct {
	calls int
	resp  tg.MessagesDialogsClass
}

func (f *fakeDialogs) MessagesGetDialogs(ctx context.Context, request *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error) {
	f.calls++
	return f.resp, nil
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

package peer

import (
	"testing"

	"github.com/gotd/td/tg"
)

func TestPersonalChatIsUserNotChannel(t *testing.T) {
	ref, err := Classify(424242)
	if err != nil {
		t.Fatal(err)
	}
	if ref.Kind != KindUser || ref.ID != 424242 {
		t.Fatalf("%+v", ref)
	}
	// The vacancy bot rewrote a positive id into -100<id>. That must not happen:
	// the same digits after -100 are a different peer (a channel).
	channel, err := Classify(-100424242)
	if err != nil {
		t.Fatal(err)
	}
	if channel.Kind != KindChannel || channel.ID != 424242 {
		t.Fatalf("channel %+v", channel)
	}
	if channel.Kind == ref.Kind {
		t.Fatal("user and -100 channel collapsed")
	}
}

func TestBasicGroupAndChannel(t *testing.T) {
	group, err := Classify(-555)
	if err != nil {
		t.Fatal(err)
	}
	if group.Kind != KindChat || group.ID != 555 {
		t.Fatalf("group %+v", group)
	}
	channel, err := Classify(-100111222333)
	if err != nil {
		t.Fatal(err)
	}
	if channel.Kind != KindChannel || channel.ID != 111222333 {
		t.Fatalf("channel %+v", channel)
	}
	if _, err := Classify(0); err == nil {
		t.Fatal("zero")
	}
}

func TestPersonalDialogResolvesToUserPeer(t *testing.T) {
	user := &tg.User{ID: 424242}
	user.SetAccessHash(77)
	user.SetFirstName("Ann")
	dialogs := []tg.DialogClass{
		&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 9}, TopMessage: 1},
		&tg.Dialog{Peer: &tg.PeerUser{UserID: 424242}, TopMessage: 3},
	}
	got, ok := Find(dialogs, nil, []tg.UserClass{user}, Ref{Kind: KindUser, ID: 424242})
	if !ok {
		t.Fatal("not found")
	}
	input, ok := got.(*tg.InputPeerUser)
	if !ok || input.UserID != 424242 || input.AccessHash != 77 {
		t.Fatalf("%#v", got)
	}
	if _, isChannel := got.(*tg.InputPeerChannel); isChannel {
		t.Fatal("personal chat became a channel")
	}
}

func TestGroupAndChannelDialogs(t *testing.T) {
	chat, ok := Find(
		[]tg.DialogClass{&tg.Dialog{Peer: &tg.PeerChat{ChatID: 555}}},
		nil, nil, Ref{Kind: KindChat, ID: 555},
	)
	if !ok {
		t.Fatal("group")
	}
	if _, ok := chat.(*tg.InputPeerChat); !ok {
		t.Fatalf("%#v", chat)
	}
	channel := &tg.Channel{ID: 111}
	channel.SetAccessHash(5)
	got, ok := Find(
		[]tg.DialogClass{&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 111}}},
		[]tg.ChatClass{channel}, nil, Ref{Kind: KindChannel, ID: 111},
	)
	if !ok {
		t.Fatal("channel")
	}
	input, ok := got.(*tg.InputPeerChannel)
	if !ok || input.ChannelID != 111 || input.AccessHash != 5 {
		t.Fatalf("%#v", got)
	}
}

// Package peer classifies a configured chat id and matches it to an input peer.
// A positive id is a user (personal chat), not a t.me/c channel id.
package peer

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gotd/td/tg"
)

// Kind is the MTProto peer family.
type Kind string

const (
	KindUser    Kind = "user"
	KindChat    Kind = "chat"
	KindChannel Kind = "channel"
)

// Ref is a configured chat reduced to a bare MTProto id.
type Ref struct {
	Kind Kind
	ID   int64
}

// Classify reads a chat id the way Telegram Desktop and Bot API mark it.
// Positive values stay user ids. They are not prefixed with -100.
// A basic group is a negative id that is not a -100… channel.
// A supergroup or channel uses the -100… form; the bare id is the part after -100.
func Classify(chatID int64) (Ref, error) {
	if chatID == 0 {
		return Ref{}, fmt.Errorf("chat_id не задан")
	}
	if chatID > 0 {
		return Ref{Kind: KindUser, ID: chatID}, nil
	}
	text := strconv.FormatInt(chatID, 10)
	if strings.HasPrefix(text, "-100") && len(text) > 4 {
		id, err := strconv.ParseInt(text[4:], 10, 64)
		if err != nil || id <= 0 {
			return Ref{}, fmt.Errorf("chat_id %d не похож на канал", chatID)
		}
		return Ref{Kind: KindChannel, ID: id}, nil
	}
	return Ref{Kind: KindChat, ID: -chatID}, nil
}

// Find returns the input peer for ref when that dialog is on this page.
// The access hash is taken from the users or chats listed with the dialogs.
func Find(dialogs []tg.DialogClass, chats []tg.ChatClass, users []tg.UserClass, ref Ref) (tg.InputPeerClass, bool) {
	for _, item := range dialogs {
		dlg, ok := item.(*tg.Dialog)
		if !ok {
			continue
		}
		switch ref.Kind {
		case KindUser:
			peer, ok := dlg.Peer.(*tg.PeerUser)
			if !ok || peer.UserID != ref.ID {
				continue
			}
			hash, ok := userHash(users, peer.UserID)
			if !ok {
				continue
			}
			return &tg.InputPeerUser{UserID: peer.UserID, AccessHash: hash}, true
		case KindChat:
			peer, ok := dlg.Peer.(*tg.PeerChat)
			if !ok || peer.ChatID != ref.ID {
				continue
			}
			return &tg.InputPeerChat{ChatID: peer.ChatID}, true
		case KindChannel:
			peer, ok := dlg.Peer.(*tg.PeerChannel)
			if !ok || peer.ChannelID != ref.ID {
				continue
			}
			hash, ok := channelHash(chats, peer.ChannelID)
			if !ok {
				continue
			}
			return &tg.InputPeerChannel{ChannelID: peer.ChannelID, AccessHash: hash}, true
		}
	}
	return nil, false
}

func userHash(users []tg.UserClass, id int64) (int64, bool) {
	for _, item := range users {
		user, ok := item.(*tg.User)
		if !ok || user.ID != id {
			continue
		}
		return user.GetAccessHash()
	}
	return 0, false
}

func channelHash(chats []tg.ChatClass, id int64) (int64, bool) {
	for _, item := range chats {
		channel, ok := item.(*tg.Channel)
		if !ok || channel.ID != id {
			continue
		}
		return channel.GetAccessHash()
	}
	return 0, false
}

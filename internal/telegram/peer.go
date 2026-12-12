package telegram

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/peer"
	"github.com/isbur-tutorship/eugene-export/internal/store"
)

const (
	metaPeerKind = "peer_kind"
	metaPeerID   = "peer_id"
	metaPeerHash = "peer_access_hash"
)

type dialogAPI interface {
	MessagesGetDialogs(ctx context.Context, request *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error)
}

func resolvePeer(ctx context.Context, api dialogAPI, st *store.Store, cfg config.Config) (tg.InputPeerClass, bool, error) {
	ref, err := peer.Classify(cfg.ChatID)
	if err != nil {
		return nil, false, err
	}
	if cached, ok, err := cachedPeer(ctx, st, ref); err != nil || ok {
		return cached, ok, err
	}
	maxWait := time.Duration(cfg.History.FloodWaitMaxSeconds) * time.Second
	for _, folder := range []int{0, 1} {
		found, ok, err := scanFolder(ctx, api, ref, folder, maxWait)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			continue
		}
		if err := rememberPeer(ctx, st, ref, accessHash(found)); err != nil {
			return nil, false, err
		}
		return found, false, nil
	}
	return nil, false, fmt.Errorf("чат не найден среди диалогов (chat_id=%d, %s). Аккаунт должен уже состоять в чате; клиент никуда не вступает и ничего не отправляет", cfg.ChatID, ref.Kind)
}

func cachedPeer(ctx context.Context, st *store.Store, ref peer.Ref) (tg.InputPeerClass, bool, error) {
	kind, ok, err := st.Meta(ctx, metaPeerKind)
	if err != nil || !ok || peer.Kind(kind) != ref.Kind {
		return nil, false, err
	}
	rawID, ok, err := st.Meta(ctx, metaPeerID)
	if err != nil || !ok {
		return nil, false, err
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id != ref.ID {
		return nil, false, nil
	}
	rawHash, _, err := st.Meta(ctx, metaPeerHash)
	if err != nil {
		return nil, false, err
	}
	hash, _ := strconv.ParseInt(rawHash, 10, 64)
	switch ref.Kind {
	case peer.KindUser:
		return &tg.InputPeerUser{UserID: id, AccessHash: hash}, true, nil
	case peer.KindChat:
		return &tg.InputPeerChat{ChatID: id}, true, nil
	case peer.KindChannel:
		return &tg.InputPeerChannel{ChannelID: id, AccessHash: hash}, true, nil
	default:
		return nil, false, nil
	}
}

func rememberPeer(ctx context.Context, st *store.Store, ref peer.Ref, hash int64) error {
	if err := st.SetMeta(ctx, metaPeerKind, string(ref.Kind)); err != nil {
		return err
	}
	if err := st.SetMeta(ctx, metaPeerID, strconv.FormatInt(ref.ID, 10)); err != nil {
		return err
	}
	return st.SetMeta(ctx, metaPeerHash, strconv.FormatInt(hash, 10))
}

func clearPeer(ctx context.Context, st *store.Store) {
	_ = st.SetMeta(ctx, metaPeerKind, "")
	_ = st.SetMeta(ctx, metaPeerID, "")
	_ = st.SetMeta(ctx, metaPeerHash, "")
}

func accessHash(input tg.InputPeerClass) int64 {
	switch p := input.(type) {
	case *tg.InputPeerUser:
		return p.AccessHash
	case *tg.InputPeerChannel:
		return p.AccessHash
	default:
		return 0
	}
}

func stalePeer(err error) bool {
	return tgerr.Is(err, "CHANNEL_INVALID", "PEER_ID_INVALID", "USER_ID_INVALID")
}

func scanFolder(ctx context.Context, api dialogAPI, ref peer.Ref, folder int, maxWait time.Duration) (tg.InputPeerClass, bool, error) {
	var (
		offsetDate int
		offsetID   int
		offsetPeer tg.InputPeerClass = &tg.InputPeerEmpty{}
	)
	seen := map[string]struct{}{}
	for page := 0; page < 40; page++ {
		req := &tg.MessagesGetDialogsRequest{
			OffsetDate: offsetDate,
			OffsetID:   offsetID,
			OffsetPeer: offsetPeer,
			Limit:      100,
		}
		if folder != 0 {
			req.SetFolderID(folder)
		}
		var res tg.MessagesDialogsClass
		err := retryFlood(ctx, maxWait, func() error {
			var callErr error
			res, callErr = api.MessagesGetDialogs(ctx, req)
			return callErr
		})
		if err != nil {
			return nil, false, err
		}
		modified, ok := res.AsModified()
		if !ok {
			return nil, false, nil
		}
		if found, ok := peer.Find(modified.GetDialogs(), modified.GetChats(), modified.GetUsers(), ref); ok {
			return found, true, nil
		}
		dialogs := modified.GetDialogs()
		if len(dialogs) == 0 || len(dialogs) < 100 {
			return nil, false, nil
		}
		nextPeer, nextID, nextDate, ok := lastDialogOffset(dialogs, modified.GetMessages(), modified.GetChats(), modified.GetUsers())
		if !ok {
			return nil, false, nil
		}
		key := fmt.Sprintf("%d:%d:%d", folder, nextID, nextDate)
		if _, dup := seen[key]; dup {
			return nil, false, nil
		}
		seen[key] = struct{}{}
		offsetPeer, offsetID, offsetDate = nextPeer, nextID, nextDate
	}
	return nil, false, nil
}

func lastDialogOffset(dialogs []tg.DialogClass, messages []tg.MessageClass, chats []tg.ChatClass, users []tg.UserClass) (tg.InputPeerClass, int, int, bool) {
	dates := map[int]int{}
	for _, msg := range messages {
		switch m := msg.(type) {
		case *tg.Message:
			dates[m.ID] = m.Date
		case *tg.MessageService:
			dates[m.ID] = m.Date
		}
	}
	idx := indexForOffset(chats, users)
	for i := len(dialogs) - 1; i >= 0; i-- {
		dlg, ok := dialogs[i].(*tg.Dialog)
		if !ok {
			continue
		}
		input, ok := inputFromDialogPeer(dlg.Peer, idx)
		if !ok {
			continue
		}
		return input, dlg.TopMessage, dates[dlg.TopMessage], true
	}
	return nil, 0, 0, false
}

type offsetIndex struct {
	channels map[int64]int64
	users    map[int64]int64
}

func indexForOffset(chats []tg.ChatClass, users []tg.UserClass) offsetIndex {
	idx := offsetIndex{channels: map[int64]int64{}, users: map[int64]int64{}}
	for _, chat := range chats {
		channel, ok := chat.(*tg.Channel)
		if !ok {
			continue
		}
		hash, ok := channel.GetAccessHash()
		if !ok {
			continue
		}
		idx.channels[channel.ID] = hash
	}
	for _, user := range users {
		u, ok := user.(*tg.User)
		if !ok {
			continue
		}
		hash, ok := u.GetAccessHash()
		if !ok {
			continue
		}
		idx.users[u.ID] = hash
	}
	return idx
}

func inputFromDialogPeer(peer tg.PeerClass, idx offsetIndex) (tg.InputPeerClass, bool) {
	switch p := peer.(type) {
	case *tg.PeerChannel:
		hash, ok := idx.channels[p.ChannelID]
		if !ok {
			return nil, false
		}
		return &tg.InputPeerChannel{ChannelID: p.ChannelID, AccessHash: hash}, true
	case *tg.PeerUser:
		hash, ok := idx.users[p.UserID]
		if !ok {
			return nil, false
		}
		return &tg.InputPeerUser{UserID: p.UserID, AccessHash: hash}, true
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: p.ChatID}, true
	default:
		return nil, false
	}
}

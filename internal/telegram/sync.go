package telegram

import (
	"context"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/peer"
	"github.com/isbur-tutorship/eugene-export/internal/store"
)

// RunSync reads the configured chat with messages.getHistory, or the forum
// topic with messages.getReplies when topic_top_msg_id is set. The first
// successful pass walks the whole history. Later passes stop at the previous
// boundary. A failed read or image download does not move that boundary.
// Nothing is sent to Telegram.
func RunSync(ctx context.Context, cfg config.Config, st *store.Store) (history.Result, error) {
	if err := cfg.RequireAPI(); err != nil {
		return history.Result{}, err
	}
	var result history.Result
	err := withClient(ctx, cfg, nil, func(ctx context.Context, api *tg.Client, client *telegram.Client) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			_ = st.SetMeta(ctx, "session_ok", "0")
			return ErrUnauthorized
		}
		if err := st.SetMeta(ctx, "session_ok", "1"); err != nil {
			return err
		}
		self, err := client.Self(ctx)
		if err != nil {
			return err
		}
		input, fromCache, err := resolvePeer(ctx, api, st, cfg)
		if err != nil {
			return err
		}
		result, err = syncPeer(ctx, api, st, cfg, input, self)
		if err != nil && fromCache && stalePeer(err) {
			clearPeer(ctx, st)
			input, _, err = resolvePeer(ctx, api, st, cfg)
			if err != nil {
				return err
			}
			result, err = syncPeer(ctx, api, st, cfg, input, self)
		}
		return err
	})
	return result, err
}

func syncPeer(ctx context.Context, api *tg.Client, st *store.Store, cfg config.Config, input tg.InputPeerClass, self *tg.User) (history.Result, error) {
	ref, err := peer.Classify(cfg.ChatID)
	if err != nil {
		return history.Result{}, err
	}
	selfID := int64(0)
	if self != nil {
		selfID = self.ID
	}
	pager := &historyPager{
		rpc:      api,
		files:    api,
		peer:     input,
		chatID:   cfg.ChatID,
		topic:    cfg.TopicTopMsgID,
		kind:     ref.Kind,
		bareID:   ref.ID,
		selfID:   selfID,
		selfName: displayUser(self),
		maxFlood: time.Duration(cfg.History.FloodWaitMaxSeconds) * time.Second,
	}
	return history.Collect(ctx, st, cfg.History.PageLimit, pager)
}

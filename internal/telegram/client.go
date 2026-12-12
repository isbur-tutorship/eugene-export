package telegram

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/config"
)

func withClient(
	ctx context.Context,
	cfg config.Config,
	handler telegram.UpdateHandler,
	fn func(ctx context.Context, api *tg.Client, client *telegram.Client) error,
) error {
	if err := os.MkdirAll(filepath.Dir(cfg.SessionPath), 0o700); err != nil {
		return fmt.Errorf("каталог сессии: %w", err)
	}
	resolver, err := Resolver(cfg.Proxy)
	if err != nil {
		return err
	}
	client := telegram.NewClient(cfg.APIID, cfg.APIHash, telegram.Options{
		SessionStorage: &session.FileStorage{Path: cfg.SessionPath},
		Resolver:       resolver,
		UpdateHandler:  handler,
		// A dead network should fail the sync instead of retrying until the
		// whole sync deadline. A live connection still uses the caller's context.
		ReconnectionBackoff: func() backoff.BackOff {
			b := backoff.NewExponentialBackOff()
			b.InitialInterval = 200 * time.Millisecond
			b.MaxInterval = 2 * time.Second
			b.MaxElapsedTime = 20 * time.Second
			return b
		},
	})
	return client.Run(ctx, func(ctx context.Context) error {
		return fn(ctx, client.API(), client)
	})
}

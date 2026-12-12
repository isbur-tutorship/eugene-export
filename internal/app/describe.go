package app

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/isbur-tutorship/eugene-export/internal/vision"
)

// DescribeStats is the outcome of one description pass.
// Missing is how many images had no description when the pass started.
// Failed images stay undescribed so a later pass can retry them.
type DescribeStats struct {
	Enabled   bool `json:"enabled"`
	Described int  `json:"described"`
	Failed    int  `json:"failed"`
	Missing   int  `json:"missing"`
}

// DescribeMissing walks every stored image that has no description and asks the
// model only for those. Images that already have text are not sent again.
// Without model credentials the pass only counts them and does not call out.
// A model error is logged and skipped; the archive itself is left as it was.
func (s *Service) DescribeMissing(ctx context.Context) (DescribeStats, error) {
	if !s.begin() {
		return DescribeStats{}, ErrBusy
	}
	defer s.end()
	ids, err := s.Store.UndescribedImageIDs(ctx)
	if err != nil {
		return DescribeStats{}, err
	}
	if !s.visionOn() {
		return DescribeStats{Enabled: false, Missing: len(ids)}, nil
	}
	stats := s.describeIDs(ctx, ids)
	stats.Enabled = true
	stats.Missing = len(ids)
	return stats, nil
}

func (s *Service) visionOn() bool {
	return s != nil && s.Vision != nil && s.Vision.Enabled()
}

// describeIDs requests descriptions for the given media rows.
// Rows that already have text, and files that are not images, are skipped.
// The caller must already hold the process lock. Per-image failures do not abort the rest.
func (s *Service) describeIDs(ctx context.Context, ids []int64) DescribeStats {
	stats := DescribeStats{Enabled: true}
	seen := map[int64]struct{}{}
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if err := ctx.Err(); err != nil {
			log.Printf("описания прерваны: %s", s.Public(err))
			break
		}
		if err := s.describeOne(ctx, id, &stats); err != nil {
			log.Printf("описание изображения %d: %s", id, s.Public(err))
			stats.Failed++
		}
	}
	return stats
}

func (s *Service) describeOne(ctx context.Context, id int64, stats *DescribeStats) error {
	existing, err := s.Store.MediaDescription(ctx, id)
	if err != nil {
		return err
	}
	if strings.TrimSpace(existing) != "" {
		return nil
	}
	mime, body, err := s.Store.Media(ctx, id)
	if err != nil {
		return err
	}
	if !imageMIME(mime) || len(body) == 0 {
		return nil
	}
	text, err := s.Vision.Describe(ctx, mime, body)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(vision.Redact(s.Cfg.Vision.APIKey, text))
	if text == "" || text == "[скрыто]" {
		return errors.New("модель вернула пустое описание")
	}
	ok, err := s.Store.SetImageDescription(ctx, id, text)
	if err != nil {
		return err
	}
	if ok {
		stats.Described++
	}
	return nil
}

func imageMIME(mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	return strings.HasPrefix(mime, "image/") && !strings.HasPrefix(mime, "image/svg")
}

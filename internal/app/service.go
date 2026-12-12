package app

import (
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/exportimport"
	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/schedule"
	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/vision"
)

// ErrBusy is returned when a sync, import, or description pass is already running.
var ErrBusy = errors.New("уже выполняется другая операция")

// Service wires storage, the daily clock, and one sync function.
// Sync does not call the vision model: a model failure must not break history sync.
type Service struct {
	Cfg    config.Config
	Store  *store.Store
	Vision *vision.Client
	Run    func(ctx context.Context) (history.Result, error)

	mu          sync.Mutex
	running     bool
	nextAttempt time.Time
}

// SyncNow runs one history sync and records it.
func (s *Service) SyncNow(ctx context.Context) (store.Run, history.Result, error) {
	if !s.begin() {
		return store.Run{}, history.Result{}, ErrBusy
	}
	defer s.end()
	if s.Run == nil {
		return store.Run{}, history.Result{}, errors.New("синхронизация не настроена")
	}
	started := time.Now()
	id, err := s.Store.StartRun(ctx, started)
	if err != nil {
		return store.Run{}, history.Result{}, err
	}
	result, runErr := s.Run(ctx)
	status := "ok"
	errText := ""
	if runErr != nil {
		status = "fail"
		errText = s.Public(runErr)
		log.Printf("синхронизация: ошибка: %s", errText)
	} else {
		log.Printf("синхронизация: просмотрено %d, новых %d, изображений %d", result.Examined, result.Added, result.Attached)
	}
	finished, err := s.Store.FinishRun(ctx, id, time.Now(), status, result.Examined, result.Added, errText)
	if err != nil {
		return store.Run{}, result, err
	}
	return finished, result, runErr
}

// Import reads a Telegram Desktop export folder, result.json, or zip.
func (s *Service) Import(ctx context.Context, path string) (exportimport.Report, error) {
	if !s.begin() {
		return exportimport.Report{}, ErrBusy
	}
	defer s.end()
	report, err := exportimport.ImportPath(ctx, s.Store, s.Cfg.ChatID, path)
	if err != nil {
		log.Printf("импорт: %s", s.Public(err))
		return report, err
	}
	if s.visionOn() {
		stats := s.describeIDs(ctx, report.TouchedMedia)
		report.Described = stats.Described
		report.DescribeFailed = stats.Failed
		log.Printf("импорт: чат %d, просмотрено %d, новых %d, изображений %d, без файла %d, описаний %d, ошибок описания %d",
			report.ChatID, report.Seen, report.Added, report.Attached, report.Absent, report.Described, report.DescribeFailed)
	} else {
		log.Printf("импорт: чат %d, просмотрено %d, новых %d, изображений %d, без файла %d", report.ChatID, report.Seen, report.Added, report.Attached, report.Absent)
	}
	return report, nil
}

// RunDaily checks the local clock until ctx is cancelled and fires the sync
// once per calendar day at schedule.hour:schedule.minute. A failed attempt is
// retried after 15 minutes. A manual sync does not consume the daily slot.
func (s *Service) RunDaily(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	s.dailyOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.dailyOnce(ctx)
		}
	}
}

func (s *Service) dailyOnce(ctx context.Context) {
	if !s.nextAttempt.IsZero() && time.Now().Before(s.nextAttempt) {
		return
	}
	last, _, err := s.Store.Meta(ctx, schedule.LastSuccessMetaKey)
	if err != nil {
		log.Printf("расписание: %v", err)
		return
	}
	now := time.Now()
	if !schedule.Due(now, s.Cfg.Location, s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, last) {
		return
	}
	log.Printf("ежедневная синхронизация %02d:%02d %s", s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, s.Cfg.Timezone)
	if _, _, err := s.SyncNow(ctx); err != nil {
		if errors.Is(err, ErrBusy) {
			return
		}
		s.nextAttempt = time.Now().Add(15 * time.Minute)
		log.Printf("ежедневная синхронизация не удалась, повтор не раньше %s", s.nextAttempt.Format(time.RFC3339))
		return
	}
	s.nextAttempt = time.Time{}
	day := schedule.Date(time.Now(), s.Cfg.Location)
	if err := s.Store.SetMeta(ctx, schedule.LastSuccessMetaKey, day); err != nil {
		log.Printf("не удалось записать день запуска: %v", err)
	}
}

// Running reports whether a sync or import holds the process lock.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Service) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *Service) end() {
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

var secretRE = regexp.MustCompile(`(?i)(tg://\S+|socks5h?://\S+)`)

// Public shortens an error and strips login URLs, proxy URLs, and the vision API key.
func (s *Service) Public(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if s != nil {
		text = vision.Redact(s.Cfg.Vision.APIKey, text)
	}
	return PublicError(errors.New(text))
}

// PublicError shortens an error and strips login URLs and proxy URLs.
func PublicError(err error) string {
	if err == nil {
		return ""
	}
	text := secretRE.ReplaceAllString(err.Error(), "[скрыто]")
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

// SessionFile reports whether a non-empty gotd session file is present.
func SessionFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0 && !info.IsDir()
}

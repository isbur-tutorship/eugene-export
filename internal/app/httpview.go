package app

import (
	"context"
	"strconv"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/schedule"
	"github.com/isbur-tutorship/eugene-export/internal/store"
)

// MessageJSON is one archive card. It has no session secrets.
type MessageJSON struct {
	ID               int64            `json:"id"`
	MessageID        int64            `json:"message_id"`
	ChatID           int64            `json:"chat_id"`
	Date             string           `json:"date"`
	AuthorID         int64            `json:"author_id,omitempty"`
	AuthorName       string           `json:"author_name"`
	Text             string           `json:"text"`
	ReplyToMessageID *int64           `json:"reply_to_message_id,omitempty"`
	GroupedID        string           `json:"grouped_id,omitempty"`
	Kind             string           `json:"kind"`
	ServiceAction    string           `json:"service_action,omitempty"`
	Attachments      []AttachmentJSON `json:"attachments"`
}

// AttachmentJSON describes a file on a message. Image bytes are fetched separately.
type AttachmentJSON struct {
	Kind         string `json:"kind"`
	FileName     string `json:"file_name,omitempty"`
	Mime         string `json:"mime,omitempty"`
	Size         int64  `json:"size,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Absent       bool   `json:"absent"`
	AbsentReason string `json:"absent_reason,omitempty"`
	MediaID      *int64 `json:"media_id,omitempty"`
	Description  string `json:"description,omitempty"`
}

// RunJSON is one sync run.
type RunJSON struct {
	ID         int64  `json:"id"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Status     string `json:"status"`
	Found      int    `json:"found"`
	Added      int    `json:"added"`
	Error      string `json:"error,omitempty"`
}

// StatusJSON is the status screen payload. It does not include message text.
type StatusJSON struct {
	SessionFile   bool           `json:"session_file"`
	SessionOK     bool           `json:"session_ok"`
	SyncRunning   bool           `json:"sync_running"`
	VisionEnabled bool           `json:"vision_enabled"`
	Counts        CountsJSON     `json:"counts"`
	LastRun       *RunJSON       `json:"last_run"`
	Checkpoint    CheckpointJSON `json:"checkpoint"`
	Schedule      ScheduleJSON   `json:"schedule"`
}

// CountsJSON groups archive rows.
type CountsJSON struct {
	Messages int `json:"messages"`
	Media    int `json:"media"`
	Absent   int `json:"absent"`
}

// CheckpointJSON is the last successful history boundary.
type CheckpointJSON struct {
	MessageID       int64 `json:"message_id"`
	HistoryComplete bool  `json:"history_complete"`
}

// ScheduleJSON describes the daily ticker.
type ScheduleJSON struct {
	Timezone        string `json:"timezone"`
	Hour            int    `json:"hour"`
	Minute          int    `json:"minute"`
	LastSuccessDate string `json:"last_success_date,omitempty"`
	Due             bool   `json:"due"`
	NextAt          string `json:"next_at"`
}

// Present converts a stored message into the API shape.
func (s *Service) Present(msg store.Message) MessageJSON {
	out := MessageJSON{
		ID:               msg.ID,
		MessageID:        msg.MessageID,
		ChatID:           msg.ChatID,
		Date:             s.stamp(msg.DateUnix),
		AuthorID:         msg.AuthorID,
		AuthorName:       msg.AuthorName,
		Text:             msg.Text,
		ReplyToMessageID: msg.ReplyToMessageID,
		Kind:             msg.Kind,
		ServiceAction:    msg.ServiceAction,
		Attachments:      make([]AttachmentJSON, 0, len(msg.Attachments)),
	}
	if msg.GroupedID != nil && *msg.GroupedID != 0 {
		out.GroupedID = strconv.FormatInt(*msg.GroupedID, 10)
	}
	for _, att := range msg.Attachments {
		out.Attachments = append(out.Attachments, AttachmentJSON{
			Kind: att.Kind, FileName: att.FileName, Mime: att.Mime, Size: att.Size,
			Width: att.Width, Height: att.Height, Absent: att.Absent,
			AbsentReason: att.AbsentReason, MediaID: att.MediaID,
			Description: att.Description,
		})
	}
	return out
}

// PresentRun converts a run row.
func (s *Service) PresentRun(run store.Run) RunJSON {
	view := RunJSON{
		ID:        run.ID,
		StartedAt: s.stamp(run.StartedUnix),
		Status:    run.Status,
		Found:     run.Found,
		Added:     run.Added,
		Error:     run.Error,
	}
	if run.FinishedUnix != nil {
		view.FinishedAt = s.stamp(*run.FinishedUnix)
	}
	return view
}

// Snapshot is the status payload.
func (s *Service) Snapshot(ctx context.Context) (StatusJSON, error) {
	counts, err := s.Store.Counts(ctx)
	if err != nil {
		return StatusJSON{}, err
	}
	state, err := s.Store.SyncState(ctx)
	if err != nil {
		return StatusJSON{}, err
	}
	last, ok, err := s.Store.LastRun(ctx)
	if err != nil {
		return StatusJSON{}, err
	}
	sessionOK, _, err := s.Store.Meta(ctx, "session_ok")
	if err != nil {
		return StatusJSON{}, err
	}
	lastDay, _, err := s.Store.Meta(ctx, schedule.LastSuccessMetaKey)
	if err != nil {
		return StatusJSON{}, err
	}
	now := time.Now()
	loc := s.Cfg.Location
	if loc == nil {
		loc = time.UTC
	}
	next := schedule.Next(now, loc, s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, lastDay)
	view := StatusJSON{
		SessionFile:   SessionFile(s.Cfg.SessionPath),
		SessionOK:     sessionOK == "1",
		SyncRunning:   s.Running(),
		VisionEnabled: s.visionOn(),
		Counts:        CountsJSON{Messages: counts.Messages, Media: counts.Media, Absent: counts.Absent},
		Checkpoint:    CheckpointJSON{MessageID: state.Boundary, HistoryComplete: state.HistoryComplete},
		Schedule: ScheduleJSON{
			Timezone:        s.Cfg.Timezone,
			Hour:            s.Cfg.Schedule.Hour,
			Minute:          s.Cfg.Schedule.Minute,
			LastSuccessDate: lastDay,
			Due:             schedule.Due(now, loc, s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, lastDay),
			NextAt:          next.In(loc).Format(time.RFC3339),
		},
	}
	if ok {
		run := s.PresentRun(last)
		view.LastRun = &run
	}
	return view, nil
}

func (s *Service) stamp(unix int64) string {
	if unix <= 0 {
		return ""
	}
	loc := s.Cfg.Location
	if loc == nil {
		loc = time.UTC
	}
	return time.Unix(unix, 0).In(loc).Format(time.RFC3339)
}

// Package siteexport writes the static lesson site used by
// https://github.com/isbur-tutorship/eugene : js/catalog.js plus photos/.
package siteexport

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Archive is the object assigned to window.ARCHIVE.
// The current eugene app.js reads only lessons and photos.
type Archive struct {
	Lessons []Lesson `json:"lessons"`
	Photos  []Photo  `json:"photos"`
}

// Lesson is one day of class. ID is the calendar date, YYYY-MM-DD.
type Lesson struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Notes []Note `json:"notes"`
}

// Note is one card on the lesson. Href is optional.
type Note struct {
	Tag  string `json:"tag"`
	Text string `json:"text"`
	Href string `json:"href,omitempty"`
}

// Photo is one image card. Formulas, Caption, Series, and Remark may be empty:
// the site searches formulas when they exist and does not require them.
type Photo struct {
	ID       string   `json:"id"`
	File     string   `json:"file"`
	Lesson   string   `json:"lesson"`
	Time     string   `json:"time"`
	Kind     string   `json:"kind"`
	Topics   []string `json:"topics"`
	Title    string   `json:"title"`
	Summary  string   `json:"summary"`
	Board    []string `json:"board"`
	Formulas []string `json:"formulas,omitempty"`
	Keywords string   `json:"keywords"`
	Caption  string   `json:"caption,omitempty"`
	Series   string   `json:"series,omitempty"`
	Remark   string   `json:"remark,omitempty"`
}

// KindOrder is the closed list of photo.kind values.
// site.js lists the ones that actually occur, in this order.
var KindOrder = []string{"доска", "теория", "условие"}

// KindLabel is the button text for each kind id in site.js.
var KindLabel = map[string]string{
	"доска":   "Доска",
	"теория":  "Теория",
	"условие": "Условие",
}

var (
	dateRE    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	timeRE    = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)
	photoIDRE = regexp.MustCompile(`^[0-9]{2,}$`)
	fileRE    = regexp.MustCompile(`^photos/[^/]+$`)
)

// Validate checks the catalog without calling a model.
// Required photo fields are id, file, lesson, time, kind, topics, title,
// summary, board, and keywords. formulas may be missing or empty.
// Required lesson fields are id, title, and at least one note with tag and text.
func Validate(a Archive) error {
	if len(a.Lessons) == 0 {
		return errors.New("нет занятий")
	}
	if len(a.Photos) == 0 {
		return errors.New("нет снимков")
	}
	lessons := map[string]struct{}{}
	for _, lesson := range a.Lessons {
		if err := validateLesson(lesson, lessons); err != nil {
			return err
		}
	}
	seenPhoto := map[string]struct{}{}
	used := map[string]struct{}{}
	for _, photo := range a.Photos {
		if err := validatePhoto(photo, lessons, seenPhoto); err != nil {
			return err
		}
		used[photo.Lesson] = struct{}{}
	}
	for id := range lessons {
		if _, ok := used[id]; !ok {
			return fmt.Errorf("занятие %s: нет ни одного снимка", id)
		}
	}
	return nil
}

func validateLesson(lesson Lesson, seen map[string]struct{}) error {
	if !dateRE.MatchString(lesson.ID) {
		return fmt.Errorf("занятие %q: пустое или неверное поле id", lesson.ID)
	}
	if _, err := time.Parse("2006-01-02", lesson.ID); err != nil {
		return fmt.Errorf("занятие %s: несуществующая дата", lesson.ID)
	}
	if _, ok := seen[lesson.ID]; ok {
		return fmt.Errorf("занятие %s: повтор id", lesson.ID)
	}
	seen[lesson.ID] = struct{}{}
	if strings.TrimSpace(lesson.Title) == "" {
		return fmt.Errorf("занятие %s: пустое поле title", lesson.ID)
	}
	if len(lesson.Notes) == 0 {
		return fmt.Errorf("занятие %s: пустое поле notes", lesson.ID)
	}
	for i, note := range lesson.Notes {
		if strings.TrimSpace(note.Tag) == "" || strings.TrimSpace(note.Text) == "" {
			return fmt.Errorf("занятие %s: пустая заметка %d", lesson.ID, i+1)
		}
		if href := strings.TrimSpace(note.Href); href != "" {
			parsed, err := url.Parse(href)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return fmt.Errorf("занятие %s: заметка %d: href должен быть http или https", lesson.ID, i+1)
			}
		}
	}
	return nil
}

func validatePhoto(photo Photo, lessons, seen map[string]struct{}) error {
	if strings.TrimSpace(photo.ID) == "" {
		return errors.New("снимок: пустое поле id")
	}
	if _, ok := seen[photo.ID]; ok {
		return fmt.Errorf("снимок %s: повтор id", photo.ID)
	}
	seen[photo.ID] = struct{}{}
	if !photoIDRE.MatchString(photo.ID) {
		return fmt.Errorf("снимок %s: пустое или неверное поле id", photo.ID)
	}
	if !fileRE.MatchString(photo.File) || strings.Contains(photo.File, "..") {
		return fmt.Errorf("снимок %s: пустое или неверное поле file", photo.ID)
	}
	if _, ok := lessons[photo.Lesson]; !ok {
		return fmt.Errorf("снимок %s: нет занятия %s", photo.ID, photo.Lesson)
	}
	if !timeRE.MatchString(strings.TrimSpace(photo.Time)) {
		return fmt.Errorf("снимок %s: пустое или неверное поле time", photo.ID)
	}
	if !knownKind(strings.TrimSpace(photo.Kind)) {
		return fmt.Errorf("снимок %s: пустое или неизвестное поле kind", photo.ID)
	}
	if len(cleanList(photo.Topics)) == 0 {
		return fmt.Errorf("снимок %s: пустое поле topics", photo.ID)
	}
	if strings.TrimSpace(photo.Title) == "" {
		return fmt.Errorf("снимок %s: пустое поле title", photo.ID)
	}
	if strings.TrimSpace(photo.Summary) == "" {
		return fmt.Errorf("снимок %s: пустое поле summary", photo.ID)
	}
	if len(cleanList(photo.Board)) == 0 {
		return fmt.Errorf("снимок %s: пустое поле board", photo.ID)
	}
	if strings.TrimSpace(photo.Keywords) == "" {
		return fmt.Errorf("снимок %s: пустое поле keywords", photo.ID)
	}
	return nil
}

func knownKind(kind string) bool {
	for _, item := range KindOrder {
		if kind == item {
			return true
		}
	}
	return false
}

func cleanList(items []string) []string {
	var out []string
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

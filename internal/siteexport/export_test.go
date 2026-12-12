package siteexport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/vision"
)

const (
	testKey  = "sk-test-vision-key-0123456789"
	testChat = int64(424242424242)
)

func TestExportFillsFieldsAndLessonCards(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(raw), testKey) {
			t.Error("api key was copied into the request body")
		}
		if !strings.Contains(string(raw), `"max_tokens":4096`) {
			t.Error("catalog call did not raise max_tokens above the description default")
		}
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		text := string(raw)
		var content string
		switch {
		case strings.Contains(text, "карточку занятия"):
			switch {
			case strings.Contains(text, "2026-10-31"):
				if !strings.Contains(text, "ДЗ: таблица умножения") {
					t.Error("lesson prompt is missing the day's chat text")
				}
				if !strings.Contains(text, "Разряды десятичной записи") {
					t.Error("lesson prompt is missing the photo card")
				}
				content = lessonJSON("Десятичные дроби и корень", "ДЗ", "Таблица умножения")
			case strings.Contains(text, "2026-11-07"):
				if !strings.Contains(text, "Анонс: системы уравнений") {
					t.Error("second lesson prompt is missing the day's chat text")
				}
				content = lessonJSON("Обыкновенные дроби", "Анонс", "Системы уравнений")
			default:
				t.Errorf("lesson prompt without a date: %.200q", text)
			}
		case strings.Contains(text, "карточку снимка"):
			if !strings.Contains(text, `"type":"image_url"`) {
				t.Error("photo call did not include the image")
			}
			if strings.Contains(text, "11:06") {
				if !strings.Contains(text, "сохранённое описание доски") {
					t.Error("stored description was not sent to the model")
				}
				content = photoJSON("Разряды десятичной записи", []string{"десятичные дроби"}, []string{"1234,567"})
			} else {
				content = photoJSON("Смешанное число", []string{"обыкновенные дроби"}, nil)
			}
		default:
			t.Errorf("unexpected model prompt")
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		})
	}))
	defer srv.Close()

	st := seedTwoDays(t)
	dir := t.TempDir()
	loc := msk()
	result, err := Export(context.Background(), st, testClient(srv.URL, time.Second), Options{
		ChatID: testChat, Location: loc, Dir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Lessons != 2 || result.Photos != 2 {
		t.Fatalf("%+v", result)
	}
	mu.Lock()
	gotBodies := append([]string(nil), bodies...)
	mu.Unlock()
	if len(gotBodies) != 4 {
		t.Fatalf("model calls %d, want 4 (two photos and two lessons)", len(gotBodies))
	}
	images := 0
	for _, body := range gotBodies {
		if strings.Contains(body, `"type":"image_url"`) {
			images++
		}
	}
	if images != 2 {
		t.Fatalf("image calls %d", images)
	}

	archive := readArchive(t, dir)
	if archive.Lessons[0].ID != "2026-10-31" || archive.Lessons[0].Title != "Десятичные дроби и корень" {
		t.Fatalf("lesson %+v", archive.Lessons[0])
	}
	if len(archive.Lessons[0].Notes) != 1 || archive.Lessons[0].Notes[0].Tag != "ДЗ" || archive.Lessons[0].Notes[0].Text != "Таблица умножения" {
		t.Fatalf("notes %+v", archive.Lessons[0].Notes)
	}
	if archive.Lessons[1].Title != "Обыкновенные дроби" || archive.Lessons[1].Notes[0].Text != "Системы уравнений" {
		t.Fatalf("second lesson %+v", archive.Lessons[1])
	}
	photo := archive.Photos[0]
	if photo.ID != "01" || photo.Lesson != "2026-10-31" || photo.Time != "11:06" || photo.Kind != "доска" {
		t.Fatalf("photo %+v", photo)
	}
	if photo.Title != "Разряды десятичной записи" || photo.Summary == "" || len(photo.Board) != 1 || photo.Keywords == "" {
		t.Fatalf("filled fields %+v", photo)
	}
	if len(photo.Topics) != 1 || photo.Topics[0] != "десятичные дроби" {
		t.Fatalf("topics %+v", photo.Topics)
	}
	if len(photo.Formulas) != 1 || photo.Formulas[0] != "1234,567" {
		t.Fatalf("formulas %+v", photo.Formulas)
	}
	if photo.File != "photos/photo_1@31-10-2026_11-06-37.jpg" {
		t.Fatalf("file %s", photo.File)
	}
	second := archive.Photos[1]
	if second.File != "photos/photo_2@07-11-2026_12-30-06.jpg" || len(second.Formulas) != 0 {
		t.Fatalf("second photo %+v", second)
	}
	if string(mustRead(t, filepath.Join(dir, photo.File))) != string(jpegA) {
		t.Fatal("photo bytes were not copied")
	}
	if string(mustRead(t, filepath.Join(dir, "photos/photo_1@31-10-2026_11-06-37_thumb.jpg"))) != string(thumbA) {
		t.Fatal("thumbnail was not copied")
	}
	if string(mustRead(t, filepath.Join(dir, "photos/photo_2@07-11-2026_12-30-06_thumb.jpg"))) != string(jpegB) {
		t.Fatal("missing thumbnail should fall back to the photo")
	}
	site := readSite(t, dir)
	if site.Heading != "Конспект занятий" || site.Subject != "Математика" || site.Period != "октябрь–ноябрь 2026" {
		t.Fatalf("site header %+v", site)
	}
	if !strings.Contains(site.Lede, "{count}") || !strings.Contains(site.Lede, "{word}") {
		t.Fatalf("lede %s", site.Lede)
	}
	if len(site.Topics) != 2 || site.Topics[0] != "десятичные дроби" || site.Topics[1] != "обыкновенные дроби" {
		t.Fatalf("topics %+v", site.Topics)
	}
	if len(site.Kinds) != 1 || site.Kinds[0].ID != "доска" || site.Kinds[0].Label != "Доска" {
		t.Fatalf("kinds %+v", site.Kinds)
	}
	if len(site.Examples) != 2 || site.Examples[0] != site.Topics[0] || !strings.Contains(site.SearchPlaceholder, site.Topics[0]) {
		t.Fatalf("examples %+v placeholder %s", site.Examples, site.SearchPlaceholder)
	}
	if site.EmptyNone == "" || site.EmptyNotes == "" || site.Footer == "" || site.Description == "" {
		t.Fatalf("copy %+v", site)
	}
	if _, err := os.Stat(filepath.Join(dir, "js", "topics.js")); !os.IsNotExist(err) {
		t.Fatal("topics.js is not part of the site.js contract")
	}
	if _, err := os.Stat(filepath.Join(dir, "js", "kinds.js")); !os.IsNotExist(err) {
		t.Fatal("kinds.js is not part of the site.js contract")
	}
	assertNoChatID(t, dir)
}

func TestExportAllowsEmptyFormulas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		text := string(raw)
		var content string
		if strings.Contains(text, "карточку занятия") {
			content = lessonJSON("Дроби", "Итог", "Сложение столбиком")
		} else {
			content = photoJSON("Разряды", []string{"десятичные дроби"}, []string{})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		})
	}))
	defer srv.Close()
	st := seedOnePhoto(t, jpegA, "photos/photo_1@31-10-2026_11-06-37.jpg", "описание")
	dir := t.TempDir()
	if _, err := Export(context.Background(), st, testClient(srv.URL, time.Second), Options{
		ChatID: testChat, Location: msk(), Dir: dir,
	}); err != nil {
		t.Fatal(err)
	}
	archive := readArchive(t, dir)
	if len(archive.Photos) != 1 || len(archive.Photos[0].Formulas) != 0 {
		t.Fatalf("formulas %+v", archive.Photos[0].Formulas)
	}
	if strings.Contains(string(mustRead(t, filepath.Join(dir, "js/catalog.js"))), `"formulas"`) {
		t.Fatal("empty formulas were written as a required field")
	}
	if archive.Lessons[0].Title != "Дроби" {
		t.Fatalf("lesson %+v", archive.Lessons[0])
	}
	site := readSite(t, dir)
	if site.Period != "октябрь 2026" || len(site.Kinds) != 1 || site.Kinds[0].ID != "доска" {
		t.Fatalf("site %+v", site)
	}
}

func TestExportRejectsEmptyRequiredFields(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		content := photoJSON("", []string{"десятичные дроби"}, nil)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		})
	}))
	defer srv.Close()
	st := seedOnePhoto(t, jpegA, "a.jpg", "")
	dir := t.TempDir()
	original := []byte("window.ARCHIVE = {\"lessons\":[],\"photos\":[]};\n")
	if err := os.MkdirAll(filepath.Join(dir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(dir, "js", "catalog.js")
	if err := os.WriteFile(catalog, original, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Export(context.Background(), st, testClient(srv.URL, time.Second), Options{
		ChatID: testChat, Location: msk(), Dir: dir,
	})
	if err == nil || !strings.Contains(err.Error(), "title") || !strings.Contains(err.Error(), "проверка каталога") {
		t.Fatalf("%v", err)
	}
	if hits != 1 {
		t.Fatalf("hits %d", hits)
	}
	if string(mustRead(t, catalog)) != string(original) {
		t.Fatal("failed export overwrote catalog.js")
	}
	if _, err := os.Stat(filepath.Join(dir, "photos")); !os.IsNotExist(err) {
		t.Fatal("failed export wrote photos")
	}
}

func TestExportRequiresModel(t *testing.T) {
	st := seedOnePhoto(t, jpegA, "a.jpg", "уже описано")
	dir := t.TempDir()
	_, err := Export(context.Background(), st, nil, Options{ChatID: testChat, Location: msk(), Dir: dir})
	if !errors.Is(err, ErrModelRequired) {
		t.Fatalf("%v", err)
	}
	disabled := vision.New(vision.Settings{BaseURL: "http://127.0.0.1:9/v1", APIKey: "YOUR_API_KEY", Model: "YOUR_MODEL"})
	_, err = Export(context.Background(), st, disabled, Options{ChatID: testChat, Location: msk(), Dir: dir})
	if !errors.Is(err, ErrModelRequired) {
		t.Fatalf("%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "js", "catalog.js")); !os.IsNotExist(statErr) {
		t.Fatal("catalog was written without a model")
	}
}

func TestExportStopsWhenModelIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"`+testKey+` denied"}}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	st := seedOnePhoto(t, jpegA, "a.jpg", "")
	dir := t.TempDir()
	_, err := Export(context.Background(), st, testClient(srv.URL, time.Second), Options{
		ChatID: testChat, Location: msk(), Dir: dir,
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") || strings.Contains(err.Error(), testKey) {
		t.Fatalf("%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "js", "catalog.js")); !os.IsNotExist(statErr) {
		t.Fatal("catalog was written after a model error")
	}

	down := vision.New(vision.Settings{
		BaseURL: "http://127.0.0.1:1/v1", APIKey: testKey, Model: "demo-vision", Timeout: time.Second,
	})
	_, err = Export(context.Background(), st, down, Options{ChatID: testChat, Location: msk(), Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "недоступна") {
		t.Fatalf("%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "js", "catalog.js")); !os.IsNotExist(statErr) {
		t.Fatal("catalog was written while the model was down")
	}
}

func TestValidateRequiredFieldsAndOptionalFormulas(t *testing.T) {
	ok := sampleArchive()
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	ok.Photos[0].Formulas = nil
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	ok.Photos[0].Formulas = []string{}
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	ok.Photos[0].Formulas = []string{"1+1"}
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}

	checks := []struct {
		name string
		edit func(*Archive)
	}{
		{"title", func(a *Archive) { a.Photos[0].Title = "  " }},
		{"summary", func(a *Archive) { a.Photos[0].Summary = "" }},
		{"board", func(a *Archive) { a.Photos[0].Board = nil }},
		{"board blank", func(a *Archive) { a.Photos[0].Board = []string{"  "} }},
		{"keywords", func(a *Archive) { a.Photos[0].Keywords = "" }},
		{"topics", func(a *Archive) { a.Photos[0].Topics = nil }},
		{"kind", func(a *Archive) { a.Photos[0].Kind = "" }},
		{"file", func(a *Archive) { a.Photos[0].File = "" }},
		{"lesson title", func(a *Archive) { a.Lessons[0].Title = "" }},
		{"notes", func(a *Archive) { a.Lessons[0].Notes = nil }},
		{"note text", func(a *Archive) { a.Lessons[0].Notes[0].Text = "" }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			archive := sampleArchive()
			check.edit(&archive)
			if err := Validate(archive); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestBuildSiteUsesPhotoTopicsAndLessonSpan(t *testing.T) {
	archive := sampleArchive()
	archive.Lessons = append(archive.Lessons, Lesson{
		ID: "2027-01-15", Title: "Углы", Notes: []Note{{Tag: "Тема", Text: "Смежные"}},
	})
	archive.Photos = append(archive.Photos, Photo{
		ID: "02", File: "photos/photo_2@15-01-2027_10-00-00.jpg", Lesson: "2027-01-15",
		Time: "10:00", Kind: "условие", Topics: []string{"величины", "десятичные дроби"},
		Title: "Задача", Summary: "Условие.", Board: []string{"Найти угол."}, Keywords: "угол",
	})
	site, err := buildSite(archive)
	if err != nil {
		t.Fatal(err)
	}
	if site.Period != "октябрь 2026–январь 2027" {
		t.Fatalf("period %s", site.Period)
	}
	if len(site.Topics) != 2 || site.Topics[0] != "десятичные дроби" || site.Topics[1] != "величины" {
		t.Fatalf("topics %+v", site.Topics)
	}
	if len(site.Kinds) != 2 || site.Kinds[0].ID != "доска" || site.Kinds[1].ID != "условие" || site.Kinds[1].Label != "Условие" {
		t.Fatalf("kinds %+v", site.Kinds)
	}
	if len(site.Examples) != 2 {
		t.Fatalf("examples %+v", site.Examples)
	}
}

func sampleArchive() Archive {
	return Archive{
		Lessons: []Lesson{{
			ID:    "2026-10-31",
			Title: "Дроби",
			Notes: []Note{{Tag: "ДЗ", Text: "Таблица"}},
		}},
		Photos: []Photo{{
			ID:       "01",
			File:     "photos/photo_1@31-10-2026_11-06-37.jpg",
			Lesson:   "2026-10-31",
			Time:     "11:06",
			Kind:     "доска",
			Topics:   []string{"десятичные дроби"},
			Title:    "Разряды",
			Summary:  "Цифры и разряды.",
			Board:    []string{"1 2 3"},
			Keywords: "разряды",
		}},
	}
}

func photoJSON(title string, topics, formulas []string) string {
	obj := map[string]any{
		"kind":     "доска",
		"topics":   topics,
		"title":    title,
		"summary":  "Краткое содержание кадра.",
		"board":    []string{"Строка с доски."},
		"keywords": "разряды дробь",
	}
	if formulas != nil {
		obj["formulas"] = formulas
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func lessonJSON(title, tag, text string) string {
	raw, err := json.Marshal(map[string]any{
		"title": title,
		"notes": []map[string]string{{"tag": tag, "text": text}},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func testClient(serverURL string, timeout time.Duration) *vision.Client {
	return vision.New(vision.Settings{
		BaseURL:   serverURL + "/v1",
		APIKey:    testKey,
		Model:     "demo-vision",
		MaxTokens: 400,
		Timeout:   timeout,
	})
}

func msk() *time.Location {
	return time.FixedZone("MSK", 3*60*60)
}

var (
	jpegA  = []byte{0xff, 0xd8, 0xff, 'a'}
	jpegB  = []byte{0xff, 0xd8, 0xff, 'b'}
	thumbA = []byte{1, 2, 3, 4}
)

func seedTwoDays(t *testing.T) *store.Store {
	t.Helper()
	st := openStore(t)
	loc := msk()
	ctx := context.Background()
	if _, err := st.Upsert(ctx, store.Incoming{
		ChatID: testChat, MessageID: 1,
		DateUnix: time.Date(2026, 10, 31, 11, 0, 0, 0, loc).Unix(),
		Text:     "ДЗ: таблица умножения", Kind: "message",
	}); err != nil {
		t.Fatal(err)
	}
	res, err := st.Upsert(ctx, store.Incoming{
		ChatID: testChat, MessageID: 2,
		DateUnix: time.Date(2026, 10, 31, 11, 6, 37, 0, loc).Unix(),
		Text:     "доска", Kind: "message",
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", FileName: "photos/photo_1@31-10-2026_11-06-37.jpg",
			Mime: "image/jpeg", Bytes: jpegA, Thumb: thumbA,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Message.Attachments[0].MediaID == nil {
		t.Fatal("no media")
	}
	if _, err := st.SetImageDescription(ctx, *res.Message.Attachments[0].MediaID, "сохранённое описание доски"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(ctx, store.Incoming{
		ChatID: testChat, MessageID: 3,
		DateUnix: time.Date(2026, 11, 7, 12, 0, 0, 0, loc).Unix(),
		Text:     "Анонс: системы уравнений", Kind: "message",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(ctx, store.Incoming{
		ChatID: testChat, MessageID: 4,
		DateUnix: time.Date(2026, 11, 7, 12, 30, 6, 0, loc).Unix(),
		Kind:     "message",
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", Mime: "image/jpeg", Bytes: jpegB,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

func seedOnePhoto(t *testing.T, image []byte, name, desc string) *store.Store {
	t.Helper()
	st := openStore(t)
	loc := msk()
	ctx := context.Background()
	res, err := st.Upsert(ctx, store.Incoming{
		ChatID: testChat, MessageID: 2,
		DateUnix: time.Date(2026, 10, 31, 11, 6, 37, 0, loc).Unix(),
		Text:     "ДЗ: таблица умножения", Kind: "message",
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", FileName: name, Mime: "image/jpeg", Bytes: image,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if desc != "" {
		if _, err := st.SetImageDescription(ctx, *res.Message.Attachments[0].MediaID, desc); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "eugene.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func readArchive(t *testing.T, dir string) Archive {
	t.Helper()
	archive, err := parseCatalogJS(mustRead(t, filepath.Join(dir, "js", "catalog.js")))
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func readSite(t *testing.T, dir string) Site {
	t.Helper()
	site, err := parseSiteJS(mustRead(t, filepath.Join(dir, "js", "site.js")))
	if err != nil {
		t.Fatal(err)
	}
	return site
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertNoChatID(t *testing.T, dir string) {
	t.Helper()
	id := "424242424242"
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if strings.Contains(path, id) {
			t.Errorf("chat id in path %s", path)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), id) {
			t.Errorf("chat id in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

package siteexport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/vision"
)

const catalogMaxTokens = 4096

// ErrModelRequired is returned when site export is asked to run without a configured model.
var ErrModelRequired = errors.New("для экспорта конспекта нужна настроенная модель (vision.base_url, api_key и model)")

// Options selects the chat and the directory that receives the site files.
// Dir is the site root, the same role as docs/ in the eugene repository.
type Options struct {
	ChatID   int64
	Location *time.Location
	Dir      string
}

// Result is a short summary. It does not include message text or the chat id.
type Result struct {
	Lessons int    `json:"lessons"`
	Photos  int    `json:"photos"`
	Dir     string `json:"dir"`
}

type shot struct {
	when        time.Time
	lessonID    string
	timeHM      string
	fileHint    string
	fileName    string
	mime        string
	bytes       []byte
	thumb       []byte
	caption     string
	description string
	dayText     string
}

var desktopPhoto = regexp.MustCompile(`(?i)^photo_\d+@\d{2}-\d{2}-\d{4}_\d{2}-\d{2}-\d{2}\.(?:jpe?g|png|webp|gif)$`)

// Export reads images from the archive, asks the model for catalog fields and
// lesson cards, checks the result, and only then writes files.
// A missing model, an unreachable model, or empty required fields leave the
// output directory unchanged.
func Export(ctx context.Context, st *store.Store, model *vision.Client, opt Options) (Result, error) {
	if strings.TrimSpace(opt.Dir) == "" {
		return Result{}, errors.New("site: нужен путь к каталогу")
	}
	if model == nil || !model.Enabled() {
		return Result{}, ErrModelRequired
	}
	if st == nil {
		return Result{}, errors.New("site: база не открыта")
	}
	if opt.Location == nil {
		opt.Location = time.UTC
	}
	dir, err := filepath.Abs(opt.Dir)
	if err != nil {
		return Result{}, err
	}
	info, statErr := os.Stat(dir)
	if statErr == nil && !info.IsDir() {
		return Result{}, fmt.Errorf("site: %s не каталог", dir)
	}
	if statErr != nil && !os.IsNotExist(statErr) {
		return Result{}, statErr
	}

	shots, err := loadShots(ctx, st, opt)
	if err != nil {
		return Result{}, err
	}
	if len(shots) == 0 {
		return Result{}, errors.New("в архиве нет картинок для конспекта")
	}
	archive, err := fillArchive(ctx, model, shots)
	if err != nil {
		return Result{}, err
	}
	if err := Validate(archive); err != nil {
		return Result{}, fmt.Errorf("проверка каталога не прошла: %w", err)
	}
	files, err := renderFiles(archive, shots)
	if err != nil {
		return Result{}, err
	}
	if err := publish(dir, files); err != nil {
		return Result{}, err
	}
	return Result{Lessons: len(archive.Lessons), Photos: len(archive.Photos), Dir: dir}, nil
}

func loadShots(ctx context.Context, st *store.Store, opt Options) ([]shot, error) {
	messages, err := listChat(ctx, st, opt.ChatID)
	if err != nil {
		return nil, err
	}
	var shots []shot
	seenMedia := map[int64]struct{}{}
	for _, msg := range messages {
		for _, att := range msg.Attachments {
			if att.Absent || att.MediaID == nil {
				continue
			}
			if _, ok := seenMedia[*att.MediaID]; ok {
				continue
			}
			mime, body, thumb, err := st.ImageBytes(ctx, *att.MediaID)
			if err != nil {
				return nil, err
			}
			if !isImageMIME(mime) || len(body) == 0 {
				continue
			}
			seenMedia[*att.MediaID] = struct{}{}
			when := time.Unix(msg.DateUnix, 0).In(opt.Location)
			shots = append(shots, shot{
				when:        when,
				lessonID:    when.Format("2006-01-02"),
				timeHM:      when.Format("15:04"),
				fileHint:    att.FileName,
				mime:        mime,
				bytes:       body,
				thumb:       thumb,
				caption:     strings.TrimSpace(msg.Text),
				description: strings.TrimSpace(att.Description),
			})
		}
	}
	assignNames(shots)
	for i := range shots {
		shots[i].dayText = dayTranscript(messages, shots[i].lessonID, opt.Location)
	}
	return shots, nil
}

func listChat(ctx context.Context, st *store.Store, chatID int64) ([]store.Message, error) {
	var all []store.Message
	offset := 0
	for {
		batch, total, err := st.ListMessages(ctx, 500, offset)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		for _, msg := range batch {
			if chatID != 0 && msg.ChatID != chatID {
				continue
			}
			all = append(all, msg)
		}
		offset += len(batch)
		if offset >= total {
			break
		}
	}
	return all, nil
}

func assignNames(shots []shot) {
	used := map[string]struct{}{}
	for i := range shots {
		ext := extOf(shots[i].mime, shots[i].fileHint)
		name, ok := desktopBase(shots[i].fileHint, ext)
		if !ok {
			name = fmt.Sprintf("photo_%d@%s%s", i+1, shots[i].when.Format("02-01-2006_15-04-05"), ext)
		}
		name = uniqueName(used, name)
		shots[i].fileName = name
	}
}

func desktopBase(fileName, ext string) (string, bool) {
	base := filepath.Base(strings.TrimSpace(fileName))
	if base == "." || base == string(filepath.Separator) || !desktopPhoto.MatchString(base) {
		return "", false
	}
	got := strings.ToLower(filepath.Ext(base))
	if got == ".jpeg" {
		got = ".jpg"
	}
	if got != ext {
		return "", false
	}
	if strings.EqualFold(filepath.Ext(base), ".jpeg") {
		base = strings.TrimSuffix(base, filepath.Ext(base)) + ".jpg"
	}
	return base, true
}

func uniqueName(used map[string]struct{}, name string) string {
	if _, ok := used[strings.ToLower(name)]; !ok {
		used[strings.ToLower(name)] = struct{}{}
		return name
	}
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s-%d%s", stem, n, ext)
		if _, ok := used[strings.ToLower(cand)]; ok {
			continue
		}
		used[strings.ToLower(cand)] = struct{}{}
		return cand
	}
}

func extOf(mime, fileName string) string {
	switch strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0])) {
	case "image/jpeg", "image/jpg", "image/pjpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".jpeg", ".jpg":
		return ".jpg"
	case ".png", ".webp", ".gif":
		return ext
	default:
		return ".jpg"
	}
}

func isImageMIME(mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	return strings.HasPrefix(mime, "image/") && !strings.HasPrefix(mime, "image/svg")
}

func dayTranscript(messages []store.Message, day string, loc *time.Location) string {
	var b strings.Builder
	for _, msg := range messages {
		if msg.Kind == "service" {
			continue
		}
		text := strings.TrimSpace(msg.Text)
		if text == "" {
			continue
		}
		when := time.Unix(msg.DateUnix, 0).In(loc)
		if when.Format("2006-01-02") != day {
			continue
		}
		line := when.Format("15:04") + " " + clipRunes(text, 500)
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		if utf8.RuneCountInString(b.String()) > 8000 {
			break
		}
	}
	if b.Len() == 0 {
		return "(нет текстовых сообщений)"
	}
	return b.String()
}

func clipRunes(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n])
}

func fillArchive(ctx context.Context, model *vision.Client, shots []shot) (Archive, error) {
	photos := make([]Photo, 0, len(shots))
	for i, shot := range shots {
		if err := ctx.Err(); err != nil {
			return Archive{}, err
		}
		id := fmt.Sprintf("%02d", i+1)
		text, err := model.Complete(ctx, photoPrompt(shot), shot.mime, shot.bytes, catalogMaxTokens)
		if err != nil {
			return Archive{}, fmt.Errorf("снимок %s: %w", id, err)
		}
		raw, err := extractJSON(text)
		if err != nil {
			return Archive{}, fmt.Errorf("снимок %s: %w", id, err)
		}
		photo, err := applyPhoto(Photo{
			ID:     id,
			File:   "photos/" + shot.fileName,
			Lesson: shot.lessonID,
			Time:   shot.timeHM,
		}, raw)
		if err != nil {
			return Archive{}, fmt.Errorf("снимок %s: %w", id, err)
		}
		if err := validatePhoto(photo, map[string]struct{}{photo.Lesson: {}}, map[string]struct{}{}); err != nil {
			return Archive{}, fmt.Errorf("проверка каталога не прошла: %w", err)
		}
		photos = append(photos, photo)
	}

	order := lessonOrder(photos)
	lessons := make([]Lesson, 0, len(order))
	dayText := map[string]string{}
	for _, shot := range shots {
		if _, ok := dayText[shot.lessonID]; !ok {
			dayText[shot.lessonID] = shot.dayText
		}
	}
	for _, id := range order {
		if err := ctx.Err(); err != nil {
			return Archive{}, err
		}
		text, err := model.Complete(ctx, lessonPrompt(id, photos, dayText[id]), "", nil, catalogMaxTokens)
		if err != nil {
			return Archive{}, fmt.Errorf("занятие %s: %w", id, err)
		}
		raw, err := extractJSON(text)
		if err != nil {
			return Archive{}, fmt.Errorf("занятие %s: %w", id, err)
		}
		lesson, err := applyLesson(id, raw)
		if err != nil {
			return Archive{}, fmt.Errorf("занятие %s: %w", id, err)
		}
		if err := validateLesson(lesson, map[string]struct{}{}); err != nil {
			return Archive{}, fmt.Errorf("проверка каталога не прошла: %w", err)
		}
		lessons = append(lessons, lesson)
	}
	return Archive{Lessons: lessons, Photos: photos}, nil
}

func lessonOrder(photos []Photo) []string {
	var ids []string
	seen := map[string]struct{}{}
	for _, photo := range photos {
		if _, ok := seen[photo.Lesson]; ok {
			continue
		}
		seen[photo.Lesson] = struct{}{}
		ids = append(ids, photo.Lesson)
	}
	return ids
}

func applyPhoto(base Photo, raw []byte) (Photo, error) {
	var parsed struct {
		Kind     string   `json:"kind"`
		Topics   []string `json:"topics"`
		Title    string   `json:"title"`
		Summary  string   `json:"summary"`
		Board    []string `json:"board"`
		Formulas []string `json:"formulas"`
		Keywords string   `json:"keywords"`
		Caption  string   `json:"caption"`
		Series   string   `json:"series"`
		Remark   string   `json:"remark"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Photo{}, errors.New("модель вернула не JSON")
	}
	base.Kind = strings.ToLower(strings.TrimSpace(parsed.Kind))
	base.Topics = cleanList(parsed.Topics)
	base.Title = strings.TrimSpace(parsed.Title)
	base.Summary = strings.TrimSpace(parsed.Summary)
	base.Board = cleanList(parsed.Board)
	if formulas := cleanList(parsed.Formulas); len(formulas) > 0 {
		base.Formulas = formulas
	}
	base.Keywords = strings.TrimSpace(parsed.Keywords)
	base.Caption = strings.TrimSpace(parsed.Caption)
	base.Series = strings.TrimSpace(parsed.Series)
	base.Remark = strings.TrimSpace(parsed.Remark)
	return base, nil
}

func applyLesson(id string, raw []byte) (Lesson, error) {
	var parsed struct {
		Title string `json:"title"`
		Notes []Note `json:"notes"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Lesson{}, errors.New("модель вернула не JSON")
	}
	lesson := Lesson{ID: id, Title: strings.TrimSpace(parsed.Title)}
	for _, note := range parsed.Notes {
		note.Tag = strings.TrimSpace(note.Tag)
		note.Text = strings.TrimSpace(note.Text)
		note.Href = strings.TrimSpace(note.Href)
		lesson.Notes = append(lesson.Notes, note)
	}
	return lesson, nil
}

func extractJSON(text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	text = strings.TrimSpace(text)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil, errors.New("модель вернула не JSON")
	}
	raw := []byte(text[start : end+1])
	if !json.Valid(raw) {
		return nil, errors.New("модель вернула не JSON")
	}
	return raw, nil
}

func topicOrder(photos []Photo) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, photo := range photos {
		for _, topic := range photo.Topics {
			topic = strings.TrimSpace(topic)
			if topic == "" {
				continue
			}
			if _, ok := seen[topic]; ok {
				continue
			}
			seen[topic] = struct{}{}
			out = append(out, topic)
		}
	}
	return out
}

func renderFiles(archive Archive, shots []shot) (map[string][]byte, error) {
	if len(shots) != len(archive.Photos) {
		return nil, errors.New("внутреннее: число снимков не сходится")
	}
	catalog, err := jsValue(catalogPrefix, archive)
	if err != nil {
		return nil, err
	}
	parsed, err := parseCatalogJS(catalog)
	if err != nil {
		return nil, err
	}
	if err := Validate(parsed); err != nil {
		return nil, fmt.Errorf("проверка каталога не прошла: %w", err)
	}
	site, err := buildSite(archive)
	if err != nil {
		return nil, fmt.Errorf("проверка каталога не прошла: %w", err)
	}
	siteJS, err := jsValue(sitePrefix, site)
	if err != nil {
		return nil, err
	}
	if _, err := parseSiteJS(siteJS); err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"js/catalog.js": catalog,
		"js/site.js":    siteJS,
	}
	for i, shot := range shots {
		rel := archive.Photos[i].File
		if err := safeRel(rel); err != nil {
			return nil, err
		}
		files[rel] = shot.bytes
		if strings.HasSuffix(strings.ToLower(rel), ".jpg") {
			thumbRel := strings.TrimSuffix(rel, path.Ext(rel)) + "_thumb.jpg"
			thumb := shot.thumb
			if len(thumb) == 0 {
				thumb = shot.bytes
			}
			files[thumbRel] = thumb
		}
	}
	return files, nil
}

func publish(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".site-tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	rels := make([]string, 0, len(files))
	for rel, data := range files {
		if err := safeRel(rel); err != nil {
			return err
		}
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
		rels = append(rels, rel)
	}
	sort.Slice(rels, func(i, j int) bool {
		return publishRank(rels[i]) < publishRank(rels[j]) || (publishRank(rels[i]) == publishRank(rels[j]) && rels[i] < rels[j])
	})
	for _, rel := range rels {
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		src := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	return nil
}

func publishRank(rel string) int {
	switch rel {
	case "js/catalog.js":
		return 2
	default:
		if strings.HasPrefix(rel, "js/") {
			return 1
		}
		return 0
	}
}

func safeRel(rel string) error {
	if rel == "" || path.IsAbs(rel) || strings.Contains(rel, "..") || strings.Contains(rel, "\\") {
		return fmt.Errorf("небезопасный путь %q", rel)
	}
	return nil
}

func jsValue(prefix string, value any) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(prefix)
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	raw := bytes.TrimRight(buf.Bytes(), "\n")
	return append(raw, ';', '\n'), nil
}

func parseCatalogJS(raw []byte) (Archive, error) {
	const marker = "window.ARCHIVE = "
	text := string(raw)
	i := strings.LastIndex(text, marker)
	if i < 0 {
		return Archive{}, errors.New("catalog.js: нет window.ARCHIVE")
	}
	body := strings.TrimSpace(text[i+len(marker):])
	body = strings.TrimSuffix(body, ";")
	var archive Archive
	if err := json.Unmarshal([]byte(body), &archive); err != nil {
		return Archive{}, fmt.Errorf("catalog.js: %w", err)
	}
	return archive, nil
}

const catalogPrefix = `/* Каталог конспекта: window.ARCHIVE = { lessons, photos }.
   Формат статической страницы https://github.com/isbur-tutorship/eugene
   Собирает команда eugene site. */
window.ARCHIVE = `

const sitePrefix = `/* Тексты страницы и порядок фильтров.
   Подключается скриптом после catalog.js и до app.js.
   В lede {count} — число снимков, {word} — «фотография», «фотографии» или «фотографий».
   kinds[].id совпадает с photo.kind, topics — со строками в photo.topics.
   Названия месяцев сюда не входят: склонение дат остаётся в app.js. */
window.SITE = `

func parseSiteJS(raw []byte) (Site, error) {
	const marker = "window.SITE = "
	text := string(raw)
	i := strings.LastIndex(text, marker)
	if i < 0 {
		return Site{}, errors.New("site.js: нет window.SITE")
	}
	body := strings.TrimSpace(text[i+len(marker):])
	body = strings.TrimSuffix(body, ";")
	var site Site
	if err := json.Unmarshal([]byte(body), &site); err != nil {
		return Site{}, fmt.Errorf("site.js: %w", err)
	}
	return site, nil
}

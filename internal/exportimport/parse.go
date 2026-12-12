// Package exportimport reads a Telegram Desktop native export (result.json plus media).
package exportimport

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// NotIncludedMarker is the placeholder Telegram Desktop writes when a file was not downloaded.
const NotIncludedMarker = "(File not included. Change data exporting settings to download.)"

const (
	ReasonNotIncluded = "not_included"
	ReasonMissing     = "missing"
)

// Document is one parsed result.json before files are read from disk.
type Document struct {
	Name     string
	Type     string
	ChatID   int64
	Messages []ParsedMessage
}

// ParsedMessage is one export message. Text is already joined into a string.
type ParsedMessage struct {
	MessageID        int64
	Type             string
	DateUnix         int64
	AuthorName       string
	AuthorID         int64
	Text             string
	ReplyToMessageID *int64
	GroupedID        *int64
	ServiceAction    string
	Attachments      []ParsedAttachment
}

// ParsedAttachment describes a file named in the export.
// Absent is set when the export itself says the file was not included.
// A relative path is filled in later, and a missing file becomes absent then.
type ParsedAttachment struct {
	Kind         string
	FileName     string
	Mime         string
	Size         int64
	Width        int
	Height       int
	RelativePath string
	ThumbPath    string
	Absent       bool
	AbsentReason string
	Image        bool
}

type rawExport struct {
	Name     string            `json:"name"`
	Type     string            `json:"type"`
	ID       int64             `json:"id"`
	Messages []json.RawMessage `json:"messages"`
}

type rawMessage struct {
	ID               int64           `json:"id"`
	Type             string          `json:"type"`
	Date             string          `json:"date"`
	DateUnix         json.RawMessage `json:"date_unixtime"`
	From             string          `json:"from"`
	FromID           string          `json:"from_id"`
	Actor            string          `json:"actor"`
	ActorID          string          `json:"actor_id"`
	Text             json.RawMessage `json:"text"`
	ReplyToMessageID *int64          `json:"reply_to_message_id"`
	GroupedID        *int64          `json:"grouped_id"`
	Action           string          `json:"action"`
	Photo            string          `json:"photo"`
	PhotoFileSize    int64           `json:"photo_file_size"`
	File             string          `json:"file"`
	FileName         string          `json:"file_name"`
	FileSize         int64           `json:"file_size"`
	MediaType        string          `json:"media_type"`
	MimeType         string          `json:"mime_type"`
	Width            int             `json:"width"`
	Height           int             `json:"height"`
	Thumbnail        string          `json:"thumbnail"`
}

// Parse reads result.json bytes. Personal-chat id is kept as the positive user id.
func Parse(data []byte) (Document, error) {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte{0xEF, 0xBB, 0xBF})
	var raw rawExport
	if err := json.Unmarshal(data, &raw); err != nil {
		return Document{}, fmt.Errorf("result.json: %w", err)
	}
	if raw.ID == 0 {
		return Document{}, fmt.Errorf("result.json: нет id чата")
	}
	doc := Document{Name: raw.Name, Type: raw.Type, ChatID: raw.ID}
	for _, blob := range raw.Messages {
		msg, err := parseMessage(blob)
		if err != nil {
			return Document{}, err
		}
		if msg.MessageID <= 0 {
			continue
		}
		doc.Messages = append(doc.Messages, msg)
	}
	return doc, nil
}

func parseMessage(blob json.RawMessage) (ParsedMessage, error) {
	var raw rawMessage
	if err := json.Unmarshal(blob, &raw); err != nil {
		return ParsedMessage{}, fmt.Errorf("сообщение: %w", err)
	}
	text, err := joinText(raw.Text)
	if err != nil {
		return ParsedMessage{}, fmt.Errorf("сообщение %d: %w", raw.ID, err)
	}
	unix, err := parseUnix(raw.DateUnix)
	if err != nil {
		return ParsedMessage{}, fmt.Errorf("сообщение %d: %w", raw.ID, err)
	}
	if unix == 0 && raw.Date != "" {
		unix = parseWallDate(raw.Date)
	}
	author := raw.From
	if author == "" {
		author = raw.Actor
	}
	authorID := parseActorID(raw.FromID)
	if authorID == 0 {
		authorID = parseActorID(raw.ActorID)
	}
	kind := raw.Type
	if kind == "" {
		kind = "message"
	}
	msg := ParsedMessage{
		MessageID:        raw.ID,
		Type:             kind,
		DateUnix:         unix,
		AuthorName:       author,
		AuthorID:         authorID,
		Text:             text,
		ReplyToMessageID: raw.ReplyToMessageID,
		GroupedID:        raw.GroupedID,
		ServiceAction:    raw.Action,
	}
	if strings.TrimSpace(raw.Photo) != "" {
		msg.Attachments = append(msg.Attachments, fileAttachment("photo", raw.Photo, raw.Photo, "image/jpeg", raw.PhotoFileSize, raw.Width, raw.Height, raw.Thumbnail, true))
	}
	if strings.TrimSpace(raw.File) != "" {
		kind := raw.MediaType
		if kind == "" {
			kind = "file"
		}
		name := raw.FileName
		if name == "" {
			name = raw.File
		}
		image := kind != "sticker" && isImage(raw.MimeType, name, raw.File)
		msg.Attachments = append(msg.Attachments, fileAttachment(kind, name, raw.File, raw.MimeType, raw.FileSize, raw.Width, raw.Height, raw.Thumbnail, image))
	}
	return msg, nil
}

func fileAttachment(kind, name, rel, mime string, size int64, width, height int, thumb string, image bool) ParsedAttachment {
	att := ParsedAttachment{
		Kind: kind, FileName: name, Mime: mime, Size: size, Width: width, Height: height,
		RelativePath: rel, ThumbPath: thumb, Image: image,
	}
	if notIncluded(rel) {
		att.Absent = true
		att.AbsentReason = ReasonNotIncluded
		att.RelativePath = ""
		att.Image = false
	}
	if notIncluded(thumb) {
		att.ThumbPath = ""
	}
	return att
}

func notIncluded(value string) bool {
	return strings.Contains(value, "File not included")
}

// joinText accepts a JSON string or an array of strings and entity objects.
func joinText(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", err
		}
		return text, nil
	}
	if raw[0] != '[' {
		return "", fmt.Errorf("text: ожидалась строка или массив")
	}
	var parts []json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, part := range parts {
		part = bytes.TrimSpace(part)
		if len(part) == 0 {
			continue
		}
		if part[0] == '"' {
			var text string
			if err := json.Unmarshal(part, &text); err != nil {
				return "", err
			}
			b.WriteString(text)
			continue
		}
		var obj struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(part, &obj); err != nil {
			return "", err
		}
		b.WriteString(obj.Text)
	}
	return b.String(), nil
}

func parseUnix(raw json.RawMessage) (int64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, err
		}
		if strings.TrimSpace(text) == "" {
			return 0, nil
		}
		return strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, err
	}
	return n, nil
}

func parseWallDate(value string) int64 {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05"} {
		if ts, err := time.Parse(layout, value); err == nil {
			return ts.Unix()
		}
	}
	return 0
}

func parseActorID(raw string) int64 {
	raw = strings.TrimSpace(raw)
	i := 0
	for i < len(raw) && (raw[i] < '0' || raw[i] > '9') {
		i++
	}
	if i >= len(raw) {
		return 0
	}
	n, err := strconv.ParseInt(raw[i:], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func isImage(mime, name, rel string) bool {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if strings.HasPrefix(mime, "image/") {
		return true
	}
	for _, candidate := range []string{name, rel} {
		switch strings.ToLower(filepath.Ext(candidate)) {
		case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp":
			return true
		}
	}
	return false
}

// ReadAttachment loads an image (and optional thumbnail) from the export directory.
// A missing file is recorded as absent and is not an error: the message is still saved.
func ReadAttachment(root string, att ParsedAttachment) (ParsedAttachment, []byte, []byte, error) {
	if att.Absent || att.RelativePath == "" {
		return att, nil, nil, nil
	}
	body, err := readRel(root, att.RelativePath)
	if err != nil {
		if errorsIsMissing(err) {
			att.Absent = true
			att.AbsentReason = ReasonMissing
			att.Image = false
			return att, nil, nil, nil
		}
		return att, nil, nil, err
	}
	var thumb []byte
	if att.ThumbPath != "" && !notIncluded(att.ThumbPath) {
		thumb, err = readRel(root, att.ThumbPath)
		if err != nil {
			if !errorsIsMissing(err) {
				return att, nil, nil, err
			}
			thumb = nil
		}
	}
	if !att.Image {
		return att, nil, nil, nil
	}
	if len(body) == 0 {
		att.Absent = true
		att.AbsentReason = ReasonMissing
		return att, nil, nil, nil
	}
	return att, body, thumb, nil
}

func errorsIsMissing(err error) bool {
	return os.IsNotExist(err)
}

func readRel(root, rel string) ([]byte, error) {
	full, err := safeJoin(root, rel)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(full)
}

func safeJoin(root, rel string) (string, error) {
	rel = strings.ReplaceAll(rel, "\\", "/")
	cleaned := path.Clean("/" + rel)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("путь вне экспорта: %s", rel)
	}
	root = filepath.Clean(root)
	full := filepath.Join(root, filepath.FromSlash(cleaned))
	relCheck, err := filepath.Rel(root, full)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("путь вне экспорта: %s", rel)
	}
	return full, nil
}

// ExtractZip unpacks a Telegram export archive into dest and returns the directory
// that contains result.json. Paths that escape the archive are rejected.
func ExtractZip(zipPath, dest string) (string, error) {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("zip: %w", err)
	}
	defer reader.Close()
	const maxBytes int64 = 1 << 30
	var written int64
	for _, file := range reader.File {
		name, err := safeZipName(file.Name)
		if err != nil {
			return "", err
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if written+int64(file.UncompressedSize64) > maxBytes {
			return "", fmt.Errorf("zip больше 1 ГБ")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		src, err := file.Open()
		if err != nil {
			return "", err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = src.Close()
			return "", err
		}
		n, err := io.Copy(out, io.LimitReader(src, maxBytes-written+1))
		_ = src.Close()
		closeErr := out.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		written += n
		if written > maxBytes {
			return "", fmt.Errorf("zip больше 1 ГБ")
		}
	}
	return findResultDir(dest)
}

func safeZipName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("небезопасный путь в архиве: %s", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", fmt.Errorf("небезопасный путь в архиве: %s", name)
		}
	}
	cleaned := path.Clean(name)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("небезопасный путь в архиве: %s", name)
	}
	return cleaned, nil
}

func findResultDir(root string) (string, error) {
	var found string
	var depth = 1 << 20
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(d.Name(), "result.json") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		n := strings.Count(rel, string(filepath.Separator))
		if n < depth {
			depth = n
			found = filepath.Dir(path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("в экспорте нет result.json")
	}
	return found, nil
}

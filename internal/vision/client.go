// Package vision calls an OpenAI-compatible chat completions endpoint to describe an image.
// The API key is sent only in the Authorization header and is stripped from errors.
package vision

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultPrompt is used when the config leaves the prompt empty.
	DefaultPrompt = "Опиши изображение кратко по-русски: что на нём изображено и какой текст виден."

	placeholderKey   = "YOUR_API_KEY"
	placeholderModel = "YOUR_MODEL"
	maxDescription   = 4000
)

var bearerRE = regexp.MustCompile(`(?i)bearer\s+\S+`)

// Settings is a copy of the vision block. An empty key, model, or base URL disables calls.
type Settings struct {
	BaseURL   string
	APIKey    string
	Model     string
	Prompt    string
	MaxTokens int
	Timeout   time.Duration
	Detail    string
}

// Client talks to one OpenAI-compatible server.
type Client struct {
	settings Settings
	http     *http.Client
}

// New builds a client. Describe does nothing useful until Enabled is true.
func New(s Settings) *Client {
	s.BaseURL = strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	s.APIKey = strings.TrimSpace(s.APIKey)
	s.Model = strings.TrimSpace(s.Model)
	s.Prompt = strings.TrimSpace(s.Prompt)
	s.Detail = strings.ToLower(strings.TrimSpace(s.Detail))
	if s.Prompt == "" {
		s.Prompt = DefaultPrompt
	}
	if s.MaxTokens <= 0 {
		s.MaxTokens = 400
	}
	if s.Timeout <= 0 {
		s.Timeout = 90 * time.Second
	}
	return &Client{
		settings: s,
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Enabled is false when credentials are missing or still the example placeholders.
func (c *Client) Enabled() bool {
	if c == nil {
		return false
	}
	s := c.settings
	if s.BaseURL == "" || s.APIKey == "" || s.Model == "" {
		return false
	}
	if s.APIKey == placeholderKey || s.Model == placeholderModel {
		return false
	}
	return true
}

// Describe sends one image and returns the model's text.
// Network errors, HTTP errors, and empty or unusable bodies are returned as errors.
// The API key is not included in the error text.
func (c *Client) Describe(ctx context.Context, mime string, image []byte) (string, error) {
	if !c.Enabled() {
		return "", errors.New("модель не настроена")
	}
	if len(image) == 0 {
		return "", errors.New("пустой файл изображения")
	}
	return c.complete(ctx, c.settings.Prompt, mime, image, c.settings.MaxTokens, maxDescription)
}

// Complete sends a custom prompt. image may be empty for a text-only call.
// maxTokens is capped at 4096; zero uses the client's configured limit.
// The returned text is not clipped to the short description length.
// The API key is removed from errors and from the returned text.
func (c *Client) Complete(ctx context.Context, prompt, mime string, image []byte, maxTokens int) (string, error) {
	if !c.Enabled() {
		return "", errors.New("модель не настроена")
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", errors.New("пустой запрос к модели")
	}
	if maxTokens <= 0 {
		maxTokens = c.settings.MaxTokens
	}
	if maxTokens > 4096 {
		maxTokens = 4096
	}
	text, err := c.complete(ctx, prompt, mime, image, maxTokens, 1<<16)
	if err != nil {
		return "", err
	}
	return Redact(c.settings.APIKey, text), nil
}

func (c *Client) complete(ctx context.Context, prompt, mime string, image []byte, maxTokens, textLimit int) (string, error) {
	payload, err := c.requestBody(prompt, mime, image, maxTokens)
	if err != nil {
		return "", c.redactErr(err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.settings.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.endpoint(), bytes.NewReader(payload))
	if err != nil {
		return "", c.redactErr(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.settings.APIKey)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", c.redactErr(fmt.Errorf("модель недоступна: %w", err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", c.redactErr(fmt.Errorf("модель: не удалось прочитать ответ: %w", err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", c.redactErr(fmt.Errorf("модель: HTTP %d: %s", resp.StatusCode, clip(string(body), 300)))
	}
	text, err := parseChatText(body, textLimit)
	if err != nil {
		return "", c.redactErr(err)
	}
	return text, nil
}

func (c *Client) endpoint() string {
	base := c.settings.BaseURL
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

func (c *Client) requestBody(prompt, mime string, image []byte, maxTokens int) ([]byte, error) {
	content := []any{
		map[string]any{"type": "text", "text": prompt},
	}
	if len(image) > 0 {
		mime = strings.TrimSpace(strings.Split(mime, ";")[0])
		if mime == "" {
			mime = "application/octet-stream"
		}
		imageURL := map[string]string{
			"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(image),
		}
		if c.settings.Detail != "" {
			imageURL["detail"] = c.settings.Detail
		}
		content = append(content, map[string]any{"type": "image_url", "image_url": imageURL})
	}
	payload := map[string]any{
		"model": c.settings.Model,
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": content,
			},
		},
		"max_tokens": maxTokens,
	}
	return json.Marshal(payload)
}

func (c *Client) redactErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(Redact(c.settings.APIKey, err.Error()))
}

// Redact removes an API key and bearer tokens from text that might be logged or returned.
func Redact(secret, text string) string {
	if len(secret) >= 8 {
		text = strings.ReplaceAll(text, secret, "[скрыто]")
	}
	return bearerRE.ReplaceAllString(text, "Bearer [скрыто]")
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func parseChatText(body []byte, textLimit int) (string, error) {
	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("модель: непригодный ответ")
	}
	if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" && len(parsed.Choices) == 0 {
		return "", fmt.Errorf("модель: %s", clip(parsed.Error.Message, 300))
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("модель: пустой ответ")
	}
	text, err := contentText(parsed.Choices[0].Message.Content)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("модель: пустое описание")
	}
	if textLimit > 0 && utf8.RuneCountInString(text) > textLimit {
		text = string([]rune(text)[:textLimit])
	}
	return text, nil
}

func contentText(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", errors.New("модель: пустое описание")
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", errors.New("модель: непригодный ответ")
		}
		return text, nil
	}
	if raw[0] == '[' {
		var parts []contentPart
		if err := json.Unmarshal(raw, &parts); err != nil {
			return "", errors.New("модель: непригодный ответ")
		}
		var b strings.Builder
		for _, part := range parts {
			piece := strings.TrimSpace(part.Text)
			if piece == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(piece)
		}
		return b.String(), nil
	}
	return "", errors.New("модель: непригодный ответ")
}

func clip(text string, n int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n])
}

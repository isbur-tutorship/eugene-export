// Package config loads the archive client settings from a JSON file.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	placeholderHash         = "YOUR_API_HASH"
	placeholderVisionKey    = "YOUR_API_KEY"
	placeholderVisionModel  = "YOUR_MODEL"
	defaultVisionPrompt     = "Опиши изображение кратко по-русски: что на нём изображено и какой текст виден."
	defaultVisionMaxTokens  = 400
	defaultVisionTimeoutSec = 90
)

// Proxy is an optional SOCKS5 dialer for MTProto.
type Proxy struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Schedule is the local clock time of the daily sync.
type Schedule struct {
	Hour   int `json:"hour"`
	Minute int `json:"minute"`
}

// History bounds one messages.getHistory (or forum-topic) pass.
// There is no lookback window and no page cap: an incomplete read must fail
// instead of pretending the older history was collected.
type History struct {
	PageLimit           int `json:"page_limit"`
	FloodWaitMaxSeconds int `json:"flood_wait_max_seconds"`
}

// Vision is an optional OpenAI-compatible chat model used to describe images.
// Descriptions stay off unless BaseURL, APIKey, and Model are all set to real values.
type Vision struct {
	BaseURL        string `json:"base_url"`
	APIKey         string `json:"api_key"`
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	MaxTokens      int    `json:"max_tokens"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Detail         string `json:"detail"`
}

// Config is the process configuration. API credentials live here as placeholders
// in the example file; do not commit a filled-in copy.
type Config struct {
	APIID         int
	APIHash       string
	SessionPath   string
	Proxy         Proxy
	ChatID        int64
	TopicTopMsgID int
	HTTPAddr      string
	DBPath        string
	Timezone      string
	Location      *time.Location
	Schedule      Schedule
	History       History
	Vision        Vision

	visionEnabled bool
}

type fileConfig struct {
	APIID         int       `json:"api_id"`
	APIHash       string    `json:"api_hash"`
	SessionPath   string    `json:"session_path"`
	Proxy         *Proxy    `json:"proxy"`
	ChatID        *int64    `json:"chat_id"`
	TopicTopMsgID *int      `json:"topic_top_msg_id"`
	HTTPAddr      string    `json:"http_addr"`
	DBPath        string    `json:"db_path"`
	Timezone      string    `json:"timezone"`
	Schedule      *Schedule `json:"schedule"`
	History       *History  `json:"history"`
	Vision        *Vision   `json:"vision"`
}

// Load reads path and resolves relative session and database paths against the
// config file's directory.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("не удалось прочитать конфиг: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var file fileConfig
	if err := dec.Decode(&file); err != nil {
		return Config{}, fmt.Errorf("конфиг: %w", err)
	}
	cfg := Config{
		APIID:       file.APIID,
		APIHash:     strings.TrimSpace(file.APIHash),
		SessionPath: defaultString(file.SessionPath, "eugene.session.json"),
		HTTPAddr:    defaultString(file.HTTPAddr, "127.0.0.1:8797"),
		DBPath:      defaultString(file.DBPath, "eugene.sqlite"),
		Timezone:    defaultString(file.Timezone, "Europe/Moscow"),
		Schedule:    Schedule{Hour: 9, Minute: 0},
		History: History{
			PageLimit:           100,
			FloodWaitMaxSeconds: 60,
		},
	}
	if file.Proxy != nil {
		cfg.Proxy = *file.Proxy
	}
	if file.ChatID != nil {
		cfg.ChatID = *file.ChatID
	}
	if file.TopicTopMsgID != nil {
		cfg.TopicTopMsgID = *file.TopicTopMsgID
	}
	if file.Schedule != nil {
		cfg.Schedule = *file.Schedule
	}
	if file.History != nil {
		cfg.History = *file.History
	}
	if file.Vision != nil {
		cfg.Vision = *file.Vision
	}
	visionOn, err := cfg.Vision.prepare()
	if err != nil {
		return Config{}, err
	}
	cfg.visionEnabled = visionOn
	if cfg.ChatID == 0 {
		return Config{}, fmt.Errorf("chat_id не задан")
	}
	// A positive id is a user (personal chat). It is not rewritten into a
	// -100… channel id. A basic group stays a plain negative id. Only a
	// -100… id is a supergroup or channel.
	if cfg.TopicTopMsgID < 0 {
		return Config{}, fmt.Errorf("topic_top_msg_id должен быть 0 (весь чат) или положительным id темы")
	}
	if cfg.Schedule.Hour < 0 || cfg.Schedule.Hour > 23 || cfg.Schedule.Minute < 0 || cfg.Schedule.Minute > 59 {
		return Config{}, fmt.Errorf("schedule: час 0-23 и минута 0-59")
	}
	if cfg.History.PageLimit < 1 || cfg.History.PageLimit > 100 {
		return Config{}, fmt.Errorf("history.page_limit должен быть от 1 до 100")
	}
	if cfg.History.FloodWaitMaxSeconds < 0 || cfg.History.FloodWaitMaxSeconds > 24*60*60 {
		return Config{}, fmt.Errorf("history.flood_wait_max_seconds должен быть от 0 до 86400")
	}
	if _, _, err := net.SplitHostPort(cfg.HTTPAddr); err != nil {
		return Config{}, fmt.Errorf("http_addr: %w", err)
	}
	if cfg.Proxy.Enabled {
		if strings.TrimSpace(cfg.Proxy.Host) == "" {
			return Config{}, fmt.Errorf("proxy.host пуст")
		}
		if cfg.Proxy.Port < 1 || cfg.Proxy.Port > 65535 {
			return Config{}, fmt.Errorf("proxy.port должен быть от 1 до 65535")
		}
	}
	loc, err := loadLocation(cfg.Timezone)
	if err != nil {
		return Config{}, err
	}
	cfg.Location = loc

	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return Config{}, err
	}
	cfg.SessionPath = resolve(base, cfg.SessionPath)
	cfg.DBPath = resolve(base, cfg.DBPath)
	return cfg, nil
}

// VisionEnabled reports whether image descriptions should call the model.
// A config without vision, or with only the example placeholders, is disabled.
func (c Config) VisionEnabled() bool {
	return c.visionEnabled
}

// RequireAPI rejects missing credentials before any network call.
func (c Config) RequireAPI() error {
	if c.APIID <= 0 {
		return fmt.Errorf("api_id должен быть положительным числом с https://my.telegram.org")
	}
	if c.APIHash == "" || c.APIHash == placeholderHash {
		return fmt.Errorf("api_hash должен быть вашим ключом с https://my.telegram.org")
	}
	return nil
}

// prepare fills defaults and decides whether the model is configured.
// All three of base_url, api_key, and model must be real values, or none of them.
// Placeholders from config.example.json count as unset.
func (v *Vision) prepare() (bool, error) {
	v.BaseURL = strings.TrimSpace(v.BaseURL)
	v.APIKey = strings.TrimSpace(v.APIKey)
	v.Model = strings.TrimSpace(v.Model)
	v.Prompt = strings.TrimSpace(v.Prompt)
	v.Detail = strings.ToLower(strings.TrimSpace(v.Detail))
	if v.Prompt == "" {
		v.Prompt = defaultVisionPrompt
	}
	if v.MaxTokens == 0 {
		v.MaxTokens = defaultVisionMaxTokens
	}
	if v.TimeoutSeconds == 0 {
		v.TimeoutSeconds = defaultVisionTimeoutSec
	}
	baseSet := v.BaseURL != ""
	keySet := v.APIKey != "" && v.APIKey != placeholderVisionKey
	modelSet := v.Model != "" && v.Model != placeholderVisionModel
	if !baseSet && !keySet && !modelSet {
		return false, nil
	}
	if !baseSet || !keySet || !modelSet {
		return false, fmt.Errorf("vision: укажите base_url, api_key и model — либо оставьте их пустыми, чтобы работать без описаний")
	}
	parsed, err := url.Parse(v.BaseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false, fmt.Errorf("vision.base_url: нужен адрес http или https")
	}
	if v.MaxTokens < 1 || v.MaxTokens > 4096 {
		return false, fmt.Errorf("vision.max_tokens должен быть от 1 до 4096")
	}
	if v.TimeoutSeconds < 1 || v.TimeoutSeconds > 600 {
		return false, fmt.Errorf("vision.timeout_seconds должен быть от 1 до 600")
	}
	switch v.Detail {
	case "", "auto", "low", "high":
	default:
		return false, fmt.Errorf("vision.detail должен быть auto, low, high или пустым")
	}
	return true, nil
}

func loadLocation(name string) (*time.Location, error) {
	if strings.EqualFold(name, "Local") {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("неизвестный часовой пояс %q (IANA, например Europe/Moscow, или Local)", name)
	}
	return loc, nil
}

func resolve(base, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

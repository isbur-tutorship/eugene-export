package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleFileKeepsPersonalChatID(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatID != 1 {
		t.Fatalf("positive chat_id must stay a user id, got %d", cfg.ChatID)
	}
	if cfg.TopicTopMsgID != 0 {
		t.Fatalf("topic %d", cfg.TopicTopMsgID)
	}
	if cfg.Schedule.Hour != 9 || cfg.Timezone != "Europe/Moscow" || cfg.HTTPAddr != "127.0.0.1:8797" {
		t.Fatalf("schedule/http %+v %s %s", cfg.Schedule, cfg.Timezone, cfg.HTTPAddr)
	}
	if cfg.History.PageLimit != 100 || cfg.History.FloodWaitMaxSeconds != 60 {
		t.Fatalf("history %+v", cfg.History)
	}
	if cfg.Proxy.Enabled || cfg.Proxy.Port != 1080 {
		t.Fatalf("proxy %+v", cfg.Proxy)
	}
	if !strings.HasSuffix(cfg.DBPath, "eugene.sqlite") || !filepath.IsAbs(cfg.DBPath) {
		t.Fatalf("db %s", cfg.DBPath)
	}
	if !strings.HasSuffix(cfg.SessionPath, "eugene.session.json") {
		t.Fatalf("session %s", cfg.SessionPath)
	}
	if err := cfg.RequireAPI(); err == nil {
		t.Fatal("placeholder credentials must be rejected")
	}
	if cfg.VisionEnabled() {
		t.Fatal("example placeholders must not enable vision")
	}
	if cfg.Vision.APIKey != "YOUR_API_KEY" || cfg.Vision.Model != "YOUR_MODEL" || cfg.Vision.BaseURL != "" {
		t.Fatalf("vision placeholders %+v", cfg.Vision)
	}
}

func TestPositiveIDIsNotRewrittenToChannel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{
	  "api_id": 1,
	  "api_hash": "abc",
	  "chat_id": 424242,
	  "topic_top_msg_id": 0,
	  "timezone": "UTC",
	  "schedule": {"hour": 0, "minute": 5}
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatID != 424242 {
		t.Fatalf("chat %d", cfg.ChatID)
	}
	if err := cfg.RequireAPI(); err != nil {
		t.Fatal(err)
	}
}

func TestChannelAndGroupIDsPassThrough(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	for _, id := range []string{"-100111222333", "-555"} {
		body := `{"api_id": 1, "api_hash": "abc", "chat_id": ` + id + `, "timezone": "UTC"}`
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(id, err)
		}
		if cfg.TopicTopMsgID != 0 {
			t.Fatalf("%s topic %d", id, cfg.TopicTopMsgID)
		}
	}
}

func TestUnknownFieldAndBadProxy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"chat_id": 1, "search_query": "#вакансия"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("unknown field")
	}
	bad := `{"chat_id": 1, "proxy": {"enabled": true, "host": "", "port": 0}}`
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("bad proxy")
	}
	if err := os.WriteFile(path, []byte(`{"chat_id": 1, "topic_top_msg_id": -3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("negative topic")
	}
}

func TestVisionConfigOptional(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	old := `{"api_id": 1, "api_hash": "abc", "chat_id": 424242, "timezone": "UTC"}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.VisionEnabled() || cfg.ChatID != 424242 {
		t.Fatalf("old config %+v enabled %v", cfg.Vision, cfg.VisionEnabled())
	}

	partial := `{"chat_id": 1, "timezone": "UTC", "vision": {"base_url": "http://127.0.0.1:9/v1", "api_key": "YOUR_API_KEY", "model": "demo"}}`
	if err := os.WriteFile(path, []byte(partial), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("partial vision")
	}

	unknown := `{"chat_id": 1, "timezone": "UTC", "vision": {"base_url": "", "api_key": "", "model": "", "extra": 1}}`
	if err := os.WriteFile(path, []byte(unknown), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("unknown vision field")
	}

	full := `{
	  "chat_id": 1,
	  "timezone": "UTC",
	  "vision": {
	    "base_url": "http://127.0.0.1:9/v1",
	    "api_key": "sk-test-vision-key-0123456789",
	    "model": "demo-vision",
	    "detail": "low"
	  }
	}`
	if err := os.WriteFile(path, []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.VisionEnabled() || cfg.Vision.Model != "demo-vision" || cfg.Vision.Detail != "low" {
		t.Fatalf("%+v", cfg.Vision)
	}
	if cfg.Vision.MaxTokens != 400 || cfg.Vision.TimeoutSeconds != 90 || cfg.Vision.Prompt == "" {
		t.Fatalf("defaults %+v", cfg.Vision)
	}
	badDetail := `{"chat_id": 1, "timezone": "UTC", "vision": {"base_url": "http://127.0.0.1:9/v1", "api_key": "sk-test-vision-key-0123456789", "model": "demo", "detail": "huge"}}`
	if err := os.WriteFile(path, []byte(badDetail), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("bad detail")
	}
}

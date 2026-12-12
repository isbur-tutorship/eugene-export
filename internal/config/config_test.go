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

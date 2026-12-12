package main

import (
	"testing"

	"github.com/isbur-tutorship/eugene-export/internal/config"
)

func TestParseLoginFlags(t *testing.T) {
	phone, err := parseLoginFlags([]string{"--phone", "+79990001122"})
	if err != nil {
		t.Fatal(err)
	}
	if phone != "+79990001122" {
		t.Fatalf("phone %q", phone)
	}
	phone, err = parseLoginFlags(nil)
	if err != nil || phone != "" {
		t.Fatalf("empty %q %v", phone, err)
	}
	if _, err := parseLoginFlags([]string{"--phone"}); err == nil {
		t.Fatal("missing value")
	}
	if _, err := parseLoginFlags([]string{"extra"}); err == nil {
		t.Fatal("extra arg")
	}
}

func TestParseSiteArgs(t *testing.T) {
	path, err := parseSiteArgs([]string{"/tmp/site"})
	if err != nil || path != "/tmp/site" {
		t.Fatalf("%q %v", path, err)
	}
	if _, err := parseSiteArgs(nil); err == nil {
		t.Fatal("missing path")
	}
	if _, err := parseSiteArgs([]string{"a", "b"}); err == nil {
		t.Fatal("extra")
	}
}

func TestParseImportArgs(t *testing.T) {
	path, err := parseImportArgs([]string{"/tmp/export"})
	if err != nil || path != "/tmp/export" {
		t.Fatalf("%q %v", path, err)
	}
	if _, err := parseImportArgs(nil); err == nil {
		t.Fatal("missing path")
	}
	if _, err := parseImportArgs([]string{"a", "b"}); err == nil {
		t.Fatal("extra")
	}
}

func TestVisionStaysOffWithoutCredentials(t *testing.T) {
	svc := newService(config.Config{}, nil)
	if svc.Vision == nil || svc.Vision.Enabled() {
		t.Fatal("empty vision config should stay off")
	}
	svc = newService(config.Config{Vision: config.Vision{
		BaseURL: "http://127.0.0.1:9/v1",
		APIKey:  "YOUR_API_KEY",
		Model:   "YOUR_MODEL",
	}}, nil)
	if svc.Vision.Enabled() {
		t.Fatal("example placeholders should stay off")
	}
}

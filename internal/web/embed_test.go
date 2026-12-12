package web

import (
	"strings"
	"testing"
)

func TestShellIsEmbedded(t *testing.T) {
	for _, name := range []string{
		"static/index.html",
		"static/app.js",
		"static/app.css",
		"static/sw.js",
		"static/manifest.webmanifest",
		"static/icon-192.png",
		"static/icon-512.png",
	} {
		info, err := Static.Open(name)
		if err != nil {
			t.Fatal(name, err)
		}
		stat, err := info.Stat()
		_ = info.Close()
		if err != nil || stat.Size() == 0 {
			t.Fatalf("%s empty", name)
		}
	}
}

func TestArchiveShellHasNoVacancySelection(t *testing.T) {
	js, err := Static.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(js)
	for _, needle := range []string{"/api/sync", "/api/import", "/api/media/", "/api/describe"} {
		if !strings.Contains(body, needle) {
			t.Fatalf("shell missing %q", needle)
		}
	}
	for _, gone := range []string{"Отобранные", "В отобранные", "Убрать из отобранных", "/api/vacancies"} {
		if strings.Contains(body, gone) {
			t.Fatalf("shell still has %q", gone)
		}
	}
	html, err := Static.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	if strings.Contains(page, "Вакансии") {
		t.Fatal("title still says vacancies")
	}
	if !strings.Contains(page, "Синхронизировать") {
		t.Fatal("sync button missing")
	}
	if !strings.Contains(page, "Описать картинки") {
		t.Fatal("describe button missing")
	}
}

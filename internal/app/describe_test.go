package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/vision"
)

const testKey = "sk-test-vision-key-0123456789"

func TestImportSkipsDescriptionsWithoutCredentials(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		t.Error("model was called without credentials")
	}))
	defer srv.Close()
	svc := testService(t, vision.New(vision.Settings{BaseURL: srv.URL + "/v1", Model: "demo-vision"}))
	root := writePhotos(t, map[string][]byte{"a.jpg": []byte{0xff, 0xd8, 0xff, 'a'}})
	report, err := svc.Import(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if report.Added != 1 || report.Described != 0 || report.DescribeFailed != 0 || hits != 0 {
		t.Fatalf("%+v hits %d", report, hits)
	}
	msgs, _, err := svc.Store.ListMessages(context.Background(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Text != "кадр" || len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0].Description != "" {
		t.Fatalf("%+v", msgs)
	}
	if msgs[0].Attachments[0].MediaID == nil {
		t.Fatal("image was not stored")
	}
	mime, body, err := svc.Store.Media(context.Background(), *msgs[0].Attachments[0].MediaID)
	if err != nil || mime != "image/jpeg" || string(body) != string([]byte{0xff, 0xd8, 0xff, 'a'}) {
		t.Fatalf("blob %s %q %v", mime, body, err)
	}
}

func TestImportContinuesWhenVisionServerFails(t *testing.T) {
	var mu sync.Mutex
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		n := hits
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("authorization header")
		}
		switch n {
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"` + testKey + ` denied"}}`))
		case 2:
			_, _ = w.Write([]byte(`{"choices":[]}`))
		default:
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"доска и формула"}}]}`))
		}
	}))
	defer srv.Close()

	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	svc := testService(t, visionClient(srv))
	root := writePhotos(t, map[string][]byte{
		"a.jpg": []byte{0xff, 0xd8, 0xff, 'a'},
		"b.jpg": []byte{0xff, 0xd8, 0xff, 'b'},
		"c.jpg": []byte{0xff, 0xd8, 0xff, 'c'},
	})
	report, err := svc.Import(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if report.Added != 3 || report.Described != 1 || report.DescribeFailed != 2 {
		t.Fatalf("%+v", report)
	}
	if hits != 3 {
		t.Fatalf("hits %d", hits)
	}
	if strings.Contains(logs.String(), testKey) {
		t.Fatal("log contains the api key")
	}
	msgs, total, err := svc.Store.ListMessages(context.Background(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("rolled back? %d", total)
	}
	byName := map[string]string{}
	for _, msg := range msgs {
		if len(msg.Attachments) != 1 || msg.Attachments[0].MediaID == nil {
			t.Fatalf("missing image %+v", msg)
		}
		mime, body, err := svc.Store.Media(context.Background(), *msg.Attachments[0].MediaID)
		if err != nil || mime != "image/jpeg" || len(body) != 4 {
			t.Fatalf("blob %+v %s %v", msg.Attachments[0], mime, err)
		}
		byName[msg.Attachments[0].FileName] = msg.Attachments[0].Description
	}
	if byName["photos/a.jpg"] != "" || byName["photos/b.jpg"] != "" || byName["photos/c.jpg"] != "доска и формула" {
		t.Fatalf("descriptions %+v", byName)
	}
}

func TestDescribePassSkipsImagesThatAlreadyHaveText(t *testing.T) {
	var hits int
	var sawA, sawB, sawPDF bool
	jpegA := []byte{0xff, 0xd8, 0xff, 'A'}
	jpegB := []byte{0xff, 0xd8, 0xff, 'B'}
	pdf := []byte("%PDF-1.4")
	encA := base64.StdEncoding.EncodeToString(jpegA)
	encB := base64.StdEncoding.EncodeToString(jpegB)
	encPDF := base64.StdEncoding.EncodeToString(pdf)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		text := string(body)
		if strings.Contains(text, testKey) {
			t.Error("key in request body")
		}
		if strings.Contains(text, encA) {
			sawA = true
		}
		if strings.Contains(text, encB) {
			sawB = true
		}
		if strings.Contains(text, encPDF) {
			sawPDF = true
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"свежее описание"}}]}`))
	}))
	defer srv.Close()

	svc := testService(t, visionClient(srv))
	ctx := context.Background()
	first := mustUpsert(t, svc.Store, 1, "photo", "image/jpeg", "a.jpg", jpegA)
	second := mustUpsert(t, svc.Store, 2, "photo", "image/jpeg", "b.jpg", jpegB)
	_ = mustUpsert(t, svc.Store, 3, "document", "application/pdf", "c.pdf", pdf)
	if first.MediaID == nil || second.MediaID == nil {
		t.Fatal("media ids")
	}
	ok, err := svc.Store.SetImageDescription(ctx, *first.MediaID, "уже есть")
	if err != nil || !ok {
		t.Fatal(err)
	}

	stats, err := svc.DescribeMissing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Enabled || stats.Described != 1 || stats.Failed != 0 || stats.Missing != 1 || hits != 1 {
		t.Fatalf("%+v hits %d", stats, hits)
	}
	if sawA || sawPDF || !sawB {
		t.Fatalf("sent a=%v b=%v pdf=%v", sawA, sawB, sawPDF)
	}
	desc, err := svc.Store.MediaDescription(ctx, *first.MediaID)
	if err != nil || desc != "уже есть" {
		t.Fatalf("kept %q %v", desc, err)
	}
	desc, err = svc.Store.MediaDescription(ctx, *second.MediaID)
	if err != nil || desc != "свежее описание" {
		t.Fatalf("new %q %v", desc, err)
	}

	again, err := svc.DescribeMissing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again.Described != 0 || again.Missing != 0 || hits != 1 {
		t.Fatalf("second pass %+v hits %d", again, hits)
	}
}

func TestSyncDoesNotCallVision(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
	}))
	defer srv.Close()
	svc := testService(t, visionClient(srv))
	svc.Run = func(context.Context) (history.Result, error) {
		return history.Result{Examined: 1, Added: 1}, nil
	}
	_, result, err := svc.SyncNow(context.Background())
	if err != nil || result.Examined != 1 || hits != 0 {
		t.Fatalf("result %+v err %v hits %d", result, err, hits)
	}
}

func visionClient(srv *httptest.Server) *vision.Client {
	return vision.New(vision.Settings{
		BaseURL:   srv.URL + "/v1",
		APIKey:    testKey,
		Model:     "demo-vision",
		MaxTokens: 80,
		Timeout:   5 * time.Second,
	})
}

func testService(t *testing.T, client *vision.Client) *Service {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "eugene.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{
		Cfg:    config.Config{ChatID: 424242, Timezone: "UTC", Location: time.UTC, Vision: config.Vision{APIKey: clientKey(client)}},
		Store:  st,
		Vision: client,
	}
}

func clientKey(client *vision.Client) string {
	if client == nil || !client.Enabled() {
		return ""
	}
	return testKey
}

func mustUpsert(t *testing.T, st *store.Store, messageID int64, kind, mime, name string, body []byte) store.Attachment {
	t.Helper()
	res, err := st.Upsert(context.Background(), store.Incoming{
		ChatID: 424242, MessageID: messageID, DateUnix: 100 + messageID,
		AuthorName: "Tutor", Text: name, Kind: "message",
		Attachments: []store.IncomingAttachment{{
			Kind: kind, FileName: name, Mime: mime, Bytes: body,
		}},
	})
	if err != nil || len(res.Message.Attachments) != 1 {
		t.Fatalf("upsert %+v %v", res, err)
	}
	return res.Message.Attachments[0]
}

func writePhotos(t *testing.T, files map[string][]byte) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "photos"), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString(`{"name":"lesson","type":"personal_chat","id":424242,"messages":[`)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		if err := os.WriteFile(filepath.Join(root, "photos", name), files[name], 0o644); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"id":`)
		b.WriteString(itoa(i + 1))
		b.WriteString(`,"type":"message","date_unixtime":"100","from":"Tutor","from_id":"user7","text":"кадр","photo":"photos/`)
		b.WriteString(name)
		b.WriteString(`"}`)
	}
	b.WriteString(`]}`)
	if err := os.WriteFile(filepath.Join(root, "result.json"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

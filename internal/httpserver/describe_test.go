package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/app"
	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/vision"
)

func TestDescribeEndpointSkipsExistingAndShowsCaption(t *testing.T) {
	const secret = "sk-test-vision-key-0123456789"
	hits := 0
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), secret) {
			t.Error("key in model request body")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"схема урока"}}]}`))
	}))
	defer model.Close()

	svc := testService(t, func(context.Context) (history.Result, error) {
		return history.Result{}, nil
	})
	svc.Cfg.Vision.APIKey = secret
	svc.Vision = vision.New(vision.Settings{
		BaseURL: model.URL + "/v1", APIKey: secret, Model: "demo-vision", Timeout: 5 * time.Second,
	})
	ctx := context.Background()
	kept, err := svc.Store.Upsert(ctx, store.Incoming{
		ChatID: 424242, MessageID: 1, DateUnix: 10, AuthorName: "Tutor", Kind: "message",
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", FileName: "old.jpg", Mime: "image/jpeg", Bytes: []byte{0xff, 0xd8, 1},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.SetImageDescription(ctx, *kept.Message.Attachments[0].MediaID, "уже есть"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.Upsert(ctx, store.Incoming{
		ChatID: 424242, MessageID: 2, DateUnix: 20, AuthorName: "Tutor", Text: "новое", Kind: "message",
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", FileName: "new.jpg", Mime: "image/jpeg", Bytes: []byte{0xff, 0xd8, 2},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	ts := httptestServer(t, svc)
	res, err := http.Post(ts.URL+"/api/describe", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw := string(mustRead(t, res.Body))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("describe %d %s", res.StatusCode, raw)
	}
	if strings.Contains(raw, secret) {
		t.Fatal("describe response contains the api key")
	}
	var stats app.DescribeStats
	if err := json.Unmarshal([]byte(raw), &stats); err != nil {
		t.Fatal(err)
	}
	if !stats.Enabled || stats.Described != 1 || stats.Failed != 0 || stats.Missing != 1 || hits != 1 {
		t.Fatalf("%+v hits %d", stats, hits)
	}

	var feed struct {
		Messages []app.MessageJSON `json:"messages"`
	}
	getJSON(t, ts.URL+"/api/messages", &feed)
	got := map[string]string{}
	for _, msg := range feed.Messages {
		for _, att := range msg.Attachments {
			got[att.FileName] = att.Description
		}
	}
	if got["old.jpg"] != "уже есть" || got["new.jpg"] != "схема урока" {
		t.Fatalf("feed %+v", got)
	}

	again, err := http.Post(ts.URL+"/api/describe", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Body.Close()
	second := string(mustRead(t, again.Body))
	if strings.Contains(second, secret) {
		t.Fatal("second response contains the api key")
	}
	if err := json.Unmarshal([]byte(second), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Described != 0 || stats.Missing != 0 || hits != 1 {
		t.Fatalf("second %+v hits %d", stats, hits)
	}
}

func TestDescribeWithoutCredentialsDoesNotCallModel(t *testing.T) {
	hits := 0
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
	}))
	defer model.Close()
	svc := testService(t, func(context.Context) (history.Result, error) {
		return history.Result{}, nil
	})
	svc.Vision = vision.New(vision.Settings{BaseURL: model.URL + "/v1"})
	if _, err := svc.Store.Upsert(context.Background(), store.Incoming{
		ChatID: 424242, MessageID: 1, DateUnix: 10, Kind: "message",
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", Mime: "image/jpeg", Bytes: []byte{0xff, 0xd8, 9},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	ts := httptestServer(t, svc)
	res, err := http.Post(ts.URL+"/api/describe", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var stats app.DescribeStats
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", res.StatusCode, mustRead(t, res.Body))
	}
	if err := json.NewDecoder(res.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}
	if stats.Enabled || stats.Described != 0 || stats.Missing != 1 || hits != 0 {
		t.Fatalf("%+v hits %d", stats, hits)
	}
}

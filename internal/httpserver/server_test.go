package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/app"
	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/store"
)

func TestFeedMediaImportAndSync(t *testing.T) {
	svc := testService(t, func(context.Context) (history.Result, error) {
		return history.Result{Examined: 2, Added: 1, Attached: 1}, nil
	})
	jpeg := []byte{0xff, 0xd8, 0xff, 'p'}
	reply := int64(1)
	_, err := svc.Store.Upsert(context.Background(), store.Incoming{
		ChatID: 424242, MessageID: 2, DateUnix: 200, AuthorName: "Tutor", AuthorID: 7,
		Text: "", Kind: "message", ReplyToMessageID: &reply,
		Attachments: []store.IncomingAttachment{{
			Kind: "photo", FileName: "a.jpg", Mime: "image/jpeg", Width: 3, Height: 2, Bytes: jpeg,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Store.Upsert(context.Background(), store.Incoming{
		ChatID: 424242, MessageID: 1, DateUnix: 100, AuthorName: "Tutor", Text: "раньше", Kind: "message",
	})
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(New(svc, os.DirFS(".")))
	t.Cleanup(ts.Close)

	var feed struct {
		Messages []app.MessageJSON `json:"messages"`
		Total    int               `json:"total"`
	}
	getJSON(t, ts.URL+"/api/messages", &feed)
	if feed.Total != 2 || len(feed.Messages) != 2 || feed.Messages[0].MessageID != 1 || feed.Messages[0].Text != "раньше" {
		t.Fatalf("%+v", feed)
	}
	if feed.Messages[1].Text != "" || len(feed.Messages[1].Attachments) != 1 || feed.Messages[1].Attachments[0].MediaID == nil {
		t.Fatalf("photo %+v", feed.Messages[1])
	}
	res, err := http.Get(ts.URL + "/api/media/" + itoa(*feed.Messages[1].Attachments[0].MediaID))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("media %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	body := mustRead(t, res.Body)
	if string(body) != string(jpeg) {
		t.Fatalf("bytes %q", body)
	}

	var status app.StatusJSON
	getJSON(t, ts.URL+"/api/status", &status)
	if status.Counts.Messages != 2 || status.Counts.Media != 1 {
		t.Fatalf("%+v", status.Counts)
	}

	zipRes, err := http.Post(ts.URL+"/api/sync", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer zipRes.Body.Close()
	if zipRes.StatusCode != http.StatusOK {
		t.Fatalf("sync %d %s", zipRes.StatusCode, mustRead(t, zipRes.Body))
	}

	missing, err := http.Get(ts.URL + "/api/vacancies")
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("vacancies %d", missing.StatusCode)
	}
}

func TestImportUpload(t *testing.T) {
	svc := testService(t, func(context.Context) (history.Result, error) {
		return history.Result{}, nil
	})
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("files", "Export/result.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(`{
	  "name": "lesson",
	  "type": "personal_chat",
	  "id": 424242,
	  "messages": [{"id": 9, "type": "message", "date_unixtime": "50", "from": "Tutor", "from_id": "user7", "text": "из страницы"}]
	}`)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(httptestServer(t, svc).URL+"/api/import", w.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("import %d %s", res.StatusCode, mustRead(t, res.Body))
	}
	msgs, total, err := svc.Store.ListMessages(context.Background(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || msgs[0].Text != "из страницы" || msgs[0].MessageID != 9 {
		t.Fatalf("%+v", msgs)
	}
}

func testService(t *testing.T, run func(context.Context) (history.Result, error)) *app.Service {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "eugene.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &app.Service{
		Cfg: config.Config{
			ChatID: 424242, HTTPAddr: "127.0.0.1:8797",
			SessionPath: filepath.Join(dir, "eugene.session.json"),
			DBPath:      filepath.Join(dir, "eugene.sqlite"),
			Timezone:    "UTC", Location: time.UTC,
			Schedule: config.Schedule{Hour: 9},
			History:  config.History{PageLimit: 100, FloodWaitMaxSeconds: 1},
		},
		Store: st,
		Run:   run,
	}
}

func httptestServer(t *testing.T, svc *app.Service) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(New(svc, os.DirFS(".")))
	t.Cleanup(ts.Close)
	return ts
}

func getJSON(t *testing.T, url string, dest any) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s %d %s", url, res.StatusCode, mustRead(t, res.Body))
	}
	if err := json.NewDecoder(res.Body).Decode(dest); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, r interface{ Read([]byte) (int, error) }) []byte {
	t.Helper()
	buf, err := readAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return buf
}

func readAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var out bytes.Buffer
	_, err := out.ReadFrom(readerOnly{r})
	return out.Bytes(), err
}

type readerOnly struct {
	r interface{ Read([]byte) (int, error) }
}

func (r readerOnly) Read(p []byte) (int, error) { return r.r.Read(p) }

func itoa(n int64) string {
	return strconvFormat(n)
}

func strconvFormat(n int64) string {
	return fmtInt(n)
}

func fmtInt(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

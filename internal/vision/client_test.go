package vision

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "sk-test-vision-key-0123456789"

func TestDescribeParsesTextAndHidesKey(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("authorization header")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if strings.Contains(string(body), testKey) {
			t.Error("key was copied into the request body")
		}
		if !strings.Contains(string(body), `"model":"demo-vision"`) || !strings.Contains(string(body), "data:image/jpeg;base64,") {
			t.Error("vision request shape")
		}
		if !strings.Contains(string(body), `"detail":"low"`) {
			t.Error("detail")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":" тетрадь "}}]}`))
	}))
	defer srv.Close()

	client := New(Settings{
		BaseURL: srv.URL + "/v1", APIKey: testKey, Model: "demo-vision",
		Detail: "low", Timeout: 5 * time.Second, MaxTokens: 80,
	})
	text, err := client.Describe(context.Background(), "image/jpeg", []byte{0xff, 0xd8, 1})
	if err != nil {
		t.Fatal(err)
	}
	if text != "тетрадь" || hits != 1 {
		t.Fatalf("%q hits %d", text, hits)
	}

	parts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":[{"type":"text","text":"строка"},{"type":"text","text":"ещё"}]}}]}`))
	}))
	defer parts.Close()
	arrayClient := New(Settings{BaseURL: parts.URL, APIKey: testKey, Model: "demo-vision", Timeout: time.Second})
	text, err = arrayClient.Describe(context.Background(), "image/png", []byte{1, 2, 3})
	if err != nil || text != "строка\nещё" {
		t.Fatalf("%q %v", text, err)
	}
}

func TestDescribeRedactsServerErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"`+testKey+` denied"}}`)
	}))
	defer srv.Close()
	client := New(Settings{BaseURL: srv.URL + "/v1", APIKey: testKey, Model: "demo-vision", Timeout: time.Second})
	_, err := client.Describe(context.Background(), "image/jpeg", []byte{1})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("error contains the api key")
	}
	if !strings.Contains(err.Error(), "[скрыто]") {
		t.Fatalf("redacted error %q", err)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":""}}]}`))
	}))
	defer empty.Close()
	bad := New(Settings{BaseURL: empty.URL, APIKey: testKey, Model: "demo-vision", Timeout: time.Second})
	if _, err := bad.Describe(context.Background(), "image/jpeg", []byte{1}); err == nil {
		t.Fatal("empty description")
	}
}

func TestDisabledClientDoesNotDial(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
	}))
	defer srv.Close()
	for _, client := range []*Client{
		New(Settings{}),
		New(Settings{BaseURL: srv.URL, APIKey: placeholderKey, Model: placeholderModel}),
		New(Settings{BaseURL: srv.URL + "/v1", Model: "demo-vision"}),
	} {
		if client.Enabled() {
			t.Fatalf("enabled %+v", client.settings)
		}
		if _, err := client.Describe(context.Background(), "image/jpeg", []byte{1}); err == nil {
			t.Fatal("disabled describe")
		}
	}
	if hits != 0 {
		t.Fatalf("dialed %d", hits)
	}
}

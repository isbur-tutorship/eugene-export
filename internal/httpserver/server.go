// Package httpserver serves the local JSON API and the embedded PWA.
package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/isbur-tutorship/eugene-export/internal/app"
	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/telegram"
)

func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	_ = mime.AddExtensionType(".js", "text/javascript")
}

// New routes the API and the static shell. assets is the web root (index.html at /).
func New(svc *app.Service, assets fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/messages", func(w http.ResponseWriter, r *http.Request) {
		limit := queryInt(r, "limit", 100)
		offset := queryInt(r, "offset", 0)
		rows, total, err := svc.Store.ListMessages(r.Context(), limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, svc.Public(err))
			return
		}
		out := make([]app.MessageJSON, 0, len(rows))
		for _, row := range rows {
			out = append(out, svc.Present(row))
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": out, "total": total})
	})
	mux.HandleFunc("GET /api/media/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		kind, body, err := svc.Store.Media(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "файл не найден")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, svc.Public(err))
			return
		}
		w.Header().Set("Content-Type", safeMime(kind))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		view, err := svc.Snapshot(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, svc.Public(err))
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("POST /api/sync", func(w http.ResponseWriter, r *http.Request) {
		run, result, err := svc.SyncNow(r.Context())
		if errors.Is(err, app.ErrBusy) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		body := map[string]any{
			"examined": result.Examined,
			"added":    result.Added,
			"attached": result.Attached,
		}
		if run.ID != 0 {
			body["run"] = svc.PresentRun(run)
		}
		if errors.Is(err, telegram.ErrUnauthorized) {
			body["error"] = svc.Public(err)
			writeJSON(w, http.StatusUnauthorized, body)
			return
		}
		if err != nil {
			body["error"] = svc.Public(err)
			writeJSON(w, http.StatusInternalServerError, body)
			return
		}
		writeJSON(w, http.StatusOK, body)
	})
	mux.HandleFunc("POST /api/import", func(w http.ResponseWriter, r *http.Request) {
		path, cleanup, err := receiveImport(w, r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		defer cleanup()
		report, err := svc.Import(r.Context(), path)
		if errors.Is(err, app.ErrBusy) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, svc.Public(err))
			return
		}
		writeJSON(w, http.StatusOK, report)
	})
	mux.HandleFunc("POST /api/describe", func(w http.ResponseWriter, r *http.Request) {
		stats, err := svc.DescribeMissing(r.Context())
		if errors.Is(err, app.ErrBusy) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, svc.Public(err))
			return
		}
		writeJSON(w, http.StatusOK, stats)
	})
	fileServer := http.FileServer(http.FS(assets))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "не найдено")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		fileServer.ServeHTTP(w, r)
	}))
	return mux
}

func receiveImport(w http.ResponseWriter, r *http.Request) (string, func(), error) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<30)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return "", func() {}, errors.New("нужен zip или каталог экспорта")
	}
	if file, hdr, err := r.FormFile("file"); err == nil {
		defer file.Close()
		ext := strings.ToLower(filepath.Ext(hdr.Filename))
		if ext == ".json" {
			dir, err := os.MkdirTemp("", "eugene-upload-")
			if err != nil {
				return "", func() {}, err
			}
			target := filepath.Join(dir, "result.json")
			dst, err := os.Create(target)
			if err != nil {
				_ = os.RemoveAll(dir)
				return "", func() {}, err
			}
			_, copyErr := io.Copy(dst, file)
			closeErr := dst.Close()
			if copyErr != nil || closeErr != nil {
				_ = os.RemoveAll(dir)
				if copyErr != nil {
					return "", func() {}, copyErr
				}
				return "", func() {}, closeErr
			}
			return dir, func() { _ = os.RemoveAll(dir) }, nil
		}
		tmp, err := os.CreateTemp("", "eugene-import-*"+ext)
		if err != nil {
			return "", func() {}, err
		}
		if _, err := io.Copy(tmp, file); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
			return "", func() {}, err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmp.Name())
			return "", func() {}, err
		}
		return tmp.Name(), func() { _ = os.Remove(tmp.Name()) }, nil
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File["files"]) == 0 {
		return "", func() {}, errors.New("приложите zip или каталог экспорта")
	}
	dir, err := os.MkdirTemp("", "eugene-upload-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	for _, hdr := range r.MultipartForm.File["files"] {
		rel, err := safeUploadName(hdr.Filename)
		if err != nil {
			cleanup()
			return "", func() {}, err
		}
		src, err := hdr.Open()
		if err != nil {
			cleanup()
			return "", func() {}, err
		}
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			_ = src.Close()
			cleanup()
			return "", func() {}, err
		}
		dst, err := os.Create(target)
		if err != nil {
			_ = src.Close()
			cleanup()
			return "", func() {}, err
		}
		_, copyErr := io.Copy(dst, src)
		_ = src.Close()
		closeErr := dst.Close()
		if copyErr != nil || closeErr != nil {
			cleanup()
			if copyErr != nil {
				return "", func() {}, copyErr
			}
			return "", func() {}, closeErr
		}
	}
	return dir, cleanup, nil
}

func safeUploadName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(name, "/") {
		return "", errors.New("небезопасный путь файла")
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", errors.New("небезопасный путь файла")
		}
	}
	name = strings.TrimPrefix(name, "./")
	if name == "" || name == "." {
		return "", errors.New("пустое имя файла")
	}
	return name, nil
}

func safeMime(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "\r\n;") {
		return "application/octet-stream"
	}
	return value
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "некорректный id")
		return 0, false
	}
	return id, true
}

func queryInt(r *http.Request, key string, fallback int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func writeErr(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

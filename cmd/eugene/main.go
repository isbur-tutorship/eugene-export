// Command eugene archives one tutoring chat: gotd history, SQLite image blobs, and a local PWA.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/isbur-tutorship/eugene-export/internal/app"
	"github.com/isbur-tutorship/eugene-export/internal/config"
	"github.com/isbur-tutorship/eugene-export/internal/history"
	"github.com/isbur-tutorship/eugene-export/internal/httpserver"
	"github.com/isbur-tutorship/eugene-export/internal/siteexport"
	"github.com/isbur-tutorship/eugene-export/internal/store"
	"github.com/isbur-tutorship/eugene-export/internal/telegram"
	"github.com/isbur-tutorship/eugene-export/internal/vision"
	"github.com/isbur-tutorship/eugene-export/internal/web"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fsFlags := flag.NewFlagSet("eugene", flag.ContinueOnError)
	fsFlags.SetOutput(os.Stderr)
	configPath := fsFlags.String("config", "config.json", "путь к JSON-конфигу")
	qrTimeout := fsFlags.Duration("qr-timeout", 3*time.Minute, "сколько ждать QR или код из Telegram (от 30s)")
	qrTerminal := fsFlags.Bool("qr-terminal", false, "рисовать QR символами в терминале (в Termux обычно ломается)")
	fsFlags.Usage = func() {
		fmt.Fprintf(os.Stderr, `eugene — локальный архив переписки для Termux (gotd, SQLite, PWA).

Использование:
  eugene -config config.json login
  eugene -config config.json login --phone +79990000000
  eugene -config config.json sync
  eugene -config config.json import /путь/к/экспорту
  eugene -config config.json site /путь/к/каталогу
  eugene -config config.json serve
  eugene -config config.json status

import принимает каталог Telegram Desktop (result.json и photos/), zip или сам result.json.
Если в конфиге заданы vision.base_url, vision.api_key и vision.model, импорт ещё описывает картинки.
Без этих полей и при ошибке сервера модели архив работает как раньше, без описаний.
site пишет js/catalog.js, js/site.js и photos/ для статического сайта eugene.
Для site модель обязательна. sync, import и serve без модели работают как раньше.
Команды ничего не отправляют в Telegram. Сессия Telethon не подходит.
login без --phone в терминале спрашивает номер; пустая строка оставляет вход по QR.
`)
		fsFlags.PrintDefaults()
	}
	if err := fsFlags.Parse(args); err != nil {
		return 2
	}
	if fsFlags.NArg() < 1 {
		fsFlags.Usage()
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
		return 2
	}
	command := fsFlags.Arg(0)
	rest := fsFlags.Args()[1:]
	var loginPhone string
	var importPath string
	switch command {
	case "login":
		phone, err := parseLoginFlags(rest)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 2
		}
		loginPhone = phone
	case "import":
		path, err := parseImportArgs(rest)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 2
		}
		importPath = path
	case "site":
		path, err := parseSiteArgs(rest)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 2
		}
		importPath = path
	default:
		if len(rest) != 0 {
			fsFlags.Usage()
			return 2
		}
	}
	if command == "login" || command == "sync" {
		if err := cfg.RequireAPI(); err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 2
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch command {
	case "login":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		defer st.Close()
		if err := telegram.Login(ctx, cfg, telegram.LoginOptions{Timeout: *qrTimeout, TerminalQR: *qrTerminal, Phone: loginPhone}); err != nil {
			return fail(err)
		}
		if err := st.SetMeta(ctx, "session_ok", "1"); err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		return 0
	case "sync":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		defer st.Close()
		svc := newService(cfg, st)
		runRow, result, err := svc.SyncNow(ctx)
		if runRow.ID != 0 || result.Examined != 0 {
			_ = printJSON(map[string]any{
				"examined": result.Examined,
				"added":    result.Added,
				"attached": result.Attached,
				"status":   runRow.Status,
			})
		}
		if err != nil {
			return fail(err)
		}
		return 0
	case "import":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		defer st.Close()
		report, err := newService(cfg, st).Import(ctx, importPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		if err := printJSON(report); err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		return 0
	case "site":
		if !cfg.VisionEnabled() {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", siteexport.ErrModelRequired)
			return 1
		}
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		defer st.Close()
		svc := newService(cfg, st)
		result, err := siteexport.Export(ctx, st, svc.Vision, siteexport.Options{
			ChatID:   cfg.ChatID,
			Location: cfg.Location,
			Dir:      importPath,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		if err := printJSON(result); err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		return 0
	case "serve":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		defer st.Close()
		svc := newService(cfg, st)
		return serve(ctx, cfg, svc)
	case "status":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		defer st.Close()
		view, err := newService(cfg, st).Snapshot(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		if err := printJSON(view); err != nil {
			fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
			return 1
		}
		return 0
	default:
		fsFlags.Usage()
		return 2
	}
}

func parseLoginFlags(args []string) (string, error) {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	phone := fs.String("phone", "", "номер в формате +79990000000; без флага в терминале номер спросят")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "login [--phone +79990000000]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() != 0 {
		return "", fmt.Errorf("лишние аргументы у login")
	}
	return strings.TrimSpace(*phone), nil
}

func parseImportArgs(args []string) (string, error) {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "import /путь/к/каталогу|export.zip|result.json\n")
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() != 1 {
		return "", fmt.Errorf("import: нужен один путь к каталогу, zip или result.json")
	}
	return fs.Arg(0), nil
}

func parseSiteArgs(args []string) (string, error) {
	fs := flag.NewFlagSet("site", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "site /путь/к/каталогу\n")
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() != 1 {
		return "", fmt.Errorf("site: нужен путь к каталогу статического сайта")
	}
	return fs.Arg(0), nil
}

func newService(cfg config.Config, st *store.Store) *app.Service {
	return &app.Service{
		Cfg:   cfg,
		Store: st,
		Vision: vision.New(vision.Settings{
			BaseURL:   cfg.Vision.BaseURL,
			APIKey:    cfg.Vision.APIKey,
			Model:     cfg.Vision.Model,
			Prompt:    cfg.Vision.Prompt,
			MaxTokens: cfg.Vision.MaxTokens,
			Timeout:   time.Duration(cfg.Vision.TimeoutSeconds) * time.Second,
			Detail:    cfg.Vision.Detail,
		}),
		Run: func(ctx context.Context) (history.Result, error) {
			return telegram.RunSync(ctx, cfg, st)
		},
	}
}

func serve(ctx context.Context, cfg config.Config, svc *app.Service) int {
	assets, err := fs.Sub(web.Static, "static")
	if err != nil {
		fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
		return 1
	}
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpserver.New(svc, assets),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Minute,
		WriteTimeout:      15 * time.Minute,
		IdleTimeout:       time.Minute,
	}
	go svc.RunDaily(ctx)
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shut)
	}()
	log.Printf("http://%s  ежедневно в %02d:%02d %s", cfg.HTTPAddr, cfg.Schedule.Hour, cfg.Schedule.Minute, cfg.Timezone)
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return 0
	}
	fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
	return 1
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func fail(err error) int {
	fmt.Fprintf(os.Stderr, "eugene: %s\n", err)
	if errors.Is(err, telegram.ErrUnauthorized) {
		return 2
	}
	return 1
}

package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"golang.org/x/term"
	"rsc.io/qr"

	"github.com/isbur-tutorship/eugene-export/internal/config"
)

// ErrUnauthorized means the gotd session is missing or not logged in.
var ErrUnauthorized = errors.New("сессия не авторизована, выполните login")

// LoginOptions controls QR and phone login.
type LoginOptions struct {
	// Timeout is how long to wait for the QR scan or the phone code. Values under 30s are raised to 30s.
	Timeout time.Duration
	// TerminalQR draws the half-block QR even on a narrow Termux screen.
	TerminalQR bool
	// Phone selects phone login when set, for example +79990000000.
	// Empty asks on a terminal; an empty answer keeps QR login.
	Phone string
}

// Phone, when set, selects phone-number login. Empty means: on a terminal,
// ask; an empty answer or a non-terminal stdin keeps QR login.
// A Telethon session cannot be reused.
func Login(ctx context.Context, cfg config.Config, opts LoginOptions) error {
	if opts.Timeout < 30*time.Second {
		opts.Timeout = 30 * time.Second
	}
	phone, useQR, err := chooseLoginPhone(opts.Phone, term.IsTerminal(int(os.Stdin.Fd())), func() (string, error) {
		fmt.Fprintln(os.Stderr, "Номер телефона в международном формате, например +79990000000.")
		fmt.Fprintln(os.Stderr, "Пустая строка — вход по QR. В Termux удобнее явный флаг --phone.")
		return readLine(ctx, os.Stdin)
	})
	if err != nil {
		return err
	}
	if useQR {
		return loginQR(ctx, cfg, opts)
	}
	return loginPhone(ctx, cfg, phone, opts.Timeout)
}

// loginQR waits until Telegram accepts a QR login.
// Every token refresh prints the tg:// URL from qrlogin.Token.URL and rewrites
// qr-login.png next to the session file.
func loginQR(ctx context.Context, cfg config.Config, opts LoginOptions) error {
	qrTimeout := opts.Timeout
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	return withClient(ctx, cfg, dispatcher, func(ctx context.Context, api *tg.Client, client *telegram.Client) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if status.Authorized {
			fmt.Fprintln(os.Stdout, "Сессия уже авторизована.")
			return nil
		}
		loginCtx, cancel := context.WithTimeout(ctx, qrTimeout)
		defer cancel()
		flow := qrlogin.NewQR(api, cfg.APIID, cfg.APIHash, qrlogin.Options{
			Migrate:  client.MigrateTo,
			Password: readPassword,
		})
		pngPath, err := qrPNGPath(cfg.SessionPath)
		if err != nil {
			return err
		}
		isTTY, width := stdoutSize()
		fmt.Fprintln(os.Stdout, "Сессия Telethon не подходит. Ниже будет ссылка tg://login?token=… и файл QR.")
		fmt.Fprintln(os.Stdout, "На этом же телефоне откройте ссылку (в Termux её попробует открыть termux-open) или картинку QR.")
		fmt.Fprintln(os.Stdout, "Не пересылайте ссылку. Символьный QR в терминале по умолчанию выключен: в Termux он растягивается. Флаг -qr-terminal включает его.")
		view := loginPresenter{
			out:           os.Stdout,
			pngPath:       pngPath,
			forceTerminal: opts.TerminalQR,
			isTTY:         isTTY,
			termWidth:     width,
		}
		shown := 0
		_, err = flow.Auth(loginCtx, loggedIn, func(_ context.Context, token qrlogin.Token) error {
			shown++
			img, imgErr := token.Image(qr.M)
			if imgErr != nil {
				return imgErr
			}
			// Token.URL is tg://login?token=<base64url> from gotd qrlogin.
			return view.show(token.URL(), img, shown > 1)
		})
		if err != nil {
			if errors.Is(loginCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("время ожидания QR истекло (%s)", qrTimeout)
			}
			return err
		}
		fmt.Fprintln(os.Stdout, "Вход выполнен.")
		return nil
	})
}

func stdoutSize() (isTTY bool, width int) {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		return false, 0
	}
	width, _, err := term.GetSize(fd)
	if err != nil {
		return true, 0
	}
	return true, width
}

func readPassword(ctx context.Context) (string, error) {
	return readSecret(ctx, "Включена двухэтапная проверка. Введите пароль:")
}

func readSecret(ctx context.Context, prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("для ввода нужен терминал")
	}
	fmt.Fprintln(os.Stderr, prompt)
	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		buf, err := term.ReadPassword(fd)
		if err != nil {
			done <- result{err: err}
			return
		}
		done <- result{text: strings.TrimSpace(string(buf))}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case got := <-done:
		fmt.Fprintln(os.Stderr)
		if got.err != nil {
			return "", fmt.Errorf("не удалось прочитать ввод")
		}
		if got.text == "" {
			return "", fmt.Errorf("пустой ввод")
		}
		return got.text, nil
	}
}

func readLine(ctx context.Context, r interface{ Read([]byte) (int, error) }) (string, error) {
	done := make(chan string, 1)
	fail := make(chan struct{}, 1)
	go func() {
		var buf []byte
		tmp := make([]byte, 1)
		for {
			n, err := r.Read(tmp)
			if n > 0 {
				if tmp[0] == '\n' {
					done <- strings.TrimSpace(string(buf))
					return
				}
				if tmp[0] != '\r' {
					buf = append(buf, tmp[0])
				}
			}
			if err != nil {
				if len(buf) > 0 {
					done <- strings.TrimSpace(string(buf))
					return
				}
				fail <- struct{}{}
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case line := <-done:
		return line, nil
	case <-fail:
		return "", fmt.Errorf("не удалось прочитать номер")
	}
}

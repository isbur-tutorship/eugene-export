package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"

	"github.com/isbur-tutorship/eugene-export/internal/config"
)

// chooseLoginPhone selects phone login or QR.
// A non-empty explicit number is phone login. Otherwise a terminal may type
// one; an empty line or a non-terminal keeps QR.
func chooseLoginPhone(explicit string, tty bool, readLine func() (string, error)) (phone string, useQR bool, err error) {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		phone, err = normalizePhone(explicit)
		return phone, false, err
	}
	if !tty {
		return "", true, nil
	}
	if readLine == nil {
		return "", false, fmt.Errorf("для ввода номера нужен терминал; укажите --phone")
	}
	line, err := readLine()
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(line) == "" {
		return "", true, nil
	}
	phone, err = normalizePhone(line)
	return phone, false, err
}

func normalizePhone(raw string) (string, error) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsSpace(r) || r == '-' || r == '(' || r == ')' {
			continue
		}
		b.WriteRune(r)
	}
	phone := b.String()
	if !strings.HasPrefix(phone, "+") {
		return "", fmt.Errorf("номер должен быть в международном формате, например +79990000000")
	}
	digits := phone[1:]
	if len(digits) < 8 || len(digits) > 15 {
		return "", fmt.Errorf("номер должен быть в международном формате, например +79990000000")
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("номер должен содержать только цифры после +")
		}
	}
	return phone, nil
}

func loginPhone(ctx context.Context, cfg config.Config, phone string, timeout time.Duration) error {
	loginCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := withClient(loginCtx, cfg, nil, func(ctx context.Context, _ *tg.Client, client *telegram.Client) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return redactSecrets(err, phone, cfg.APIHash)
		}
		if status.Authorized {
			fmt.Fprintln(os.Stdout, "Сессия уже авторизована.")
			return nil
		}
		fmt.Fprintln(os.Stdout, "Запрашиваю код. Номер, код и пароль на экран и в лог не пишутся.")
		sent, err := client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
		if err != nil {
			return redactSecrets(err, phone, cfg.APIHash)
		}
		switch code := sent.(type) {
		case *tg.AuthSentCode:
			return submitPhoneCode(ctx, client.Auth(), phone, cfg.APIHash, code)
		case *tg.AuthSentCodeSuccess:
			return sentCodeSuccess(code)
		default:
			return fmt.Errorf("неожиданный ответ при запросе кода")
		}
	})
	if loginCtx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("время ожидания кода истекло (%s)", timeout)
	}
	return err
}

func submitPhoneCode(ctx context.Context, client *auth.Client, phone, apiHash string, sent *tg.AuthSentCode) error {
	fmt.Fprintln(os.Stdout, codeDelivery(sent.Type))
	fmt.Fprintln(os.Stdout, "Введите код из Telegram. Символы не отображаются.")
	code, err := readSecret(ctx, "Код:")
	if err != nil {
		return err
	}
	_, err = client.SignIn(ctx, phone, code, sent.PhoneCodeHash)
	if errors.Is(err, auth.ErrPasswordAuthNeeded) {
		password, passErr := readPassword(ctx)
		if passErr != nil {
			return passErr
		}
		_, err = client.Password(ctx, password)
		err = redactSecrets(err, phone, code, password, sent.PhoneCodeHash, apiHash)
		if err == nil {
			fmt.Fprintln(os.Stdout, "Вход выполнен.")
		}
		return err
	}
	var signUp *auth.SignUpRequired
	if errors.As(err, &signUp) {
		return fmt.Errorf("этот номер не зарегистрирован в Telegram; новый аккаунт не создаётся")
	}
	err = redactSecrets(err, phone, code, sent.PhoneCodeHash, apiHash)
	if err == nil {
		fmt.Fprintln(os.Stdout, "Вход выполнен.")
	}
	return err
}

func sentCodeSuccess(sent *tg.AuthSentCodeSuccess) error {
	switch sent.Authorization.(type) {
	case *tg.AuthAuthorization:
		fmt.Fprintln(os.Stdout, "Вход выполнен.")
		return nil
	case *tg.AuthAuthorizationSignUpRequired:
		return fmt.Errorf("этот номер не зарегистрирован в Telegram; новый аккаунт не создаётся")
	default:
		return fmt.Errorf("неожиданный ответ при входе")
	}
}

func codeDelivery(kind tg.AuthSentCodeTypeClass) string {
	switch kind.(type) {
	case *tg.AuthSentCodeTypeApp:
		return "Код отправлен в приложение Telegram."
	case *tg.AuthSentCodeTypeSMS, *tg.AuthSentCodeTypeFragmentSMS, *tg.AuthSentCodeTypeFirebaseSMS, *tg.AuthSentCodeTypeSMSWord, *tg.AuthSentCodeTypeSMSPhrase:
		return "Код отправлен по SMS."
	case *tg.AuthSentCodeTypeCall, *tg.AuthSentCodeTypeFlashCall, *tg.AuthSentCodeTypeMissedCall:
		return "Telegram звонит на этот номер. Введите код из звонка."
	case *tg.AuthSentCodeTypeEmailCode:
		return "Код отправлен на почту, привязанную к аккаунту."
	default:
		return "Код отправлен. Введите его."
	}
}

var phoneInText = regexp.MustCompile(`\+\d{8,15}`)

func redactSecrets(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	text := err.Error()
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if len(secret) < 4 {
			continue
		}
		text = strings.ReplaceAll(text, secret, "[скрыто]")
	}
	text = phoneInText.ReplaceAllString(text, "[скрыто]")
	if text == "" {
		text = "вход не выполнен"
	}
	return errors.New(text)
}

package telegram

import (
	"errors"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

func TestNormalizePhone(t *testing.T) {
	got, err := normalizePhone(" +7 (999) 000-11-22 ")
	if err != nil {
		t.Fatal(err)
	}
	if got != "+79990001122" {
		t.Fatalf("got %s", got)
	}
	if _, err := normalizePhone("89990001122"); err == nil {
		t.Fatal("missing plus")
	}
	if _, err := normalizePhone("+123"); err == nil {
		t.Fatal("too short")
	}
	if _, err := normalizePhone("+7999abc1122"); err == nil {
		t.Fatal("letters")
	}
}

func TestChooseLoginPhone(t *testing.T) {
	phone, qr, err := chooseLoginPhone("+7 999 000 11 22", false, func() (string, error) {
		t.Fatal("explicit phone must not prompt")
		return "", nil
	})
	if err != nil || qr || phone != "+79990001122" {
		t.Fatalf("explicit %+v %v %v", phone, qr, err)
	}
	if _, _, err := chooseLoginPhone("12345", true, nil); err == nil {
		t.Fatal("bad explicit phone")
	}

	phone, qr, err = chooseLoginPhone("", false, func() (string, error) {
		t.Fatal("non-tty must stay on QR")
		return "", nil
	})
	if err != nil || !qr || phone != "" {
		t.Fatalf("non-tty %+v %v %v", phone, qr, err)
	}

	phone, qr, err = chooseLoginPhone("  ", true, func() (string, error) { return "", nil })
	if err != nil || !qr {
		t.Fatalf("empty answer should keep QR: %v %v %v", phone, qr, err)
	}

	phone, qr, err = chooseLoginPhone("", true, func() (string, error) { return "+79990001122", nil })
	if err != nil || qr || phone != "+79990001122" {
		t.Fatalf("prompted %+v %v %v", phone, qr, err)
	}
}

func TestRedactSecretsHidesPhoneCodeAndHash(t *testing.T) {
	raw := errors.New("send code +79990001122 failed code 54321 hash deadbeef apihashvalue")
	err := redactSecrets(raw, "+79990001122", "54321", "deadbeef", "apihashvalue")
	text := err.Error()
	for _, secret := range []string{"+79990001122", "54321", "deadbeef", "apihashvalue"} {
		if strings.Contains(text, secret) {
			t.Fatalf("leaked %s in %s", secret, text)
		}
	}
	again := redactSecrets(errors.New("rpc +10000000000"), "short")
	if strings.Contains(again.Error(), "+10000000000") {
		t.Fatal(again)
	}
}

func TestCodeDeliveryDoesNotIncludeSecrets(t *testing.T) {
	messages := []string{
		codeDelivery(&tg.AuthSentCodeTypeApp{}),
		codeDelivery(&tg.AuthSentCodeTypeSMS{}),
		codeDelivery(&tg.AuthSentCodeTypeCall{}),
		codeDelivery(nil),
	}
	for _, msg := range messages {
		if strings.Contains(msg, "tg://") || strings.Contains(msg, "+") {
			t.Fatal(msg)
		}
		if msg == "" {
			t.Fatal("empty delivery hint")
		}
	}
}

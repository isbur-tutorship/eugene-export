package telegram

import (
	"testing"

	"github.com/isbur-tutorship/eugene-export/internal/config"
)

func TestResolverDoesNotDial(t *testing.T) {
	direct, err := Resolver(config.Proxy{})
	if err != nil || direct == nil {
		t.Fatal(err)
	}
	via, err := Resolver(config.Proxy{Enabled: true, Host: "127.0.0.1", Port: 1080, Username: "user", Password: "secret"})
	if err != nil || via == nil {
		t.Fatal(err)
	}
}

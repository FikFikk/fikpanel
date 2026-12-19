package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAutoconfigRejectsInvalidEmail(t *testing.T) {
	cases := []string{
		"",
		"bukan-email",
		"@example.com",
		"alice@",
		"alice@bad host.com",
		"alice@example.com\r\n",
		"alice@" + strings.Repeat("a", 254),
	}
	for _, email := range cases {
		if _, err := Autoconfig(context.Background(), email); !errors.Is(err, ErrInvalid) {
			t.Fatalf("email rusak %q harus ErrInvalid, dapat %v", email, err)
		}
	}
}

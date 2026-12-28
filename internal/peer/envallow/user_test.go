package envallow

import (
	"errors"
	"slices"
	"testing"
)

func TestWithUser(t *testing.T) {
	orig := CurrentUser
	t.Cleanup(func() { CurrentUser = orig })
	CurrentUser = func() (string, error) { return `CORP\carol`, nil }
	if got := WithUser([]string{"HOME=/h"}); !slices.Equal(got, []string{"HOME=/h", "USER=carol"}) {
		t.Fatalf("derived: %v", got)
	}
	if got := WithUser([]string{"USER="}); !slices.Equal(got, []string{"USER=carol"}) {
		t.Fatalf("empty USER replaced: %v", got)
	}
	if got := WithUser([]string{"USER=dan"}); !slices.Equal(got, []string{"USER=dan"}) {
		t.Fatalf("caller USER kept: %v", got)
	}
	CurrentUser = func() (string, error) { return "", errors.New("x") }
	if got := WithUser([]string{"HOME=/h"}); !slices.Equal(got, []string{"HOME=/h"}) {
		t.Fatalf("failed lookup leaves env: %v", got)
	}
	if _, err := LoginUser(func(string) string { return "" }); !errors.Is(err, ErrUserUnknown) {
		t.Fatalf("err %v", err)
	}
}

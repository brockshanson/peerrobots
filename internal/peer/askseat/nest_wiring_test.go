package askseat

import (
	"io"
	"reflect"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	geminidriver "github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
)

func requireExplicitRealGeminiProber(t *testing.T, resolve func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error)) {
	t.Helper()
	launcher, _, _, err := resolve("gemini", "", "", func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	g, ok := launcher.(*geminidriver.Driver)
	if !ok {
		t.Fatalf("resolved %T", launcher)
	}
	// Inspect function identity only; running it would measure the host rather
	// than whether this public resolver explicitly supplied the production hook.
	configured := reflect.ValueOf(g).Elem().FieldByName("cfg").FieldByName("NestProber")
	if configured.IsNil() || configured.Pointer() != reflect.ValueOf(geminidriver.DefaultNestProber).Pointer() {
		t.Fatal("public resolver did not explicitly configure real DefaultNestProber")
	}
}
func TestAskResolverExplicitlyWiresDefaultNestProber(t *testing.T) {
	requireExplicitRealGeminiProber(t, ResolveLauncher)
}
func TestHireResolverExplicitlyWiresDefaultNestProber(t *testing.T) {
	requireExplicitRealGeminiProber(t, ResolveHireLauncher)
}

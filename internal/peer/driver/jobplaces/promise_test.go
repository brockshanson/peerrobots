package jobplaces

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPromiseGoSumStaysInTheCache(t *testing.T) {
	cache := "/home/u/go/pkg/mod"
	for _, m := range []string{"..", ".", "../../..", "/etc", "a/../../..", "a/..", "!..", "..!/x", "x\x00/..", `..\..`, "%2e%2e/x", "A/../../b"} {
		for _, v := range []string{"v1", "..", "../..", "/../..", "v1/go.mod", "../go.mod", "/go.mod", "."} {
			for _, p := range moduleFolders(cache, []string{m + " " + v + " h1:x\n"}) {
				rel, err := filepath.Rel(cache, p)
				if err != nil || !filepath.IsLocal(rel) || rel == "." || rel == "cache" || rel == filepath.Join("cache", "download") || strings.Contains(rel, "..") && !strings.Contains(filepath.Base(rel), "@") {
					t.Errorf("%q %q opens %s", m, v, p)
				}
			}
		}
	}
}

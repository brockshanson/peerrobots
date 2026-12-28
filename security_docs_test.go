package peerrobots

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	threatRow      = regexp.MustCompile(`^\| ([STRIDE])-(\d\d) \| ([^|]+) \| ([^|]+) \| ([^|]+) \| (.*) \|$`)
	threatCitation = regexp.MustCompile("`([A-Za-z0-9_./-]+\\.(?:go|js)):([^`]+)`")
	markdownLink   = regexp.MustCompile(`\]\(([^)#\s]+)(?:#[^)]*)?\)`)
	attestConst    = regexp.MustCompile(`(?m)^(SBOM_NAME|PROVENANCE_NAME|SUMS_NAME) = '([^']+)'$`)
)

var strideCategory = map[string]string{
	"S": "Spoofing",
	"T": "Tampering",
	"R": "Repudiation",
	"I": "Information disclosure",
	"D": "Denial of service",
	"E": "Elevation of privilege",
}

type threatModelRow struct {
	id, category, status, evidence string
}

func readThreatModel(t *testing.T) []threatModelRow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("docs", "reference", "threat-model.md"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []threatModelRow
	for _, line := range strings.Split(string(data), "\n") {
		m := threatRow.FindStringSubmatch(line)
		if m == nil {
			if strings.HasPrefix(line, "| ") && regexp.MustCompile(`^\| [A-Z]-\d`).MatchString(line) {
				t.Errorf("threat row does not parse: %s", line)
			}
			continue
		}
		rows = append(rows, threatModelRow{id: m[1] + "-" + m[2], category: strings.TrimSpace(m[3]), status: strings.TrimSpace(m[5]), evidence: strings.TrimSpace(m[6])})
		if want := strideCategory[m[1]]; strings.TrimSpace(m[3]) != want {
			t.Errorf("%s-%s: category %q, want %q", m[1], m[2], strings.TrimSpace(m[3]), want)
		}
	}
	return rows
}

func citedTestProblem(path, name string) string {
	data, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		return "cited file is missing"
	}
	text := string(data)
	if strings.HasSuffix(path, ".js") {
		if !strings.Contains(text, "('"+name+"'") && !strings.Contains(text, "(\""+name+"\"") {
			return "no Jest test with that exact name"
		}
		return ""
	}
	if !strings.HasSuffix(path, "_test.go") {
		return "a Go citation must name a _test.go file"
	}
	start := strings.Index(text, "\nfunc "+name+"(")
	if start < 0 {
		return "no Go test function with that name"
	}
	body := text[start+1:]
	if end := strings.Index(body, "\nfunc "); end >= 0 {
		body = body[:end]
	}
	if strings.Contains(body, "PEER_TEST_") {
		return "the test only runs behind a PEER_TEST_* opt-in, so the default gates never run it"
	}
	return ""
}

func TestThreatModelRowsCiteRunnableTests(t *testing.T) {
	rows := readThreatModel(t)
	if len(rows) < 6 {
		t.Fatalf("threat model has %d rows; the table did not parse", len(rows))
	}
	seen := map[string]bool{}
	categories := map[string]bool{}
	for _, row := range rows {
		if seen[row.id] {
			t.Errorf("%s appears twice", row.id)
		}
		seen[row.id] = true
		categories[row.category] = true
		cites := threatCitation.FindAllStringSubmatch(row.evidence, -1)
		switch row.status {
		case "mitigated", "partial":
			if len(cites) == 0 {
				t.Errorf("%s is %s but cites no test", row.id, row.status)
			}
			if row.status == "partial" && !strings.Contains(row.evidence, "Left:") {
				t.Errorf("%s is partial but does not say what is Left:", row.id)
			}
		case "process", "accepted", "gap":
			if len(row.evidence) < 20 {
				t.Errorf("%s is %s and needs a reason in its evidence cell", row.id, row.status)
			}
		default:
			t.Errorf("%s has unknown status %q", row.id, row.status)
		}
		for _, c := range cites {
			if problem := citedTestProblem(c[1], c[2]); problem != "" {
				t.Errorf("%s cites %s:%s: %s", row.id, c[1], c[2], problem)
			}
		}
	}
	for _, want := range strideCategory {
		if !categories[want] {
			t.Errorf("no threat row covers %s", want)
		}
	}
}

func TestSecurityDocsNameTheAttestedReleaseFiles(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("tools", "release", "attest.py"))
	if err != nil {
		t.Fatal(err)
	}
	names := attestConst.FindAllStringSubmatch(string(src), -1)
	if len(names) != 3 {
		t.Fatalf("found %d release file names in tools/release/attest.py, want 3", len(names))
	}
	doc, err := os.ReadFile(filepath.Join("docs", "verify-a-download.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range append(names, []string{"", "", "SOURCE.json"}) {
		if !strings.Contains(string(doc), "`"+n[2]+"`") {
			t.Errorf("docs/verify-a-download.md never names `%s`, which the release ships", n[2])
		}
	}
}

func TestSecurityDocsLinksResolve(t *testing.T) {
	for _, doc := range []string{"SECURITY.md", "docs/verify-a-download.md", "docs/reference/threat-model.md"} {
		data, err := os.ReadFile(filepath.FromSlash(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range markdownLink.FindAllStringSubmatch(string(data), -1) {
			target := m[1]
			if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.FromSlash(doc)), filepath.FromSlash(target))); err != nil {
				t.Errorf("%s links to %s, which does not exist", doc, target)
			}
		}
	}
}

func TestEachSetupGuideKeepsItsOwnReceipt(t *testing.T) {
	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	uninstall := read("docs/uninstall.md")
	applyLine := regexp.MustCompile(`(?m)^\s*peer-setup apply .*--receipt (\S+)`)
	owner := map[string]string{}
	for path, app := range map[string]string{
		"docs/guides/claude-code.md":            "claude",
		"docs/guides/codex.md":                  "codex",
		"integrations/codex/README.md":          "codex",
		"docs/guides/claude-desktop.md":         "claude-desktop",
		"integrations/claude-desktop/README.md": "claude-desktop",
		"docs/guides/tracked-work.md":           "all-hosts",
	} {
		found := applyLine.FindAllStringSubmatch(read(path), -1)
		if len(found) != 1 {
			t.Fatalf("%s has %d apply commands with a receipt, want 1", path, len(found))
		}
		receipt := strings.Trim(found[0][1], `"`)
		if !strings.HasPrefix(receipt, "$HOME/.peerrobots/") {
			t.Errorf("%s saves its receipt at %s, which may not last until uninstall", path, receipt)
		}
		if other, taken := owner[receipt]; taken && other != app {
			t.Errorf("%s and %s share %s, so the second setup overwrites the first", app, other, receipt)
		}
		owner[receipt] = app
		if app != "claude-desktop" && !strings.Contains(uninstall, receipt) {
			t.Errorf("docs/uninstall.md does not name %s from %s", receipt, path)
		}
	}
}

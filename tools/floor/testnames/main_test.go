package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPackageDeclarationsAndSubtestPaths(t *testing.T) {
	dir := t.TempDir()
	for name, source := range map[string]string{
		"regular.go":       "func TestProduction(t *testing.T) {}",
		".stale_test.go":   "func TestHidden(t *testing.T) {}",
		"_ignored_test.go": "func TestIgnored(t *testing.T) {}",
		"real_windows_test.go": `
func Testlower(t *testing.T) {}
type subject struct{}
func (subject) TestMethod(t *testing.T) {}
func TestWrong(*testing.T, int) {}
func TestHelper(t *testing.T) int { return 3 }
func TestTop(t *testing.T) {
	t.Run("nested case", func(t *testing.T) {
		t.Run("known", func(t *testing.T) {})
	})
	t.Run("generated", func(t *testing.T){ t.Run(variable, func(*testing.T){}) })
}
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("package fixture\nimport \"testing\"\n"+source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := index(dir, dir, "example.com/test")
	want := map[string]bool{"TestTop": false, "TestTop/nested_case": false, "TestTop/nested_case/known": false, "TestTop/generated": true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("indexed %v, want %v, error %v", got, want, err)
	}
}

func TestLiteralTableCases(t *testing.T) {
	dir := t.TempDir()
	source := `package fixture
import "testing"
type named struct { note, title string }
var cases=[]named{{"ignore", "case 1"}, {title:"case 2"}}

func TestTables(t *testing.T) {
	for _,name:=range []string{"x","y"}{ t.Run(name, func(t *testing.T){}) }
	for key:=range map[string]string{"test a":"unused","test b":"unused"}{t.Run(key,func(t *testing.T){})}
	for _,tc:=range []struct{name string; n int}{{"charlie",1},{name:"delta",n:2}}{
		t.Run(tc.name,func(t *testing.T){ t.Run("nested",func(t *testing.T){}) })
	}
	for _,tc:=range cases{t.Run(tc.title,func(t *testing.T){})}
}
func TestJoined(t *testing.T) {
	for _,a:=range []string{"x","y"}{for _,b:=range []string{"1","2"}{t.Run(a+"/"+b+"/ask",func(t *testing.T){})}}
}
func TestSameRow(t *testing.T) {
	for k,v:=range map[string]string{"a":"1","b":"2"}{t.Run(k+"/"+v,func(t *testing.T){})}
}
func TestUnknown(t *testing.T) {
	for _,name:=range []string{"x",dynamic()}{t.Run(name,func(t *testing.T){})}
}`
	if err := os.WriteFile(filepath.Join(dir, "table_test.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := index(dir, dir, "example.com/test")
	want := map[string]bool{"TestTables": false, "TestUnknown": true, "TestSameRow": true,
		"TestJoined": false, "TestJoined/x/1/ask": false, "TestJoined/x/2/ask": false, "TestJoined/y/1/ask": false, "TestJoined/y/2/ask": false}
	for _, test := range []string{"x", "y", "test_a", "test_b", "charlie", "charlie/nested", "delta", "delta/nested", "case_1", "case_2"} {
		want["TestTables/"+test] = false
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("indexed %v, want %v: %v", got, want, err)
	}
}

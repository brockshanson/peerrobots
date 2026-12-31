package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func TestResourceLocatorsMapToTheCLIObjectsThatAnswerThem(t *testing.T) {
	digest := strings.Repeat("a", 64)
	id := "eng_0123456789abcdefghjkmnpqr"
	for uri, want := range map[string][]string{
		resultread.StatusURI(id):                     {"status", "--json", id},
		resultread.ResultURI(id, 2, 0, 4096, ""):     {"result", "--json", id, "--turn", "2", "--max-bytes", "4096"},
		resultread.ResultURI(id, 2, 100, 50, digest): {"result", "--json", id, "--turn", "2", "--max-bytes", "50", "--offset", "100", "--expected-sha256", digest},
	} {
		got, _, err := resourceArgv(uri)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s -> %q %v, want %q", uri, got, err, want)
		}
	}
	for _, bad := range []string{
		"https://engagements/" + id + "/status",
		"peer://engagements/not-an-id/status",
		"peer://engagements/" + id + "/status?x=1",
		"peer://engagements/" + id + "/turns/0/result",
		"peer://engagements/" + id + "/turns/1/result?ack=true",
		"peer://engagements/" + id + "/events",
	} {
		if argv, _, err := resourceArgv(bad); err == nil {
			t.Fatalf("%s accepted as %q", bad, argv)
		}
	}
}

func TestResourceReadReturnsTheCLIObjectAsJSONText(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	id := "eng_0123456789abcdefghjkmnpqr"
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		if !reflect.DeepEqual(args, []string{"status", "--json", id}) {
			t.Fatalf("argv %q", args)
		}
		return []byte(`{"rows":[],"status_version":"v1:x"}`), []byte("diagnostic"), nil
	}
	params, _ := json.Marshal(map[string]string{"uri": resultread.StatusURI(id)})
	res, rpcErr := srv.readResource(context.Background(), params)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	contents := res.(map[string]interface{})["contents"].([]map[string]interface{})
	var got map[string]interface{}
	if len(contents) != 1 || contents[0]["mimeType"] != resourceMIMEType || json.Unmarshal([]byte(contents[0]["text"].(string)), &got) != nil || got["status_version"] != "v1:x" {
		t.Fatalf("contents = %v", contents)
	}
	if strings.Contains(contents[0]["text"].(string), "diagnostic") {
		t.Fatal("CLI diagnostics leaked into resource text")
	}
}

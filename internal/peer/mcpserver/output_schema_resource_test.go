package mcpserver

import (
	"context"
	"encoding/json"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func eraTools(t *testing.T, srv *Server, era requestEra) []tool {
	t.Helper()
	res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/list"}, era)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	return res.(map[string]interface{})["tools"].([]tool)
}

func TestModernToolsListOmitsOutputSchemaAndHalves(t *testing.T) {
	for _, experimental := range []string{"", "1"} {
		srv := inspectorServer(t, experimental)
		srv.cfg.HireAvailable = func() bool { return true }
		initializeWith(t, srv, true)
		legacy, modern := eraTools(t, srv, eraLegacy), eraTools(t, srv, eraModern)
		byName := map[string]tool{}
		for _, l := range legacy {
			byName[l.Name] = l
		}
		lb, _ := json.Marshal(legacy)
		mb, _ := json.Marshal(modern)
		t.Logf("experimental=%q: legacy %d bytes, modern %d bytes", experimental, len(lb), len(mb))
		if len(mb)*2 > len(lb) {
			t.Errorf("modern tools/list is %d bytes, not half of legacy's %d", len(mb), len(lb))
		}
		if strings.Contains(string(mb), `"outputSchema"`) {
			t.Error("a modern tool still carries an inline outputSchema")
		}
		for _, m := range modern {
			l, ok := byName[m.Name]
			if !ok {
				t.Fatalf("%s is listed only in the modern era", m.Name)
			}
			if m.Meta[outputSchemaMetaKey] != outputSchemaURI(m.Name) {
				t.Errorf("%s: _meta does not point at its schema: %v", m.Name, m.Meta)
			}
			if l.OutputSchema == nil || l.Meta[outputSchemaMetaKey] != nil {
				t.Errorf("%s: the legacy tool lost its schema or gained the pointer", m.Name)
			}
		}
	}
}

func TestOutputSchemaResourcesServeTheLegacySchema(t *testing.T) {
	srv := inspectorServer(t, "1")
	srv.cfg.HireAvailable = func() bool { return true }
	initializeWith(t, srv, false)
	listRes, _ := srv.dispatch(context.Background(), rpcRequest{Method: "resources/list"}, eraModern)
	listed := map[string]bool{}
	for _, r := range listRes.(map[string]interface{})["resources"].([]interface{}) {
		listed[r.(map[string]interface{})["uri"].(string)] = true
	}
	var schemas []interface{}
	for _, lt := range eraTools(t, srv, eraLegacy) {
		uri := outputSchemaURI(lt.Name)
		if !listed[uri] {
			t.Errorf("resources/list does not name %s", uri)
		}
		params, _ := json.Marshal(map[string]string{"uri": uri})
		res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "resources/read", Params: params}, eraModern)
		if rpcErr != nil {
			t.Fatalf("%s: %s", uri, rpcErr.Message)
		}
		text := res.(map[string]interface{})["contents"].([]map[string]interface{})[0]["text"].(string)
		var got, want interface{}
		_ = json.Unmarshal([]byte(text), &got)
		raw, _ := json.Marshal(lt.OutputSchema)
		_ = json.Unmarshal(raw, &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s does not serve %s's legacy outputSchema", uri, lt.Name)
		}
		schemas = append(schemas, got)
	}
	params, _ := json.Marshal(map[string]string{"uri": "peer://tools/nope/output-schema"})
	if _, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "resources/read", Params: params}, eraModern); rpcErr == nil {
		t.Error("an unknown tool's schema was served")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	data, _ := json.Marshal(schemas)
	script := `const Ajv=require('ajv/dist/2020');const add=require('ajv-formats');for(const s of JSON.parse(require('fs').readFileSync(0,'utf8'))){const ajv=new Ajv({strict:false});add(ajv);ajv.compile(s)}`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "../../.."
	cmd.Stdin = strings.NewReader(string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("a served schema does not compile standalone: %v\n%s", err, out)
	}
}

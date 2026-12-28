package engage

import (
	_ "embed"
	"encoding/json"
)

//go:embed ask_budget_schema.json
var askBudgetSchemaJSON []byte

// AskBudgetSchema is the canonical closed custody shape, embedded inline in
// CLI schemas (checked by TestAskBudgetSchemaCopies) and MCP outputSchema.
func AskBudgetSchema() interface{} {
	var schema interface{}
	if err := json.Unmarshal(askBudgetSchemaJSON, &schema); err != nil {
		panic(err)
	}
	return schema
}

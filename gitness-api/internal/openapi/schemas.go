package openapi

import (
	_ "embed"
	"strings"
)

//go:embed schemas.txt
var schemasText string

// Schemas are the answers of the API: a name, then its fields in the DSL of the parameters. A
// name which isn't in schemas.txt is documented as an object without details.
var Schemas = func() map[string]string {
	out := map[string]string{}
	for _, block := range strings.Split(strings.TrimSpace(schemasText), "\n\n") {
		name, fields, _ := strings.Cut(block, "\n")
		out[strings.TrimSpace(name)] = fields
	}
	return out
}()

package profile

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

// TestContractCorpus is a differential contract gate. Shape cases must agree
// between the published Draft 2020-12 schema and Go. Semantic-only cases are
// deliberately accepted by JSON Schema and rejected by Go's cross-reference
// validation pass.
func TestContractCorpus(t *testing.T) {
	schema := compileProfileSchema(t)
	tests := []struct {
		name        string
		mutate      func(*Profile)
		schemaValid bool
		goValid     bool
	}{
		{name: "valid baseline", schemaValid: true, goValid: true},
		{
			name:        "enum requires values",
			mutate:      func(p *Profile) { p.Properties[0].Value = ValueSchema{Type: "enum"} },
			schemaValid: false,
			goValid:     false,
		},
		{
			name: "non-enum prohibits values",
			mutate: func(p *Profile) {
				p.Properties[0].Value = ValueSchema{Type: "integer", Enum: []EnumValue{{Value: 1, Label: "One"}}}
			},
			schemaValid: false,
			goValid:     false,
		},
		{
			name:        "range is numeric only",
			mutate:      func(p *Profile) { p.Properties[0].Value = ValueSchema{Type: "boolean", Minimum: pointer(0)} },
			schemaValid: false,
			goValid:     false,
		},
		{
			name: "duplicate enum label is semantic",
			mutate: func(p *Profile) {
				p.Properties[0].Value = ValueSchema{Type: "enum", Enum: []EnumValue{{Value: 1, Label: "One"}, {Value: 2, Label: "One"}}}
			},
			schemaValid: true,
			goValid:     false,
		},
		{
			name:        "unknown scope reference is semantic",
			mutate:      func(p *Profile) { p.Properties[0].Scope = "missing.scope" },
			schemaValid: true,
			goValid:     false,
		},
		{
			name:        "unicode character limit agrees",
			mutate:      func(p *Profile) { p.Manufacturer = strings.Repeat("界", MaxTextCharacters) },
			schemaValid: true,
			goValid:     true,
		},
		{
			name:        "unicode character overflow agrees",
			mutate:      func(p *Profile) { p.Manufacturer = strings.Repeat("界", MaxTextCharacters+1) },
			schemaValid: false,
			goValid:     false,
		},
		{
			name:        "terminal control character agrees",
			mutate:      func(p *Profile) { p.Manufacturer = "ACME\nFORGED" },
			schemaValid: false,
			goValid:     false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			profile := validationProfile()
			if test.mutate != nil {
				test.mutate(&profile)
			}
			document, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(document))
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(instance); (err == nil) != test.schemaValid {
				t.Fatalf("JSON Schema valid = %t, want %t: %v", err == nil, test.schemaValid, err)
			}
			if err := profile.Validate(); (err == nil) != test.goValid {
				t.Fatalf("Go Validate valid = %t, want %t: %v", err == nil, test.goValid, err)
			}
		})
	}
}

func compileProfileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	schema, err := compiler.Compile("../schema/device-profile.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func pointer(value float64) *float64 { return &value }

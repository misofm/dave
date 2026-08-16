package strictjson

import (
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	for _, test := range []struct {
		name     string
		document string
		want     string
	}{
		{name: "valid nested", document: `{"a":[{"b":1}],"b":2}`},
		{name: "duplicate top level", document: `{"value":1,"value":0}`, want: `duplicate object key "value"`},
		{name: "duplicate nested", document: `{"payload":{"slot":7,"slot":0}}`, want: `duplicate object key "slot"`},
		{name: "trailing value", document: `{} {}`, want: "more than one JSON value"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Validate([]byte(test.document))
			if test.want == "" && err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("Validate() error = %v, want %q", err, test.want)
			}
		})
	}
}

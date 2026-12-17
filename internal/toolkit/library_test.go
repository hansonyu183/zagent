package toolkit

import (
	"slices"
	"testing"
)

func TestTargets(t *testing.T) {
	d := Directory{"a": {Department: "sales", Templates: []string{"read"}}, "b": {Department: "sales"}, "c": {Templates: []string{"read"}}}
	for _, tc := range []struct{ targets, want []string }{
		{[]string{"agent:a", "agent:b"}, []string{"a", "b"}},
		{[]string{"department:sales", "agent:a"}, []string{"a", "b"}},
		{[]string{"template:read"}, []string{"a", "c"}},
		{[]string{"agent:a", "agent:absent"}, nil},
		{[]string{"department:"}, nil},
	} {
		got, err := d.resolve(tc.targets)
		if (err != nil) != (tc.want == nil) || !slices.Equal(got, tc.want) {
			t.Fatalf("%v got %v %v", tc.targets, got, err)
		}
	}
}

func TestDeploymentRequiresVersion(t *testing.T) {
	if _, err := next(Command{Action: "deploy", Mode: "sandbox"}, Install{}); err == nil {
		t.Fatal("accepted empty version")
	}
}

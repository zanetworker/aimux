package evals

import (
	"strings"
	"testing"
)

// Continuous learning's failure-type list becomes aimux's: ids and descriptions kept; its free-text examples are
// not case keys and are left out; every type is shared as a tag.
func TestFailureTypesFromCL(t *testing.T) {
	// The shape of ~/.claude/cl-failure-clusters.json: the list under "clusters", with the file's version.
	data := []byte(`{"version":4,"generated_from":"x","clusters":[{"name":"verify_before_concluding","description":"declares without checking","examples":["said it ran"]},
	{"name":"invisible_output","description":"claims output the user cannot see"}]}`)
	got, err := FailureTypesFromCL(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("not a valid list: %v", err)
	}
	if len(got.Types) != 2 || got.Types[0].ID != "verify_before_concluding" || got.Types[1].Description != "claims output the user cannot see" ||
		len(got.Types[0].Examples) != 0 || !got.Types[0].Share || got.Version != 4 {
		t.Fatalf("types %+v", got)
	}
	// A bare list, with no version, is version 1.
	if bare, err := FailureTypesFromCL([]byte(`[{"name":"a","description":"x"}]`)); err != nil || bare.Version != 1 || len(bare.Types) != 1 {
		t.Errorf("bare list: %+v, %v", bare, err)
	}
	for name, bad := range map[string]string{
		"not json":     `nope`,
		"bad id":       `[{"name":"Has Spaces","description":"x"}]`,
		"duplicate id": `[{"name":"a","description":"x"},{"name":"a","description":"y"}]`,
	} {
		if _, err := FailureTypesFromCL([]byte(bad)); err == nil || !strings.Contains(err.Error(), "failure types") {
			t.Errorf("%s: %v; want refused", name, err)
		}
	}
}

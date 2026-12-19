package evals

import (
	"encoding/json"
	"fmt"
)

// FailureTypesFromCL turns continuous learning's failure-type list (~/.claude/cl-failure-clusters.json: the list
// under "clusters", or a bare list) into aimux's. Ids and descriptions are kept; continuous learning's examples are
// free text, not case keys, and are left out. Every type is shared, so cases exported elsewhere carry it as a tag.
func FailureTypesFromCL(data []byte) (FailureTypes, error) {
	type cluster struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	var wrapped struct {
		Version  *int      `json:"version"`
		Clusters []cluster `json:"clusters"`
	}
	var list []cluster
	if err := json.Unmarshal(data, &wrapped); err == nil && wrapped.Clusters != nil {
		list = wrapped.Clusters
	} else if err := json.Unmarshal(data, &list); err != nil {
		return FailureTypes{}, fmt.Errorf("read continuous learning's failure types: %w", err)
	}
	out := FailureTypes{Schema: FailureTypesSchema, Version: 1}
	if wrapped.Version != nil && *wrapped.Version > 0 {
		out.Version = *wrapped.Version
	}
	for _, c := range list {
		out.Types = append(out.Types, FailureType{ID: c.Name, Description: c.Description, Share: true})
	}
	if err := out.Validate(); err != nil {
		return FailureTypes{}, fmt.Errorf("continuous learning's failure types: %w", err)
	}
	return out, nil
}

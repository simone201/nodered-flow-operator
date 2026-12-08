package nodered

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
)

const ownerVariable = "NODERED_FLOW_OPERATOR_UID"

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)

type Node map[string]json.RawMessage

type Tab struct {
	ID    string
	Owner string
	Adopt bool
}

type Metadata struct {
	DefaultLabel string
	Label        *string
	Description  *string
	Disabled     *bool
}

func ManagedTab(uid, adoptID string) Tab {
	if adoptID != "" {
		return Tab{ID: adoptID, Owner: uid, Adopt: true}
	}
	hash := sha256.Sum256([]byte(uid))
	return Tab{ID: fmt.Sprintf("%x", hash[:8]), Owner: uid}
}

func (tab Tab) Parse(data []byte, metadata Metadata) ([]Node, error) {
	var nodes []Node
	if err := json.Unmarshal(data, &nodes); err != nil || len(nodes) == 0 {
		return nil, errors.New("expected a non-empty editor export array")
	}
	var workspace Node
	ids := make(map[string]bool, len(nodes))
	for i, node := range nodes {
		id, kind := node.string("id"), node.string("type")
		if !idPattern.MatchString(id) || id == "global" || id == "__proto__" || id == "constructor" || id == "prototype" || kind == "" || ids[id] {
			return nil, fmt.Errorf("export object %d has a missing, invalid, or duplicate id or type", i+1)
		}
		ids[id] = true
		if _, ok := node["credentials"]; ok {
			return nil, errors.New("inline node credentials are unsupported")
		}
		switch kind {
		case "tab":
			if workspace != nil {
				return nil, errors.New("expected exactly one tab")
			}
			workspace = node
		case "subflow", "global-config":
			return nil, errors.New("subflow definitions and global config are unsupported in the export")
		}
	}
	if workspace == nil {
		return nil, errors.New("expected exactly one tab")
	}
	if err := workspace.validateMetadata(); err != nil {
		return nil, err
	}
	sourceID := workspace.string("id")
	if tab.Adopt && sourceID != tab.ID {
		return nil, errors.New("the export tab ID must match adoptTabID")
	}
	desired := []Node{workspace}
	for _, node := range nodes {
		if node.string("type") == "tab" {
			continue
		}
		if node.string("z") != sourceID {
			return nil, errors.New("the export contains a node outside the tab")
		}
		if node.string("id") == tab.ID {
			return nil, errors.New("a node ID matches the destination tab ID")
		}
		node.set("z", tab.ID)
		desired = append(desired, node)
	}
	workspace.set("id", tab.ID)
	label := workspace.string("label")
	if label == "" {
		label = metadata.DefaultLabel
	}
	if metadata.Label != nil {
		label = *metadata.Label
	}
	workspace.set("label", label)
	if metadata.Description != nil {
		workspace.set("info", *metadata.Description)
	}
	if metadata.Disabled != nil {
		workspace.set("disabled", *metadata.Disabled)
	}
	var env []Node
	if raw, ok := workspace["env"]; ok && json.Unmarshal(raw, &env) != nil {
		return nil, errors.New("invalid tab environment")
	}
	for _, variable := range env {
		if variable == nil || variable.string("name") == "" || variable.string("name") == ownerVariable {
			return nil, errors.New("invalid or reserved tab environment variable")
		}
	}
	owner := Node{}
	owner.set("name", ownerVariable)
	owner.set("type", "str")
	owner.set("value", tab.Owner)
	workspace.set("env", append(env, owner))
	return desired, nil
}

// Merge returns nil when the destination already matches. A nil desired tab means cleanup.
func (tab Tab) Merge(current, desired []Node, confirmed bool) ([]Node, error) {
	var workspace Node
	var found []Node
	unrelated := make(map[string]bool)
	insertAt := len(current)
	for i, node := range current {
		id, kind := node.string("id"), node.string("type")
		switch {
		case id == tab.ID:
			if kind != "tab" || workspace != nil {
				return nil, errors.New("destination tab ID collides with another object")
			}
			workspace = node
			insertAt = i
			found = append(found, node)
		case kind != "tab" && kind != "subflow" && node.string("z") == tab.ID:
			found = append(found, node)
		default:
			unrelated[id] = true
		}
	}
	if workspace == nil {
		if len(found) > 0 {
			return nil, errors.New("destination contains scoped nodes without the tab")
		}
		if desired == nil {
			return nil, nil
		}
		if tab.Adopt && !confirmed {
			return nil, errors.New("adoption requires an existing tab")
		}
	} else {
		owner, err := workspace.owner()
		if err != nil {
			return nil, err
		}
		if owner != tab.Owner {
			if desired == nil && !confirmed {
				return nil, nil
			}
			if owner != "" || !tab.Adopt || confirmed {
				return nil, errors.New("destination tab ownership does not match")
			}
		}
	}
	for _, node := range desired {
		if unrelated[node.string("id")] {
			return nil, errors.New("a desired node ID is already in use outside the tab")
		}
	}
	if sameNodes(found, desired) {
		return nil, nil
	}
	merged := make([]Node, 0, len(current)-len(found)+len(desired))
	for i, node := range current {
		if i == insertAt {
			merged = append(merged, desired...)
		}
		kind := node.string("type")
		if node.string("id") != tab.ID && (node.string("z") != tab.ID || kind == "tab" || kind == "subflow") {
			merged = append(merged, node)
		}
	}
	if insertAt == len(current) {
		merged = append(merged, desired...)
	}
	return merged, nil
}

func (n Node) owner() (string, error) {
	var env []Node
	if raw, ok := n["env"]; ok && json.Unmarshal(raw, &env) != nil {
		return "", errors.New("destination tab has an invalid environment")
	}
	var uid string
	for _, variable := range env {
		if variable.string("name") != ownerVariable {
			continue
		}
		value := variable.string("value")
		if uid != "" || value == "" || variable.string("type") != "str" {
			return "", errors.New("destination tab has an invalid ownership marker")
		}
		uid = value
	}
	return uid, nil
}

func (n Node) validateMetadata() error {
	for _, field := range []string{"label", "info"} {
		var value string
		if raw, ok := n[field]; ok && (bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &value) != nil) {
			return fmt.Errorf("tab %s must be a string", field)
		}
	}
	var disabled bool
	if raw, ok := n["disabled"]; ok && (bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &disabled) != nil) {
		return errors.New("tab disabled must be a boolean")
	}
	return nil
}

func (n Node) string(key string) string {
	var s string
	_ = json.Unmarshal(n[key], &s)
	return s
}

func (n Node) set(key string, value any) {
	// All callers pass primitives or already validated JSON objects.
	n[key], _ = json.Marshal(value)
}

func sameNodes(current, desired []Node) bool {
	if len(current) != len(desired) {
		return false
	}
	byID := make(map[string]Node, len(current))
	for _, node := range current {
		byID[node.string("id")] = node
	}
	for _, node := range desired {
		other := byID[node.string("id")]
		if len(node) != len(other) {
			return false
		}
		for key, value := range node {
			if !sameJSON(value, other[key]) {
				return false
			}
		}
	}
	return true
}

func sameJSON(left, right json.RawMessage) bool {
	if bytes.Equal(left, right) {
		return true
	}
	var a, b any
	// Match the JavaScript runtime's numeric equality without rewriting the payload.
	return json.Unmarshal(left, &a) == nil && json.Unmarshal(right, &b) == nil && reflect.DeepEqual(a, b)
}

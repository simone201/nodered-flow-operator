package nodered

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestMergeAdoptionAndCleanup(t *testing.T) {
	tab := ManagedTab("owner", "existing")
	desired, err := tab.Parse([]byte(`[
		{"id":"existing","type":"tab","label":"Export","env":[{"name":"REGION","type":"str","value":"eu"}]},
		{"id":"node","type":"debug","z":"existing","config":{"foo":true,"bar":42}}
	]`), Metadata{DefaultLabel: "Default"})
	if err != nil {
		t.Fatal(err)
	}
	current := decodeNodes(t, `[
		{"id":"first","type":"tab"},
		{"id":"existing","type":"tab"},
		{"id":"old","type":"inject","z":"existing"},
		{"id":"last","type":"tab"}
	]`)
	if merged, err := tab.Merge(current, nil, false); err != nil || merged != nil {
		t.Fatalf("unclaimed adoption is not a deletion target: %v, %v", merged, err)
	}
	merged, err := tab.Merge(current, desired, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 4 || merged[0].string("id") != "first" || merged[3].string("id") != "last" {
		t.Fatalf("unrelated tabs changed: %v", merged)
	}
	var sameConfig json.RawMessage = []byte(`{"bar":4.2e1,"foo":true}`)
	merged[2] = maps.Clone(merged[2])
	merged[2]["config"] = sameConfig
	if diff, err := tab.Merge(merged, desired, true); err != nil || diff != nil {
		t.Fatalf("unchanged tab was redeployed: %v, %v", diff, err)
	}
	if _, err := tab.Merge(current, nil, true); err == nil {
		t.Fatal("confirmed tab without its ownership marker must not be deleted")
	}
	if _, err := ManagedTab("another", "existing").Merge(merged, desired, false); err == nil {
		t.Fatal("adopted a tab owned by another flow")
	}
	cleaned, err := tab.Merge(merged, nil, true)
	if err != nil || len(cleaned) != 2 || cleaned[0].string("id") != "first" || cleaned[1].string("id") != "last" {
		t.Fatalf("incorrect cleanup: %v, %v", cleaned, err)
	}
	if _, err := tab.Merge(cleaned, desired, false); err == nil {
		t.Fatal("adopted an absent tab")
	}
	if _, err := tab.Merge(cleaned, desired, true); err != nil {
		t.Fatalf("confirmed tab should recover from remote deletion: %v", err)
	}
}

func TestSingleTabExport(t *testing.T) {
	tab := ManagedTab("uid", "")
	for name, data := range map[string]string{
		"malformed":          `not JSON`,
		"two tabs":           `[{"id":"source","type":"tab"},{"id":"other","type":"tab"}]`,
		"duplicate ID":       `[{"id":"source","type":"tab"},{"id":"source","type":"debug","z":"source"}]`,
		"global config":      `[{"id":"source","type":"tab"},{"id":"global-config","type":"mqtt-broker"}]`,
		"subflow":            `[{"id":"source","type":"tab"},{"id":"sub","type":"subflow"}]`,
		"inline credentials": `[{"id":"source","type":"tab","credentials":{}}]`,
		"reserved variable":  `[{"id":"source","type":"tab","env":[{"name":"NODERED_FLOW_OPERATOR_UID","value":"uid","type":"str"}]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := tab.Parse([]byte(data), Metadata{}); err == nil {
				t.Fatal("accepted invalid export")
			}
		})
	}
	label, description, disabled := "CR label", "CR description", false
	desired, err := tab.Parse([]byte(`[
		{"id":"source","type":"tab","label":"Export","disabled":true},
		{"id":"node","type":"debug","z":"source"}
	]`), Metadata{Label: &label, Description: &description, Disabled: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	if desired[0].string("id") != tab.ID || desired[0].string("label") != label ||
		desired[0].string("info") != description || string(desired[0]["disabled"]) != "false" ||
		desired[1].string("id") != "node" || desired[1].string("z") != tab.ID {
		t.Fatalf("unexpected normalized export: %v", desired)
	}
	existing := decodeNodes(t, `[{"id":"other","type":"tab"},{"id":"node","type":"inject","z":"other"}]`)
	if _, err := tab.Merge(existing, desired, false); err == nil {
		t.Fatal("replaced a node owned by an unrelated tab")
	}
	singleTab := decodeNodes(t, `[{"id":"source","type":"tab"}]`)
	only, err := ManagedTab("uid", "source").Parse([]byte(`[{"id":"source","type":"tab"}]`), Metadata{})
	if err != nil {
		t.Fatal(err)
	}
	owned, err := ManagedTab("uid", "source").Merge(singleTab, only, false)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := ManagedTab("uid", "source").Merge(owned, nil, true)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("cleanup of final tab must deploy an empty array: %v, %v", empty, err)
	}
}

func decodeNodes(t *testing.T, data string) []Node {
	t.Helper()
	var nodes []Node
	if err := json.Unmarshal([]byte(data), &nodes); err != nil {
		t.Fatal(err)
	}
	return nodes
}

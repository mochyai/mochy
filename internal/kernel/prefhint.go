package kernel

import "encoding/json"

// PrefTopic is the store.Hints topic every preference owner publishes when an
// owner's preferences change; its payload is a PrefHint.
const PrefTopic = "account-pref-changed"

// PrefHint is the payload of PrefTopic. Topic names which preference to
// re-read; Tree narrows an agent draft's hint to its tree; Paths narrows a
// topic's hint to specific scope tokens (empty means the whole topic).
type PrefHint struct {
	Owner OwnerID  `json:"owner"`
	Topic string   `json:"topic"`
	Tree  TreeID   `json:"tree,omitempty"`
	Paths []string `json:"paths,omitempty"`
}

// Encode serializes h as JSON for store.Hints.Publish.
func (h PrefHint) Encode() ([]byte, error) { return json.Marshal(h) }

// DecodePrefHint parses a PrefTopic payload produced by Encode.
func DecodePrefHint(b []byte) (PrefHint, error) {
	var h PrefHint
	err := json.Unmarshal(b, &h)
	return h, err
}

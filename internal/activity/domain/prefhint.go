package domain

import "github.com/mochyai/mochy/internal/kernel"

// PrefTopic is the Hint every preference owner publishes when an owner's
// preferences change; its payload is a PrefHint.
const PrefTopic = kernel.PrefTopic

// PrefHint is the payload of PrefTopic. Topic names which preference to
// re-read; Tree narrows an agent draft's hint to its tree.
type PrefHint = kernel.PrefHint

func DecodePrefHint(b []byte) (PrefHint, error) { return kernel.DecodePrefHint(b) }

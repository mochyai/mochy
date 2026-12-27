package media

import "strings"

// The refusal does not identify which URL failed in a mixed request.
const textLinkRefused = "Cannot fetch content from the provided URL"

// LinkRefused reports whether an upstream error indicates the provider could
// not fetch a projected attachment URL.
func LinkRefused(linked LinkKinds, err error, errBody []byte) bool {
	if linked == 0 {
		return false
	}
	return strings.Contains(err.Error(), textLinkRefused) || strings.Contains(string(errBody), textLinkRefused)
}

package freehand

import "slices"

// ValidPreferences checks a stored snapshot against the same closed choices
// as personal edits. An empty object is a valid result of forgetting.
func ValidPreferences(p map[string]string) bool {
	for key, value := range p {
		if !slices.Contains(choices[key], value) {
			return false
		}
	}
	return p != nil
}

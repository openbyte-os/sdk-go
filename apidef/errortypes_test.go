package apidef

import (
	"maps"
	"slices"
	"testing"
)

// The platform's envelope lists these types for callers, in sdk-go's
// openapi/platform.yaml; a type added here is added there too.
func TestEveryErrorIsOfAListedType(t *testing.T) {
	listed := []string{ErrorInvalidRequest, ErrorAuthentication, ErrorPermission, ErrorConflict, ErrorRateLimit, ErrorOperation, ErrorPlatform}
	// errorTypes holds only the platform's own codes; every other code is an
	// operation's.
	types := append(slices.Collect(maps.Values(errorTypes)), ErrorOperation)
	slices.Sort(listed)
	slices.Sort(types)
	if got := slices.Compact(types); !slices.Equal(got, listed) {
		t.Errorf("types %v, want %v", got, listed)
	}
}

//go:build !wasip1

package transformer

// exchange is provided by the platform; a transformer built for any other
// target has no app to call.
func exchange([]byte) []byte { return nil }

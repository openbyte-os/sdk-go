package openapi

import (
	"net/http"
	"time"
)

// Handler serves an app's OpenAPI document for the platform to pull, with
// the day it was built. Mount it at app.PathAPI.
func Handler(raw []byte, built time.Time) (http.Handler, error) {
	body, err := WithBuilt(raw, built)
	if err != nil {
		return nil, err
	}
	if _, err := Check(body); err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", ContentType)
		_, _ = w.Write(body)
	}), nil
}

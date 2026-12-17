package openapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// meetsPlatform reports what a wire body breaks of the platform model it is
// written as, or nil when it meets it.
func meetsPlatform(t *testing.T, model, body string) error {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	c := &checker{models: platformSchemas, sets: map[*any]map[any]bool{}}
	c.meets("body", value, map[string]any{"$ref": componentSchemas + model})
	return c.errs.err()
}

func TestThePlatformModelsDescribeTheWire(t *testing.T) {
	for name, c := range map[string]struct{ model, body string }{
		"an answer's meta from the gateway": {MetaName, `{"trace_id":"trace-1"}`},
		"an answer's meta from an app":      {MetaName, `{}`},
		"a page with more":                  {PageMetaName, `{"has_more":true,"next_cursor":"c2","trace_id":"trace-1"}`},
		"the last page":                     {PageMetaName, `{"has_more":false,"next_cursor":null}`},
		"a failure":                         {ErrorEnvelopeName, `{"error":{"code":"not_found","message":"No thing has the ID."},"meta":{"trace_id":"trace-1"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			if err := meetsPlatform(t, c.model, c.body); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestThePlatformModelsRefuseWhatTheWireNeverHolds(t *testing.T) {
	for name, c := range map[string]struct{ model, body, want string }{
		"a page without its cursor": {PageMetaName, `{"has_more":false}`, "body: lacks the required field next_cursor"},
		"a meta field of no one's":  {MetaName, `{"trace_id":"trace-1","other":"x"}`, "body: other is not a field of the object"},
		"a trace that isn't text":   {MetaName, `{"trace_id":1}`, "body/trace_id:"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := meetsPlatform(t, c.model, c.body); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
}

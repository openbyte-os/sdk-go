package openapi

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/openbyte-os/sdk-go/apidef"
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
		"an answer's meta from the gateway":   {MetaName, `{"trace_id":"trace-1"}`},
		"an answer's meta from an app":        {MetaName, `{}`},
		"a page with more":                    {PageMetaName, `{"has_more":true,"next_cursor":"c2","trace_id":"trace-1"}`},
		"the last page":                       {PageMetaName, `{"has_more":false,"next_cursor":null}`},
		"an app's failure":                    {ErrorEnvelopeName, `{"error":{"code":"offer_expired","message":"The offer has expired."},"meta":{}}`},
		"a failure of a declared code":        {ErrorEnvelopeName, `{"error":{"type":"operation","code":"offer_expired","message":"The offer has expired."},"meta":{"trace_id":"trace-1"}}`},
		"a failure of the request's values":   {ErrorEnvelopeName, `{"error":{"type":"invalid_request","code":"validation_failed","message":"The request is not valid.","param":"body.email","errors":[{"param":"body.email","code":"required","message":"is required"},{"param":"query.size","code":"unknown","message":"is not a parameter of this operation"}]},"meta":{"trace_id":"trace-1"}}`},
		"a platform failure with its docs":    {ErrorEnvelopeName, `{"error":{"type":"platform","code":"upstream_error","message":"The request could not be completed.","doc_url":"https://docs.example/errors/upstream_error"},"meta":{"trace_id":"trace-1"}}`},
		"a failure of a type added later":     {ErrorEnvelopeName, `{"error":{"type":"billing","code":"x"},"meta":{}}`},
		"a field error of a code added later": {ErrorEnvelopeName, `{"error":{"code":"validation_failed","errors":[{"param":"body.a","code":"too_late","message":"m"}]},"meta":{}}`},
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
		"a page without its cursor":         {PageMetaName, `{"has_more":false}`, "body: lacks the required field next_cursor"},
		"a meta field of no one's":          {MetaName, `{"trace_id":"trace-1","other":"x"}`, "body: other is not a field of the object"},
		"a trace that isn't text":           {MetaName, `{"trace_id":1}`, "body/trace_id:"},
		"a trace of null":                   {MetaName, `{"trace_id":null}`, "body/trace_id:"},
		"a page's trace of null":            {PageMetaName, `{"has_more":false,"next_cursor":null,"trace_id":null}`, "body/trace_id:"},
		"a field error without its message": {ErrorEnvelopeName, `{"error":{"code":"validation_failed","errors":[{"param":"body.a","code":"required"}]},"meta":{}}`, "body/error/errors/0: lacks the required field message"},
		"a field error without its param":   {ErrorEnvelopeName, `{"error":{"code":"validation_failed","errors":[{"code":"required","message":"m"}]},"meta":{}}`, "body/error/errors/0: lacks the required field param"},
		"a field error without its code":    {ErrorEnvelopeName, `{"error":{"code":"validation_failed","errors":[{"param":"body.a","message":"m"}]},"meta":{}}`, "body/error/errors/0: lacks the required field code"},
		"an error field of no one's":        {ErrorEnvelopeName, `{"error":{"code":"x","detail":"internal"},"meta":{}}`, "body/error: detail is not a field of the object"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := meetsPlatform(t, c.model, c.body); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
}

// listed returns the values a description lists as "- value: meaning" lines, sorted.
func listed(t *testing.T, schema any, path ...string) []string {
	t.Helper()
	for _, key := range path {
		schema = schema.(map[string]any)[key]
	}
	var values []string
	for _, line := range strings.Split(schema.(map[string]any)["description"].(string), "\n") {
		if rest, ok := strings.CutPrefix(line, "- "); ok {
			if value, _, ok := strings.Cut(rest, ":"); ok {
				values = append(values, value)
			}
		}
	}
	slices.Sort(values)
	return values
}

func TestTheErrorDescriptionsListEveryValue(t *testing.T) {
	failure := []string{ErrorEnvelopeName, "properties", "error", "properties"}
	types := []string{apidef.ErrorInvalidRequest, apidef.ErrorAuthentication, apidef.ErrorPermission, apidef.ErrorConflict, apidef.ErrorRateLimit, apidef.ErrorOperation, apidef.ErrorPlatform}
	codes := []string{apidef.FieldRequired, apidef.FieldUnknown, apidef.FieldInvalid}
	slices.Sort(types)
	slices.Sort(codes)
	if got := listed(t, platformSchemas, append(failure, "type")...); !slices.Equal(got, types) {
		t.Errorf("types %v, want %v", got, types)
	}
	if got := listed(t, platformSchemas, append(failure, "errors", "items", "properties", "code")...); !slices.Equal(got, codes) {
		t.Errorf("field codes %v, want %v", got, codes)
	}
}

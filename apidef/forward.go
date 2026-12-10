package apidef

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Option changes how Execute and ErrorResult serve a call.
type Option func(*options)

type options struct {
	// forward is set for a FormatAPI operation, whose revisions with no
	// mapping are the app's own endpoint, called at forward.basePath.
	forward *forwarding
	// enveloped is set for an app that writes the platform envelope itself:
	// {data, meta} for an answer and {error, meta} for a failure.
	enveloped bool
}

type forwarding struct{ basePath string }

// Forward serves a FormatAPI operation: a revision with no mapping is the
// app's own endpoint, called at basePath followed by its path, and every
// response is wrapped in the platform envelope.
func Forward(basePath string) Option {
	return func(o *options) { o.forward = &forwarding{basePath: basePath} }
}

// Enveloped serves an app that writes the platform envelope itself: the
// gateway checks the envelope, then serves its data in its own.
func Enveloped() Option {
	return func(o *options) { o.enveloped = true }
}

func optionsOf(opts []Option) options {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// forwardCall is the app call that serves rev: its own endpoint, sent the
// checked request.
func (x *execution) forwardCall(rev *Revision, roots map[string]any) (*outcome, error) {
	call := &BackendCall{
		Name: "endpoint", Type: "http", Method: rev.Method, PathParams: map[string]string{},
		Query: url.Values{}, Headers: http.Header{}, AppVersion: rev.AppVersion,
	}
	params, _ := roots["path"].(map[string]any)
	var unplaceable string
	path := placeholder.ReplaceAllStringFunc(rev.Path, func(match string) string {
		name := match[1 : len(match)-1]
		value, _ := text(params[name])
		if value == "." || value == ".." || strings.ContainsAny(value, "/\\?#") {
			unplaceable = name
		}
		call.PathParams[name] = value
		return url.PathEscape(value)
	})
	if unplaceable != "" {
		return nil, &Error{Status: http.StatusBadRequest, Code: CodeValidationFailed, Message: "The path parameter " + unplaceable + " cannot hold a slash, ?, # or a dot segment.",
			Fields: []FieldError{{Param: "path." + unplaceable, Code: FieldInvalid, Message: "cannot be placed in a path"}}}
	}
	call.Path = x.forward.basePath + path
	query, _ := roots["query"].(map[string]any)
	for name, value := range query {
		for _, v := range listOf(value) {
			if s, ok := text(v); ok {
				call.Query.Add(name, s)
			}
		}
	}
	header, _ := roots["header"].(map[string]any)
	for name, value := range header {
		if s, ok := text(value); ok {
			call.Headers.Set(name, s)
		}
	}
	if body, has := roots["body"]; has {
		raw, err := encodeBody(rev.Body, body)
		if err != nil {
			return nil, upstream("the request could not be encoded: %v", err)
		}
		call.Body = raw
		call.Headers.Set("Content-Type", contentType(rev.Body.ContentType))
	}
	reply, err := x.send(call)
	if err != nil {
		return nil, err
	}
	if reply.Status >= 400 {
		return nil, rev.appError(reply, x.enveloped)
	}
	return rev.forwarded(reply, x.enveloped)
}

func listOf(value any) []any {
	if list, ok := value.([]any); ok {
		return list
	}
	return []any{value}
}

const maxCursorLength = 1024

// forwarded checks the app's answer against the declared response.
func (rev *Revision) forwarded(reply *BackendReply, enveloped bool) (*outcome, error) {
	declared := rev.Responses[strconv.Itoa(reply.Status)]
	if declared == nil {
		return nil, upstream("the app answered %d, which the contract does not declare", reply.Status)
	}
	built := map[string]any{}
	if declared.Schema != nil {
		if !isJSON(declared.ContentType) {
			return &outcome{status: reply.Status, body: rawBody(reply.Body)}, nil
		}
		body, err := decodeJSON(reply.Body)
		if err != nil {
			return nil, upstream("the app's answer is not JSON: %v", err)
		}
		page := rev.Paginated && reply.Status == http.StatusOK
		switch {
		case enveloped:
			data, cursor, err := unwrapped(body, page)
			if err != nil {
				return nil, err
			}
			built["body"] = data
			if page {
				built["nextCursor"] = cursor
			}
		case page:
			list, _ := body.(map[string]any)
			built["body"], built["nextCursor"] = list["items"], list["next_cursor"]
		default:
			built["body"] = body
		}
		if err := cursorFits(built["nextCursor"]); err != nil {
			return nil, err
		}
	}
	return rev.outcome(reply.Status, built)
}

// cursorFits checks an app's next cursor: null, or text of at most
// maxCursorLength bytes.
func cursorFits(cursor any) error {
	text, isText := cursor.(string)
	if (!isText && cursor != nil) || len(text) > maxCursorLength {
		return upstream("the app's next cursor is not text of at most %d bytes", maxCursorLength)
	}
	return nil
}

// appError is the declared error an app's failure stands for: the one its
// status declares, or, where several share it, the one its body names.
func (rev *Revision) appError(reply *BackendReply, enveloped bool) error {
	if enveloped {
		return rev.envelopedError(reply)
	}
	var candidates []*ErrorCode
	for _, e := range rev.Errors {
		if e.Status == reply.Status {
			candidates = append(candidates, e)
		}
	}
	if len(candidates) == 1 {
		return declaredError(candidates[0], "")
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(reply.Body, &body) == nil && body.Error.Code != "" {
		for _, e := range candidates {
			if e.Code == body.Error.Code {
				return declaredError(e, "")
			}
		}
	}
	return upstream("the app answered %d, which names no error the contract declares", reply.Status)
}

// unwrapped is the data of an app's enveloped answer and, for a page, its next
// cursor.
func unwrapped(body any, page bool) (data, cursor any, err error) {
	answer, _ := body.(map[string]any)
	meta, isMeta := answer["meta"].(map[string]any)
	data, hasData := answer["data"]
	switch {
	case len(answer) != 2 || !hasData || !isMeta:
		return nil, nil, upstream("the app's answer is not the platform envelope {data, meta}")
	case !page && len(meta) != 0:
		return nil, nil, upstream("the app's answer has meta, which only a page has")
	case !page:
		return data, nil, nil
	}
	if cursor, ok := pageCursor(meta); ok {
		return data, cursor, nil
	}
	return nil, nil, upstream("the app's page meta is not {has_more, next_cursor}, with has_more true just when next_cursor is set")
}

// pageCursor is a page's next cursor, "" for the last page, when meta is a
// page's.
func pageCursor(meta map[string]any) (string, bool) {
	for key := range meta {
		if key != "has_more" && key != "next_cursor" {
			return "", false
		}
	}
	hasMore, isBool := meta["has_more"].(bool)
	cursor, isText := meta["next_cursor"].(string)
	if !isBool || (!isText && meta["next_cursor"] != nil) {
		return "", false
	}
	return cursor, hasMore == (cursor != "")
}

// envelopedError is the declared error an enveloped app's failure names: one
// of its status, by error.code.
func (rev *Revision) envelopedError(reply *BackendReply) error {
	code, ok := failureCode(reply.Body)
	if !ok {
		return upstream("the app's %d is not the platform error envelope {error: {code, message}, meta}", reply.Status)
	}
	for _, e := range rev.Errors {
		if e.Status == reply.Status && e.Code == code {
			return declaredError(e, "")
		}
	}
	return upstream("the app answered %d %s, which the contract does not declare", reply.Status, shown(code))
}

// failureCode is the error.code of a body that is exactly the platform error
// envelope: {"error":{"code":…,"message":…},"meta":{}}, message optional.
func failureCode(body []byte) (string, bool) {
	var failure, detail, meta map[string]json.RawMessage
	if json.Unmarshal(body, &failure) != nil || len(failure) != 2 ||
		json.Unmarshal(failure["error"], &detail) != nil || json.Unmarshal(failure["meta"], &meta) != nil || meta == nil || len(meta) != 0 {
		return "", false
	}
	var code string
	var message *string
	raw, hasMessage := detail["message"]
	keys := 1
	if hasMessage {
		keys = 2
	}
	if json.Unmarshal(detail["code"], &code) != nil || len(detail) != keys || (hasMessage && json.Unmarshal(raw, &message) != nil) {
		return "", false
	}
	return code, true
}

// envelope wraps a FormatAPI response body: data beside the platform's meta.
func envelope(data any, traceID string, page *string) object {
	meta := object{"trace_id": traceID}
	if page != nil {
		meta["has_more"] = *page != ""
		meta["next_cursor"] = nil
		if *page != "" {
			meta["next_cursor"] = *page
		}
	}
	return object{"data": data, "meta": meta}
}

// errorEnvelope is the FormatAPI form of an error.
func errorEnvelope(public *Error, traceID string) object {
	body := object{"type": public.Type(), "code": public.Code, "message": public.Message}
	if len(public.Fields) > 0 {
		body["param"], body["errors"] = public.Fields[0].Param, public.Fields
	}
	if public.DocURL != "" {
		body["doc_url"] = public.DocURL
	}
	return object{"error": body, "meta": object{"trace_id": traceID}}
}

// encodeBody writes a checked request body as its contract's content type
// declares: JSON, a form, or the bytes the caller sent.
func encodeBody(declared *Body, body any) ([]byte, error) {
	switch value := body.(type) {
	case rawBody:
		return value, nil
	case string:
		if !isJSON(declared.ContentType) {
			return []byte(value), nil
		}
	}
	if isJSON(declared.ContentType) {
		return json.Marshal(body)
	}
	form := url.Values{}
	fields, _ := body.(map[string]any)
	for name, value := range fields {
		for _, v := range listOf(value) {
			if s, ok := text(v); ok {
				form.Add(name, s)
			}
		}
	}
	return []byte(form.Encode()), nil
}

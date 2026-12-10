package apidef

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func forwardEnveloped(t *testing.T, id string, in *Request, reply *BackendReply) (*Result, error) {
	t.Helper()
	doc := catalogAPI(t)
	op := doc.Operations[id]
	in.Context.TraceID = "tr_1"
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply { return reply }}
	return Execute(context.Background(), op, op.Latest(), in, backend, nil, Forward(doc.BasePath), Enveloped())
}

func TestAnEnvelopedAnswerIsServedInTheGatewaysEnvelope(t *testing.T) {
	list := &Request{Query: url.Values{"status": {"live"}}}
	get := &Request{Path: map[string]string{"id": "of_1"}}
	for _, c := range []struct {
		id    string
		in    *Request
		reply string
		want  string
	}{
		{"getOffer", get, `{"data": {"id": "of_1", "display_name": "Spring"}, "meta": {}}`,
			`{"data":{"display_name":"Spring","id":"of_1"},"meta":{"trace_id":"tr_1"}}`},
		{"listOffers", list, `{"data": [{"id": "of_1", "display_name": "Spring"}], "meta": {"has_more": true, "next_cursor": "c2"}}`,
			`{"data":[{"display_name":"Spring","id":"of_1"}],"meta":{"has_more":true,"next_cursor":"c2","trace_id":"tr_1"}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": false, "next_cursor": null}}`,
			`{"data":[],"meta":{"has_more":false,"next_cursor":null,"trace_id":"tr_1"}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": false}}`,
			`{"data":[],"meta":{"has_more":false,"next_cursor":null,"trace_id":"tr_1"}}`},
	} {
		res, err := forwardEnveloped(t, c.id, c.in, jsonReply(200, c.reply))
		if err != nil || string(res.Body) != c.want {
			t.Errorf("%s %s: %v %s", c.id, c.reply, err, res.Body)
		}
	}
	res, err := forwardEnveloped(t, "createOffer", &Request{Body: []byte(`{"display_name": "Spring"}`)}, &BackendReply{Status: 204})
	if err != nil || res.Status != 204 || len(res.Body) != 0 {
		t.Errorf("a 204: %v %s", err, res.Body)
	}
}

func TestAnAnswerOutsideTheEnvelopeIsTheAppsFault(t *testing.T) {
	list := &Request{Query: url.Values{"status": {"live"}}}
	get := &Request{Path: map[string]string{"id": "of_1"}}
	for _, c := range []struct {
		id    string
		in    *Request
		reply string
	}{
		{"getOffer", get, `{"id": "of_1", "display_name": "Spring"}`},
		{"getOffer", get, `{"data": {"id": "of_1", "display_name": "Spring"}}`},
		{"getOffer", get, `{"payload": {"id": "of_1", "display_name": "Spring"}, "meta": {}}`},
		{"getOffer", get, `{"data": {"id": "of_1", "display_name": "Spring"}, "meta": null}`},
		{"getOffer", get, `{"data": {"id": "of_1", "display_name": "Spring"}, "meta": {}, "more": 1}`},
		{"getOffer", get, `{"data": {"id": "of_1", "display_name": "Spring"}, "meta": {"trace_id": "x"}}`},
		{"getOffer", get, `{"data": {"data": {"id": "of_1", "display_name": "Spring"}, "meta": {}}, "meta": {}}`},
		{"listOffers", list, `{"items": [], "next_cursor": null}`},
		{"listOffers", list, `{"data": [], "meta": {}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": true}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": false, "next_cursor": "c2"}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": true, "next_cursor": 2}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": false, "next_cursor": 2}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": "yes", "next_cursor": "c2"}}`},
		{"listOffers", list, `{"data": [], "meta": {"has_more": false, "total": 0}}`},
		{"listOffers", list, `{"data": {}, "meta": {"has_more": false}}`},
	} {
		_, err := forwardEnveloped(t, c.id, c.in, jsonReply(200, c.reply))
		if err == nil || PublicError(err).Code != CodeUpstreamError {
			t.Errorf("%s %s: %v", c.id, c.reply, err)
		}
	}
}

func TestAnEnvelopedFailureNamesItsDeclaredError(t *testing.T) {
	for _, c := range []struct {
		reply *BackendReply
		code  string
	}{
		{jsonReply(404, `{"error": {"code": "offer_not_found"}, "meta": {}}`), "offer_not_found"},
		{jsonReply(409, `{"error": {"code": "offer_expired", "message": "row 7 of t_offers"}, "meta": {}}`), "offer_expired"},
		{jsonReply(409, `{"error": {"code": "offer_locked", "message": "locked"}, "meta": {}}`), "offer_locked"},
		{&BackendReply{Status: 404}, CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_expired"}, "meta": {}}`), CodeUpstreamError},
		{jsonReply(409, `{"error": {"code": "offer_gone"}, "meta": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found"}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found"}, "meta": {"trace_id": "x"}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found", "type": "x"}, "meta": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found", "message": 7}, "meta": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found"}, "meta": {}, "data": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"code": "offer_not_found"}`), CodeUpstreamError},
		{jsonReply(404, `{"ERROR": {"code": "offer_not_found"}, "META": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"Code": "offer_not_found"}, "meta": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found"}, "meta": {}} {}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": null}, "meta": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": null, "meta": {}}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found"}, "meta": null}`), CodeUpstreamError},
		{jsonReply(404, `{"error": {"code": "offer_not_found", "message": null}, "meta": {}}`), "offer_not_found"},
	} {
		_, err := forwardEnveloped(t, "getOffer", &Request{Path: map[string]string{"id": "of_1"}}, c.reply)
		public := PublicError(err)
		if err == nil || public.Code != c.code {
			t.Errorf("app %d %s: %s, want %s", c.reply.Status, c.reply.Body, public.Code, c.code)
		}
		if strings.Contains(public.Message, "row 7") || strings.Contains(public.Message, "locked") {
			t.Errorf("the app's message reached the caller: %q", public.Message)
		}
	}
}

func TestAnAppsLargeIntegerKeepsItsDigits(t *testing.T) {
	doc := catalogAPI(t)
	rev := doc.Operations["getOffer"].Latest()
	rev.Models["OfferRecord"].Fields = append(rev.Models["OfferRecord"].Fields, &Field{Name: "units", Schema: Schema{Type: "integer"}})
	backend := &backendFunc{reply: func(*BackendCall) *BackendReply {
		return jsonReply(200, `{"data": {"id": "of_1", "units": 9007199254740993}, "meta": {}}`)
	}}
	in := &Request{Path: map[string]string{"id": "of_1"}, Context: Context{TraceID: "tr_1"}}
	res, err := Execute(context.Background(), doc.Operations["getOffer"], rev, in, backend, nil, Forward(doc.BasePath), Enveloped())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Body), `"units":9007199254740993`) {
		t.Fatalf("the caller received %s", res.Body)
	}
}

func TestAnOverlongNextCursorIsTheAppsFault(t *testing.T) {
	list := &Request{Query: url.Values{"status": {"live"}}}
	pageWithCursor := func(n int) *BackendReply {
		return jsonReply(200, `{"data": [], "meta": {"has_more": true, "next_cursor": "`+strings.Repeat("c", n)+`"}}`)
	}
	if _, err := forwardEnveloped(t, "listOffers", list, pageWithCursor(maxCursorLength)); err != nil {
		t.Fatalf("a cursor of %d bytes: %v", maxCursorLength, err)
	}
	if _, err := forwardEnveloped(t, "listOffers", list, pageWithCursor(maxCursorLength+1)); err == nil || PublicError(err).Code != CodeUpstreamError {
		t.Fatalf("a cursor over %d bytes: %v", maxCursorLength, err)
	}
}

func TestAnUnwrappedPagesCursorIsText(t *testing.T) {
	list := &Request{Query: url.Values{"status": {"live"}}}
	for _, cursor := range []string{strings.Repeat("1", maxCursorLength+1), "true", `"` + strings.Repeat("c", maxCursorLength+1) + `"`} {
		reply := jsonReply(200, `{"items": [], "next_cursor": `+cursor+`}`)
		if _, _, err := forward(t, catalogAPI(t), "listOffers", list, func(*BackendCall) *BackendReply { return reply }); err == nil || PublicError(err).Code != CodeUpstreamError {
			t.Errorf("the cursor %.20s: %v", cursor, err)
		}
	}
	for _, cursor := range []string{"null", `"c2"`} {
		reply := jsonReply(200, `{"items": [], "next_cursor": `+cursor+`}`)
		if _, _, err := forward(t, catalogAPI(t), "listOffers", list, func(*BackendCall) *BackendReply { return reply }); err != nil {
			t.Errorf("the cursor %s: %v", cursor, err)
		}
	}
}

func TestTheCursorCapIsOneKiB(t *testing.T) {
	if maxCursorLength != 1024 {
		t.Fatalf("the cursor cap is %d bytes", maxCursorLength)
	}
}

// Anything after the one JSON value, a stray bracket included, makes a body
// not JSON: an app's answer is the app's fault, and a caller's request is
// refused before it reaches the app.
func TestABodyIsOneJSONValue(t *testing.T) {
	get := &Request{Path: map[string]string{"id": "of_1"}}
	for _, trailing := range []string{"}", "]", ` {}`, ` "x"`, ` 1`} {
		reply := jsonReply(200, `{"data": {"id": "of_1", "display_name": "Spring"}, "meta": {}}`+trailing)
		if _, err := forwardEnveloped(t, "getOffer", get, reply); err == nil || PublicError(err).Code != CodeUpstreamError {
			t.Errorf("an answer followed by %s: %v", trailing, err)
		}
		body := []byte(`{"display_name": "Spring"}` + trailing)
		_, calls, err := forward(t, catalogAPI(t), "createOffer", &Request{Body: body}, func(*BackendCall) *BackendReply { return &BackendReply{Status: 204} })
		if public := PublicError(err); err == nil || public.Status != 400 || public.Code != CodeValidationFailed || len(calls) != 0 {
			t.Errorf("a request followed by %s: %v, %d calls", trailing, err, len(calls))
		}
	}
	res, err := forwardEnveloped(t, "getOffer", get, jsonReply(200, `{"data": {"id": "of_1", "display_name": "Spring"}, "meta": {}}`+" \n\t"))
	if err != nil || res.Status != 200 {
		t.Errorf("an answer followed by white space: %v", err)
	}
}

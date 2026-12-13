package errors

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

// The envelopes below are byte-for-byte what the SDKs put on the wire: the
// header line, item headers with and without `length`, and the event fields
// each SDK fills in.

func isoMillis(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// jsEnvelope is @sentry/browser 8.x: an event item without `length`, then a
// client report. The DSN lands in the header only when a tunnel is set.
func jsEnvelope(eventID, dsn string, at time.Time) string {
	ts := float64(at.Unix()) + 0.25
	header := fmt.Sprintf(`{"event_id":"%s","sent_at":"%s","sdk":{"name":"sentry.javascript.browser","version":"8.40.0"},"trace":{"environment":"production","release":"web@1.4.2","public_key":"ignored","trace_id":"4c79f60c11214eb38604f4ae0781bfb2","sample_rate":"1","sampled":"true"}`,
		eventID, isoMillis(at.Add(time.Second)))
	if dsn != "" {
		header += fmt.Sprintf(`,"dsn":"%s"`, dsn)
	}
	header += "}"
	event := fmt.Sprintf(`{"exception":{"values":[{"type":"TypeError","value":"Cannot read properties of undefined (reading 'total')","stacktrace":{"frames":[{"filename":"https://shop.example/assets/vendor.js","function":"r","in_app":false,"lineno":1,"colno":200},{"filename":"https://shop.example/assets/app.js","function":"Cart.render","in_app":true,"lineno":88,"colno":17}]},"mechanism":{"type":"onerror","handled":false}}]},"level":"error","event_id":"%s","platform":"javascript","request":{"url":"https://shop.example/checkout?step=2","headers":{"Referer":"https://shop.example/cart","User-Agent":"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"}},"timestamp":%.2f,"environment":"production","release":"web@1.4.2","sdk":{"integrations":["InboundFilters","FunctionToString","BrowserApiErrors","Breadcrumbs","GlobalHandlers","LinkedErrors","Dedupe","HttpContext","BrowserSession"],"name":"sentry.javascript.browser","version":"8.40.0","packages":[{"name":"npm:@sentry/browser","version":"8.40.0"}]},"user":{"id":"u-77","email":"ada@example.com","ip_address":"{{auto}}"},"tags":{"page":"checkout","plan":"pro"},"extra":{"cartSize":3},"contexts":{"trace":{"trace_id":"4c79f60c11214eb38604f4ae0781bfb2","span_id":"a3f1bd1c6a4e0b55"}},"breadcrumbs":[{"timestamp":%.2f,"category":"ui.click","message":"button#checkout"},{"timestamp":%.2f,"category":"fetch","data":{"method":"GET","url":"/api/cart","status_code":500},"type":"http","level":"error"}]}`,
		eventID, ts, ts-2, ts-1)
	report := `{"timestamp":` + fmt.Sprintf("%.2f", ts) + `,"discarded_events":[{"reason":"before_send","category":"error","quantity":1}]}`
	return header + "\n" + `{"type":"event"}` + "\n" + event + "\n" +
		`{"type":"client_report"}` + "\n" + report + "\n"
}

func jsExceptions() []any {
	return []any{map[string]any{
		"type":      "TypeError",
		"value":     "Cannot read properties of undefined (reading 'total')",
		"handled":   false,
		"mechanism": "onerror",
		"frames": []any{
			map[string]any{"absPath": nil, "colno": 200, "contextLine": nil, "filename": "https://shop.example/assets/vendor.js", "function": "r", "inApp": false, "lineno": 1, "minified": nil, "module": nil, "postContext": []any{}, "preContext": []any{}},
			map[string]any{"absPath": nil, "colno": 17, "contextLine": nil, "filename": "https://shop.example/assets/app.js", "function": "Cart.render", "inApp": true, "lineno": 88, "minified": nil, "module": nil, "postContext": []any{}, "preContext": []any{}},
		},
	}}
}

func assertJSEvent(t *testing.T, c *harness.Client, eventID string, at time.Time) {
	t.Helper()
	ts := at.Truncate(time.Second).Add(250 * time.Millisecond)
	ev := c.Get("/api/error-events/" + eventID).Expect(200)
	ev.Eq("eventId", eventID).
		Eq("title", "TypeError: Cannot read properties of undefined (reading 'total')").
		Eq("culprit", "Cart.render").
		Eq("level", "error").
		Eq("platform", "javascript").
		Eq("release", "web@1.4.2").
		Eq("environment", "production").
		Eq("timestamp", isoMillis(ts)).
		Eq("logger", nil).
		Eq("message", nil).
		Eq("serverName", nil).
		Eq("transaction", nil).
		Eq("replay", nil).
		Eq("traceSpans", false).
		Eq("exceptions", jsExceptions()).
		Eq("processingErrors", []any{}).
		Eq("breadcrumbs", []any{
			map[string]any{"category": "ui.click", "data": map[string]any{}, "level": nil, "message": "button#checkout", "timestamp": isoMillis(ts.Add(-2 * time.Second)), "type": nil},
			map[string]any{"category": "fetch", "data": map[string]any{"method": "GET", "status_code": 500, "url": "/api/cart"}, "level": "error", "message": nil, "timestamp": isoMillis(ts.Add(-time.Second)), "type": "http"},
		}).
		Eq("contexts", map[string]any{"trace": map[string]any{"trace_id": "4c79f60c11214eb38604f4ae0781bfb2", "span_id": "a3f1bd1c6a4e0b55"}}).
		Eq("tags", []any{map[string]any{"key": "page", "value": "checkout"}, map[string]any{"key": "plan", "value": "pro"}}).
		Eq("extra", map[string]any{"cartSize": 3}).
		Eq("user", map[string]any{"id": "u-77", "email": "ada@example.com"}).
		Eq("request", map[string]any{"url": "https://shop.example/checkout?step=2", "headers": map[string]any{
			"Referer":    "https://shop.example/cart",
			"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
		}}).
		Eq("sdk.name", "sentry.javascript.browser").
		Eq("sdk.version", "8.40.0").
		Eq("raw.event_id", eventID)
}

func assertIssue(t *testing.T, c *harness.Client, app errorApp, want map[string]any) string {
	t.Helper()
	feed := c.Get("/api/error-issues?app_id=" + app.ID).Expect(200)
	if n := feed.Len("issues"); n != 1 {
		t.Fatalf("%d issues", n)
	}
	for k, v := range want {
		feed.Eq("issues.0."+k, v)
	}
	feed.Eq("issues.0.appId", app.ID).Eq("issues.0.appName", app.View.Str("name")).Eq("issues.0.status", "unresolved")
	return feed.Str("issues.0.id")
}

func TestSentryJavaScriptEnvelopeWithQueryKey(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Web Shop")
	at := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	eventID := "0b8a5a8ea2f94ad3a1a5c41c2b7cbe11"
	q := url.Values{"sentry_key": {app.Key}, "sentry_version": {"7"}, "sentry_client": {"sentry.javascript.browser/8.40.0"}}
	r := s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/envelope/?" + q.Encode(),
		Body:   jsEnvelope(eventID, "", at),
		Header: map[string]string{"Content-Type": "text/plain;charset=UTF-8", "Origin": "https://shop.example", "Referer": "https://shop.example/checkout?step=2"},
	}).Expect(200).Eq("", map[string]any{"id": eventID})
	if r.Header.Get("Access-Control-Allow-Origin") != "*" || r.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers %v", r.Header)
	}
	if r.Text() != `{"id":"`+eventID+`"}` {
		t.Fatalf("body %q", r.Text())
	}
	assertJSEvent(t, editor, eventID, at)
	issueID := assertIssue(t, editor, app, map[string]any{
		"title":       "TypeError: Cannot read properties of undefined (reading 'total')",
		"culprit":     "Cart.render",
		"level":       "error",
		"platform":    "javascript",
		"environment": "production",
		"release":     "web@1.4.2",
		"eventCount":  1,
		"userCount":   1,
		"unhandled":   true,
		"shortId":     "WEB-SHOP-1",
		"firstSeen":   isoMillis(at.Add(250 * time.Millisecond)),
		"lastSeen":    isoMillis(at.Add(250 * time.Millisecond)),
	})
	editor.Get("/api/error-issues/"+issueID).Expect(200).
		Eq("firstEventId", eventID).
		Eq("latestEventId", eventID).
		Eq("environments", []string{"production"}).
		Eq("latest.eventId", eventID).
		Eq("latest.exceptions", jsExceptions()).
		Eq("tags", []any{
			map[string]any{"key": "page", "values": []any{map[string]any{"value": "checkout", "count": 1}}},
			map[string]any{"key": "plan", "values": []any{map[string]any{"value": "pro", "count": 1}}},
		})
}

// A tunnel forwards the envelope as is, so the DSN in its header is the only key.
func TestSentryJavaScriptEnvelopeWithDSNHeaderOnly(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Tunnel")
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	eventID := "1c8a5a8ea2f94ad3a1a5c41c2b7cbe12"
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/envelope/",
		Body:   jsEnvelope(eventID, app.DSN, at),
		Header: map[string]string{"Content-Type": "application/x-sentry-envelope"},
	}).Expect(200).Eq("", map[string]any{"id": eventID})
	assertJSEvent(t, editor, eventID, at)

	other := createApp(t, editor, "Elsewhere")
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/envelope/?sentry_key=" + other.Key,
		Body:   jsEnvelope(hexID(), app.DSN, at),
	}).Expect(401).Eq("", map[string]any{"detail": "dsn public key does not match sentry auth"})
}

// pythonEnvelope is sentry-python 2.x: item headers carry `length` and
// `content_type`, timestamps are ISO strings, breadcrumbs sit under `values`.
func pythonEnvelope(t *testing.T, eventID, dsn string, at time.Time) []byte {
	t.Helper()
	stamp := at.UTC().Format("2006-01-02T15:04:05") + ".123456Z"
	crumb := at.Add(-time.Second).UTC().Format("2006-01-02T15:04:05") + ".500000Z"
	event := fmt.Sprintf(`{"level":"error","exception":{"values":[{"mechanism":{"type":"django","handled":false},"module":null,"type":"ZeroDivisionError","value":"division by zero","stacktrace":{"frames":[{"filename":"django/core/handlers/base.py","abs_path":"/usr/local/lib/python3.12/site-packages/django/core/handlers/base.py","function":"_get_response","module":"django.core.handlers.base","lineno":197,"pre_context":["        if response is None:","            wrapped_callback = self.make_view_atomic(callback)"],"context_line":"                response = wrapped_callback(request, *callback_args, **callback_kwargs)","post_context":["            except Exception as e:"],"vars":{"request":"<WSGIRequest: POST '/pay'>"},"in_app":false},{"filename":"shop/views.py","abs_path":"/app/shop/views.py","function":"pay","module":"shop.views","lineno":42,"pre_context":["def pay(request):","    total = 10"],"context_line":"    return total / 0","post_context":[""],"vars":{"total":"10"},"in_app":true}]}}]},"event_id":"%s","timestamp":"%s","contexts":{"trace":{"trace_id":"9f0e2b7d6c5a4b3c8d1e0f2a3b4c5d6e","span_id":"b1c2d3e4f5a6b7c8","parent_span_id":null,"op":"http.server","status":"internal_error","origin":"auto.http.django"},"runtime":{"name":"CPython","version":"3.12.7","build":"3.12.7 (main, Oct  1 2024, 02:05:46) [GCC 12.2.0]"}},"breadcrumbs":{"values":[{"type":"default","category":"query","message":"SELECT 1","level":"info","timestamp":"%s","data":{}}]},"transaction":"/pay","transaction_info":{"source":"route"},"user":{"id":"9","ip_address":"203.0.113.9"},"request":{"url":"https://api.example/pay","query_string":"token=abc123&page=2","method":"POST","cookies":{"sessionid":"s3cr3t"},"env":{"SERVER_NAME":"web-1","SERVER_PORT":"8000","REMOTE_ADDR":"203.0.113.9"},"headers":{"Content-Length":"0","Content-Type":"application/json","Host":"api.example","Cookie":"sessionid=s3cr3t","Authorization":"Bearer abc.def","X-Forwarded-For":"203.0.113.9"}},"extra":{"sys.argv":["manage.py","runserver"]},"modules":{"django":"5.1.3","sentry-sdk":"2.18.0"},"release":"api@2024.11.1","environment":"production","server_name":"web-1","sdk":{"name":"sentry.python.django","version":"2.18.0","packages":[{"name":"pypi:sentry-sdk","version":"2.18.0"}],"integrations":["argv","atexit","dedupe","django","excepthook","logging","modules","stdlib","threading"]},"platform":"python","tags":{"region":"eu"}}`,
		eventID, stamp, crumb)
	header := fmt.Sprintf(`{"event_id":"%s","sent_at":"%s","trace":{"trace_id":"9f0e2b7d6c5a4b3c8d1e0f2a3b4c5d6e","environment":"production","release":"api@2024.11.1","public_key":"ignored"},"dsn":"%s"}`,
		eventID, at.UTC().Format("2006-01-02T15:04:05.000000Z"), dsn)
	item := fmt.Sprintf(`{"type":"event","content_type":"application/json","length":%d}`, len(event))
	return []byte(header + "\n" + item + "\n" + event + "\n")
}

func assertPythonEvent(t *testing.T, c *harness.Client, eventID string, at time.Time) {
	t.Helper()
	c.Get("/api/error-events/"+eventID).Expect(200).
		Eq("eventId", eventID).
		Eq("title", "ZeroDivisionError: division by zero").
		Eq("culprit", "/pay").
		Eq("level", "error").
		Eq("platform", "python").
		Eq("release", "api@2024.11.1").
		Eq("environment", "production").
		Eq("serverName", "web-1").
		Eq("transaction", "/pay").
		Eq("timestamp", isoMillis(at.Truncate(time.Second).Add(123*time.Millisecond))).
		Eq("exceptions", []any{map[string]any{
			"type":      "ZeroDivisionError",
			"value":     "division by zero",
			"handled":   false,
			"mechanism": "django",
			"frames": []any{
				map[string]any{"absPath": "/usr/local/lib/python3.12/site-packages/django/core/handlers/base.py", "colno": nil, "contextLine": "                response = wrapped_callback(request, *callback_args, **callback_kwargs)", "filename": "django/core/handlers/base.py", "function": "_get_response", "inApp": false, "lineno": 197, "minified": nil, "module": "django.core.handlers.base", "postContext": []any{"            except Exception as e:"}, "preContext": []any{"        if response is None:", "            wrapped_callback = self.make_view_atomic(callback)"}},
				map[string]any{"absPath": "/app/shop/views.py", "colno": nil, "contextLine": "    return total / 0", "filename": "shop/views.py", "function": "pay", "inApp": true, "lineno": 42, "minified": nil, "module": "shop.views", "postContext": []any{""}, "preContext": []any{"def pay(request):", "    total = 10"}},
			},
		}}).
		Eq("processingErrors", []any{}).
		Eq("breadcrumbs", []any{map[string]any{"category": "query", "data": map[string]any{}, "level": "info", "message": "SELECT 1", "timestamp": isoMillis(at.Truncate(time.Second).Add(-500 * time.Millisecond)), "type": "default"}}).
		Eq("contexts.runtime", map[string]any{"name": "CPython", "version": "3.12.7", "build": "3.12.7 (main, Oct  1 2024, 02:05:46) [GCC 12.2.0]"}).
		Eq("tags", []any{map[string]any{"key": "region", "value": "eu"}}).
		Eq("extra", map[string]any{"sys.argv": []string{"manage.py", "runserver"}}).
		Eq("user", map[string]any{"id": "9"}).
		Eq("request", map[string]any{
			"url":          "https://api.example/pay",
			"method":       "POST",
			"query_string": "token=[Filtered]&page=2",
			"env":          map[string]any{"SERVER_NAME": "web-1", "SERVER_PORT": "8000"},
			"headers": map[string]any{
				"Authorization":   "[Filtered]",
				"Content-Length":  "0",
				"Content-Type":    "application/json",
				"Cookie":          "[Filtered]",
				"Host":            "api.example",
				"X-Forwarded-For": "[Filtered]",
			},
		}).
		Missing("raw.request.cookies").
		Missing("raw.request.env.REMOTE_ADDR").
		Missing("raw.user.ip_address").
		Eq("raw.request.headers.Cookie", "[Filtered]").
		Eq("sdk.name", "sentry.python.django")
}

func TestSentryPythonGzipEnvelopeWithAuthHeader(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "API")
	at := time.Now().Add(-3 * time.Minute).Truncate(time.Second)
	eventID := "2d8a5a8ea2f94ad3a1a5c41c2b7cbe13"
	r := s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/envelope/",
		Body:   gzipBytes(t, pythonEnvelope(t, eventID, app.DSN, at)),
		Header: map[string]string{
			"Content-Type":     "application/x-sentry-envelope",
			"Content-Encoding": "gzip",
			"User-Agent":       "sentry.python/2.18.0",
			"X-Sentry-Auth":    "Sentry sentry_key=" + app.Key + ", sentry_version=7, sentry_client=sentry.python/2.18.0",
		},
	}).Expect(200)
	if r.Text() != `{"id":"`+eventID+`"}` {
		t.Fatalf("body %q", r.Text())
	}
	assertPythonEvent(t, editor, eventID, at)
	assertIssue(t, editor, app, map[string]any{
		"title":     "ZeroDivisionError: division by zero",
		"culprit":   "/pay",
		"platform":  "python",
		"release":   "api@2024.11.1",
		"unhandled": true,
		"userCount": 1,
		"shortId":   "API-1",
	})
}

// The legacy store endpoint takes one bare event; old SDKs zlib it and send
// `Content-Encoding: deflate`.
func TestSentryLegacyStoreEndpoint(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Legacy")
	at := time.Now().Add(-4 * time.Minute).Truncate(time.Second)
	envelope := pythonEnvelope(t, "3e8a5a8ea2f94ad3a1a5c41c2b7cbe14", app.DSN, at)
	event := bytes.SplitN(envelope, []byte("\n"), 3)[2]
	event = bytes.TrimSuffix(event, []byte("\n"))
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write(event)
	_ = w.Close()
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/store/",
		Body:   z.Bytes(),
		Header: map[string]string{
			"Content-Type":     "application/octet-stream",
			"Content-Encoding": "deflate",
			"X-Sentry-Auth":    "Sentry sentry_version=7, sentry_client=raven-python/6.10.0, sentry_timestamp=1732530000, sentry_key=" + app.Key,
		},
	}).Expect(200).Eq("", map[string]any{"id": "3e8a5a8ea2f94ad3a1a5c41c2b7cbe14"})
	assertPythonEvent(t, editor, "3e8a5a8ea2f94ad3a1a5c41c2b7cbe14", at)

	gz := bytes.ReplaceAll(event, []byte("3e8a5a8ea2f94ad3a1a5c41c2b7cbe14"), []byte("4f8a5a8ea2f94ad3a1a5c41c2b7cbe15"))
	s.Anon().Send(harness.Req{
		Method: "POST",
		Path:   "/api/" + app.ID + "/store?sentry_key=" + app.Key + "&sentry_version=7",
		Body:   gzipBytes(t, gz),
		Header: map[string]string{"Content-Type": "application/json", "Content-Encoding": "gzip"},
	}).Expect(200).Eq("", map[string]any{"id": "4f8a5a8ea2f94ad3a1a5c41c2b7cbe15"})
	editor.Get("/api/error-apps/"+app.ID).Expect(200).Eq("eventCount", 2).Eq("issueCount", 1)
}

// SDKs read `detail` and `X-Sentry-Error` to decide whether to retry.
func TestSentryIngestRefusals(t *testing.T) {
	t.Parallel()
	s := start(t)
	editor := s.Editor()
	app := createApp(t, editor, "Refusals")
	other := createApp(t, editor, "Other")
	body := envelope(mustJSON(t, sample()))
	for _, tc := range []struct {
		path   string
		header map[string]string
		body   []byte
		status int
		detail string
	}{
		{"/api/" + app.ID + "/envelope/", nil, body, 401, "missing sentry public key"},
		{"/api/" + app.ID + "/envelope/?sentry_key=" + other.Key, map[string]string{"X-Sentry-Auth": auth(app.Key)}, body, 401, "sentry public key mismatch"},
		{"/api/" + app.ID + "/envelope/?sentry_key=" + other.Key, nil, body, 401, "invalid sentry public key"},
		{"/api/999999/envelope/?sentry_key=" + app.Key, nil, body, 404, "unknown app"},
		{"/api/" + app.ID + "/store/?sentry_key=" + app.Key, nil, []byte("not json"), 400, "store body is not JSON"},
		{"/api/" + app.ID + "/store/?sentry_key=" + app.Key, map[string]string{"Content-Encoding": "br"}, []byte("{}"), 400, ""},
	} {
		r := s.Anon().Send(harness.Req{Method: "POST", Path: tc.path, Body: tc.body, Header: tc.header}).Expect(tc.status)
		detail := r.Str("detail")
		if tc.detail != "" && detail != tc.detail {
			t.Fatalf("%s: detail %q, want %q", tc.path, detail, tc.detail)
		}
		if r.Header.Get("X-Sentry-Error") != detail || r.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: headers %v", tc.path, r.Header)
		}
	}
	editor.Get("/api/error-apps/"+app.ID).Expect(200).Eq("eventCount", 0)
}

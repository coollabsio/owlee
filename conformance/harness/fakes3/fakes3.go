// Package fakes3 is an in-memory S3 server for conformance tests: path-style
// URLs and only the requests Owlee sends. It checks that requests are signed
// with access key `key`, not the signature itself. Age, Plant, and ListCalls
// let tests reach the stored objects and the list requests directly.
package fakes3

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The bucket every fake serves, and its prefix and credentials.
const (
	Bucket      = "owlee"
	Prefix      = "owlee"
	AccessKeyID = "key"
	Secret      = "secret"
)

type object struct {
	data     []byte
	modified time.Time
}

// Fake holds the objects of a running server by full key (with the prefix).
type Fake struct {
	Endpoint string

	mu        sync.Mutex
	objects   map[string]object
	fail      bool
	pageSize  int
	listCalls []url.Values
	lastPages map[string]int
}

// Start serves a fake on a free local port until the test ends.
func Start(t testing.TB) *Fake {
	t.Helper()
	fake := &Fake{objects: map[string]object{}, pageSize: 1000, lastPages: map[string]int{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	fake.Endpoint = server.URL
	return fake
}

// Body is the JSON of PUT /api/admin/storage/bucket for this fake.
// Env is the fake as OWLEE_S3_* variables.
func (f *Fake) Env() map[string]string {
	return map[string]string{
		"OWLEE_S3_ENDPOINT":          f.Endpoint,
		"OWLEE_S3_BUCKET":            Bucket,
		"OWLEE_S3_PREFIX":            Prefix,
		"OWLEE_S3_ACCESS_KEY_ID":     AccessKeyID,
		"OWLEE_S3_SECRET_ACCESS_KEY": Secret,
		"OWLEE_S3_PATH_STYLE":        "true",
	}
}

func (f *Fake) Body(secret string) map[string]any {
	return map[string]any{
		"endpoint":          f.Endpoint,
		"region":            "",
		"bucket":            Bucket,
		"prefix":            Prefix,
		"access_key_id":     AccessKeyID,
		"secret_access_key": secret,
		"path_style":        true,
	}
}

func (f *Fake) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Get is the object under its full key, nil when there is none.
func (f *Fake) Get(fullKey string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if found, ok := f.objects[fullKey]; ok {
		return found.data
	}
	return nil
}

// Plant stores an object under its full key, as another writer would.
func (f *Fake) Plant(fullKey string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[fullKey] = object{data, time.Now().UTC()}
}

func (f *Fake) Remove(fullKey string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, fullKey)
}

// Age moves the LastModified of every stored object back by d, so the daily
// sweep, which keeps objects younger than a day, sees them as old.
func (f *Fake) Age(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, found := range f.objects {
		found.modified = found.modified.Add(-d)
		f.objects[key] = found
	}
}

// Fail makes every request answer 500 InternalError while on.
func (f *Fake) Fail(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = on
}

// PageSize is the most keys one list page returns, below the max-keys the client asks for.
func (f *Fake) PageSize(keys int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageSize = keys
}

// ListCalls are the queries of every ListObjectsV2 request so far.
func (f *Fake) ListCalls() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.listCalls...)
}

// LastPages is how many list requests of prefix got a page that is not
// truncated: a client that pages to the end has listed everything when this
// goes up.
func (f *Fake) LastPages(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastPages[prefix]
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		refuse(w, http.StatusInternalServerError, "InternalError")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="+AccessKeyID+"/") {
		refuse(w, http.StatusForbidden, "AccessDenied")
		return
	}
	key := ""
	if _, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/"); ok {
		key = rest
	}
	query := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && query.Get("list-type") == "2":
		f.listCalls = append(f.listCalls, query)
		f.list(w, query)
	case r.Method == http.MethodPut:
		f.objects[key] = object{body, time.Now().UTC()}
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		found, ok := f.objects[key]
		if !ok {
			refuse(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Last-Modified", found.modified.Format(http.TimeFormat))
		w.Header().Set("Content-Length", strconv.Itoa(len(found.data)))
		_, _ = w.Write(found.data)
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// list is ListObjectsV2. The continuation token is the last key of the previous page.
func (f *Fake) list(w http.ResponseWriter, query url.Values) {
	maxKeys, err := strconv.Atoi(query.Get("max-keys"))
	if err != nil {
		maxKeys = 1000
	}
	maxKeys = min(maxKeys, f.pageSize)
	prefix, after := query.Get("prefix"), query.Get("continuation-token")
	var matching []string
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) && (after == "" || key > after) {
			matching = append(matching, key)
		}
	}
	sort.Strings(matching)
	page := matching[:min(maxKeys, len(matching))]
	var out strings.Builder
	if len(page) > 0 && len(page) < len(matching) {
		fmt.Fprintf(&out, "<IsTruncated>true</IsTruncated><NextContinuationToken>%s</NextContinuationToken>", escape(page[len(page)-1]))
	} else {
		out.WriteString("<IsTruncated>false</IsTruncated>")
		f.lastPages[prefix]++
	}
	for _, key := range page {
		found := f.objects[key]
		fmt.Fprintf(&out, "<Contents><Key>%s</Key><LastModified>%s</LastModified><Size>%d</Size></Contents>",
			escape(key), found.modified.Format("2006-01-02T15:04:05.000Z"), len(found.data))
	}
	fmt.Fprintf(w, "<ListBucketResult>%s</ListBucketResult>", out.String())
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code><Message>fake S3</Message></Error>", code)
}

func escape(value string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(value)
}

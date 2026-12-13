package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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

func testConfig() Config {
	return Config{
		Endpoint:        "http://127.0.0.1:9000",
		Bucket:          "owlee",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		PathStyle:       true,
	}
}

// The "GET Object" example of AWS's "Signature Calculations for the Authorization Header" page.
func TestSignsTheAWSDocumentationExample(t *testing.T) {
	headers := [][2]string{{"host", "examplebucket.s3.amazonaws.com"}, {"range", "bytes=0-9"}}
	got := sign(signingKey{"AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1"},
		"GET", "/test.txt", "", &headers,
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, " +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestSummariesKeepOnlyTheStatusAndAPlainCode(t *testing.T) {
	refused := &S3Error{kind: errStatus, status: 403, code: "AccessDenied", detail: "secret detail from the server"}
	if got := refused.Summary(); got != "the S3 request was refused (403 AccessDenied)" {
		t.Fatal(got)
	}
	odd := &S3Error{kind: errStatus, status: 500, code: "<script>"}
	if got := odd.Summary(); got != "the S3 request was refused (500)" {
		t.Fatal(got)
	}
}

func TestBuildsPathStyleAndVirtualHostURLsUnderThePrefix(t *testing.T) {
	for _, prefix := range []string{"owlee", "owlee/", "/owlee/"} {
		config := testConfig()
		config.Prefix = prefix
		client, err := NewClient(config)
		if err != nil {
			t.Fatal(err)
		}
		target := client.target("blobs/a b")
		if target.url != "http://127.0.0.1:9000/owlee/owlee/blobs/a%20b" || target.host != "127.0.0.1:9000" {
			t.Fatalf("%q: %+v", prefix, target)
		}
	}
	root, _ := NewClient(testConfig())
	if got := root.target("a").url; got != "http://127.0.0.1:9000/owlee/a" {
		t.Fatal(got)
	}
	config := testConfig()
	config.Endpoint = "https://s3.eu-central-1.amazonaws.com/"
	config.PathStyle = false
	client, err := NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	if got := client.target("").url; got != "https://owlee.s3.eu-central-1.amazonaws.com/" {
		t.Fatal(got)
	}
}

func TestAnEmptyRegionSignsForUsEast1AndTheConfigStaysAsGiven(t *testing.T) {
	client, err := NewClient(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if client.region != "us-east-1" || client.Config() != testConfig() {
		t.Fatalf("%s %v", client.region, client.Config())
	}
}

func TestRejectsInvalidEndpointsAndBuckets(t *testing.T) {
	isConfig := func(err error) bool {
		var s3Error *S3Error
		return errors.As(err, &s3Error) && s3Error.kind == errConfig
	}
	for _, endpoint := range []string{
		"https://s3.example.com/bucket", "ftp://s3.example.com", "s3.example.com",
		"https://s3.example.com?x=1", "https://user@s3.example.com",
	} {
		config := testConfig()
		config.Endpoint = endpoint
		if _, err := NewClient(config); !isConfig(err) {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	for _, bucket := range []string{"", "Owlee", "owlee files", "owlee_files"} {
		config := testConfig()
		config.Bucket = bucket
		if _, err := NewClient(config); !isConfig(err) {
			t.Errorf("%q: %v", bucket, err)
		}
	}
	for _, endpoint := range []string{"http://minio:9000", "https://s3.example.com/", "http://10.0.0.5"} {
		config := testConfig()
		config.Endpoint = endpoint
		if _, err := NewClient(config); err != nil {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
}

func TestPrintingHidesTheSecret(t *testing.T) {
	for _, text := range []string{fmt.Sprint(testConfig()), fmt.Sprintf("%+v", testConfig()), fmt.Sprintf("%#v", testConfig())} {
		if strings.Contains(text, "secret") {
			t.Fatal(text)
		}
	}
}

func TestReadsListResultsAndUnescapesKeys(t *testing.T) {
	xml := "<ListBucketResult><IsTruncated>false</IsTruncated>" +
		"<Contents><Key>a&amp;b</Key><LastModified>2026-10-08T12:00:00.000Z</LastModified></Contents>" +
		"<Contents><Key>c</Key></Contents></ListBucketResult>"
	contents := xmlElements(xml, "Contents")
	if len(contents) != 2 {
		t.Fatal(contents)
	}
	if key, _ := xmlValue(contents[0], "Key"); key != "a&b" {
		t.Fatal(key)
	}
	if truncated, _ := xmlValue(xml, "IsTruncated"); truncated != "false" {
		t.Fatal(truncated)
	}
}

func TestKeysRoundTripAndForeignKeysAreIgnored(t *testing.T) {
	for _, blob := range []Blob{Segment("a1", "r1", 3), Map("b1", "d1"), Minified("b1", "d1")} {
		if parsed, ok := ParseBlob(blob.Key()); !ok || parsed != blob {
			t.Errorf("%s: %+v %v", blob.Key(), parsed, ok)
		}
	}
	for _, key := range []string{".owlee-probe/x", "replays/a1/r1/x", "replays/a1//1", "sourcemaps/b1/d1/other", "backups/db"} {
		if _, ok := ParseBlob(key); ok {
			t.Errorf("%s parsed", key)
		}
	}
}

// fakeS3 is an in-memory S3 server with path-style URLs and only the requests
// Owlee sends. It checks that requests are signed with access key `key`, not
// the signature itself.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte
	fail     bool
	pageSize int
	// Set, every request is a 404 with this body, as from a missing bucket or a proxy.
	notFound string
	// Set, each PUT calls it before it is stored, outside the lock.
	beforePut func()
	// Set, each DELETE calls it before the object is deleted, outside the lock.
	beforeDelete func()
}

func startFake(t *testing.T) (Config, *fakeS3) {
	fake := &fakeS3{objects: map[string][]byte{}, pageSize: 1000}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return Config{
		Endpoint: server.URL, Region: "us-east-1", Bucket: "owlee", Prefix: "owlee",
		AccessKeyID: "key", SecretAccessKey: "secret", PathStyle: true,
	}, fake
}

func (f *fakeS3) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Method == http.MethodPut && f.beforePut != nil {
		f.beforePut()
	}
	if r.Method == http.MethodDelete && f.beforeDelete != nil {
		f.beforeDelete()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.notFound != "" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, f.notFound)
		return
	}
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, "<Error><Code>%s</Code><Message>fake S3</Message></Error>", code)
	}
	if f.fail {
		refuse(500, "InternalError")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=key/") {
		refuse(403, "AccessDenied")
		return
	}
	key := ""
	if _, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/"); ok {
		key = rest
	}
	query := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && query.Get("list-type") == "2":
		f.list(w, query)
	case r.Method == http.MethodPut:
		f.objects[key] = body
	case r.Method == http.MethodGet:
		data, ok := f.objects[key]
		if !ok {
			refuse(404, "NoSuchKey")
			return
		}
		_, _ = w.Write(data)
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// list is ListObjectsV2. The continuation token is the last key of the previous page.
func (f *fakeS3) list(w http.ResponseWriter, query url.Values) {
	maxKeys, err := strconv.Atoi(query.Get("max-keys"))
	if err != nil {
		maxKeys = 1000
	}
	maxKeys = min(maxKeys, f.pageSize)
	after := query.Get("continuation-token")
	var matching []string
	for key := range f.objects {
		if strings.HasPrefix(key, query.Get("prefix")) && (after == "" || key > after) {
			matching = append(matching, key)
		}
	}
	sort.Strings(matching)
	var out strings.Builder
	page := matching[:min(maxKeys, len(matching))]
	if len(page) < len(matching) {
		fmt.Fprintf(&out, "<IsTruncated>true</IsTruncated><NextContinuationToken>%s</NextContinuationToken>", page[len(page)-1])
	} else {
		out.WriteString("<IsTruncated>false</IsTruncated>")
	}
	for _, key := range page {
		fmt.Fprintf(&out, "<Contents><Key>%s</Key><LastModified>%s</LastModified></Contents>",
			strings.ReplaceAll(key, "&", "&amp;"), time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	fmt.Fprintf(w, "<ListBucketResult>%s</ListBucketResult>", out.String())
}

func fakeClient(t *testing.T) (*Client, *fakeS3) {
	config, fake := startFake(t)
	client, err := NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	return client, fake
}

func TestS3PutAndGetRoundTripUnderThePrefix(t *testing.T) {
	client, fake := fakeClient(t)
	ctx := context.Background()
	if err := client.Put(ctx, "replays/a b&c.bin", []byte("segment")); err != nil {
		t.Fatal(err)
	}
	if keys := fake.keys(); len(keys) != 1 || keys[0] != "owlee/replays/a b&c.bin" {
		t.Fatal(keys)
	}
	got, err := client.Get(ctx, "replays/a b&c.bin", 1024)
	if err != nil || string(got) != "segment" {
		t.Fatal(string(got), err)
	}
}

func TestS3GetOfAMissingKeyIsNil(t *testing.T) {
	client, _ := fakeClient(t)
	if got, err := client.Get(context.Background(), "missing", 1024); got != nil || err != nil {
		t.Fatal(got, err)
	}
}

func TestS3GetOverMaxBytesFails(t *testing.T) {
	client, _ := fakeClient(t)
	ctx := context.Background()
	if err := client.Put(ctx, "large", make([]byte, 1025)); err != nil {
		t.Fatal(err)
	}
	var s3Error *S3Error
	if _, err := client.Get(ctx, "large", 1024); !errors.As(err, &s3Error) || s3Error.kind != errTooLarge || s3Error.limit != 1024 {
		t.Fatal(err)
	}
	if got, err := client.Get(ctx, "large", 1025); err != nil || len(got) != 1025 {
		t.Fatal(len(got), err)
	}
}

func TestS3DeleteRemovesTheObjectAndIgnoresAMissingOne(t *testing.T) {
	client, fake := fakeClient(t)
	ctx := context.Background()
	if err := client.Put(ctx, "a", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := client.Delete(ctx, "a"); err != nil || len(fake.keys()) != 0 {
		t.Fatal(err, fake.keys())
	}
	if err := client.Delete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
}

func TestS3ListPagesThroughEveryObjectWithoutThePrefix(t *testing.T) {
	client, fake := fakeClient(t)
	ctx := context.Background()
	fake.set(func() { fake.pageSize = 2 })
	for _, name := range []string{"maps/1", "maps/2", "maps/3", "maps/4", "maps/5", "replays/1"} {
		if err := client.Put(ctx, name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	var keys []string
	pages, after := 0, ""
	for {
		page, err := client.List(ctx, "maps/", after)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, object := range page.Objects {
			keys = append(keys, object.Key)
		}
		if after = page.Next; after == "" {
			break
		}
	}
	if strings.Join(keys, ",") != "maps/1,maps/2,maps/3,maps/4,maps/5" || pages != 3 {
		t.Fatal(keys, pages)
	}
	if page, err := client.List(ctx, "", ""); err != nil || len(page.Objects) != 2 {
		t.Fatal(page, err)
	}
}

func TestS3ListReturnsAtMost1000KeysPerPage(t *testing.T) {
	client, _ := fakeClient(t)
	ctx := context.Background()
	for index := range 1001 {
		if err := client.Put(ctx, fmt.Sprintf("k/%04d", index), nil); err != nil {
			t.Fatal(err)
		}
	}
	first, err := client.List(ctx, "k/", "")
	if err != nil || len(first.Objects) != 1000 {
		t.Fatal(len(first.Objects), err)
	}
	second, err := client.List(ctx, "k/", first.Next)
	if err != nil || len(second.Objects) != 1 || second.Objects[0].Key != "k/1000" || second.Next != "" {
		t.Fatal(second, err)
	}
}

func TestS3ProbeSucceedsAndLeavesNothingBehind(t *testing.T) {
	client, fake := fakeClient(t)
	if err := client.Probe(context.Background()); err != nil || len(fake.keys()) != 0 {
		t.Fatal(err, fake.keys())
	}
}

func TestS3ProbeFailuresHaveAReadableSummary(t *testing.T) {
	config, fake := startFake(t)
	ctx := context.Background()
	summary := func(config Config) string {
		client, err := NewClient(config)
		if err != nil {
			t.Fatal(err)
		}
		return Summary(client.Probe(ctx))
	}
	fake.set(func() { fake.fail = true })
	if got := summary(config); got != "the S3 request was refused (500 InternalError)" {
		t.Fatal(got)
	}
	fake.set(func() { fake.fail = false })
	other := config
	other.AccessKeyID = "other"
	if got := summary(other); got != "the S3 request was refused (403 AccessDenied)" {
		t.Fatal(got)
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	config.Endpoint = "http://" + closed.Addr().String()
	closed.Close()
	if got := summary(config); got != "the connection to the storage endpoint failed" {
		t.Fatal(got)
	}
}

package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// A small client for S3-compatible object storage (AWS S3, Cloudflare R2,
// MinIO, ...). Requests are signed with AWS Signature V4 by hand, so no AWS
// SDK is needed. The root user sets the bucket, so private endpoints such as
// MinIO are allowed.

// unsignedPayload is the payload hash for requests whose body is not hashed.
const unsignedPayload = "UNSIGNED-PAYLOAD"

const (
	pageSize = "1000"
	// The most of an error or probe response that is read.
	smallBodyBytes = 64 * 1024
	// The most of one list page (1000 keys of up to 1 KiB each, with their XML).
	listBodyBytes = 8 * 1024 * 1024
	// The whole of a probe or list request.
	smallRequestTimeout = 60 * time.Second
	// A DELETE.
	quickRequestTimeout = 15 * time.Second
)

// Config is a bucket and the key prefix under which Owlee stores its objects.
type Config struct {
	// `https://s3.eu-central-1.amazonaws.com`, `http://minio:9000`.
	Endpoint string
	// Empty means `us-east-1`.
	Region string
	Bucket string
	// Leading and trailing `/` are ignored. Empty for the bucket root.
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	// `endpoint/bucket/key` URLs instead of `bucket.endpoint/key`.
	PathStyle bool
}

// String leaves out the secret.
func (c Config) String() string {
	return fmt.Sprintf("S3Config { endpoint: %q, region: %q, bucket: %q, prefix: %q, access_key_id: %q, path_style: %t, .. }",
		c.Endpoint, c.Region, c.Bucket, c.Prefix, c.AccessKeyID, c.PathStyle)
}

func (c Config) GoString() string { return c.String() }

func (c Config) LogValue() slog.Value { return slog.StringValue(c.String()) }

type errorKind int

const (
	errConfig errorKind = iota
	errRequest
	errStatus
	errTooLarge
	errResponse
)

// S3Error is a failed S3 call. Error has the detail for the log; Summary is
// the short cause an API response may show.
type S3Error struct {
	kind   errorKind
	detail string
	cause  error
	status int
	code   string
	limit  int64
}

func (e *S3Error) Unwrap() error { return e.cause }

func (e *S3Error) Error() string {
	switch e.kind {
	case errConfig:
		return "invalid object storage settings: " + e.detail
	case errRequest:
		return "object storage request failed: " + e.cause.Error()
	case errStatus:
		return fmt.Sprintf("object storage answered %d: %s %s", e.status, e.code, e.detail)
	case errTooLarge:
		return fmt.Sprintf("object %s is larger than %d bytes", e.detail, e.limit)
	default:
		return "object storage returned an invalid response: " + e.detail
	}
}

// Summary has no endpoint or server text beyond the S3 error code.
func (e *S3Error) Summary() string {
	switch e.kind {
	case errConfig:
		return e.detail
	case errRequest:
		var netError net.Error
		if errors.Is(e.cause, context.DeadlineExceeded) || (errors.As(e.cause, &netError) && netError.Timeout()) {
			return "the storage endpoint did not answer in time"
		}
		var opError *net.OpError
		if errors.As(e.cause, &opError) && opError.Op == "dial" {
			return "the connection to the storage endpoint failed"
		}
		return "the request to the storage endpoint failed"
	case errStatus:
		code := ""
		if plainCode(e.code) {
			code = " " + e.code
		}
		return fmt.Sprintf("the S3 request was refused (%d%s)", e.status, code)
	case errTooLarge:
		return "the stored object is larger than expected"
	default:
		return "object storage returned an invalid response"
	}
}

func plainCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	for _, c := range []byte(code) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9') {
			return false
		}
	}
	return true
}

func configError(detail string) *S3Error { return &S3Error{kind: errConfig, detail: detail} }
func requestError(cause error) *S3Error  { return &S3Error{kind: errRequest, cause: cause} }
func responseError(detail string) *S3Error {
	return &S3Error{kind: errResponse, detail: detail}
}

// Summary is the short cause of err for an API response or the storage page.
func Summary(err error) string {
	var s3Error *S3Error
	if errors.As(err, &s3Error) {
		return s3Error.Summary()
	}
	return "a database error stopped the move"
}

// Object is one listed object. Key is relative to the configured prefix.
type Object struct {
	Key          string
	LastModified time.Time
}

// Page is one page of List. Next is the token of the following page, empty on the last one.
type Page struct {
	Objects []Object
	Next    string
}

type Client struct {
	// As given to NewClient, so callers can compare it with the current settings.
	config Config
	region string
	// The prefix without leading or trailing `/`.
	prefix    string
	scheme    string
	authority string
	http      *http.Client
}

func NewClient(config Config) (*Client, error) {
	endpoint, err := url.Parse(strings.TrimSpace(config.Endpoint))
	if err != nil || endpoint.Opaque != "" || (endpoint.Scheme != "" && endpoint.Host == "") {
		return nil, configError("endpoint must be a URL")
	}
	if endpoint.Scheme == "" {
		return nil, configError("endpoint must be a URL")
	}
	if (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.RawQuery != "" || endpoint.ForceQuery ||
		(endpoint.Path != "" && endpoint.Path != "/") || endpoint.User != nil {
		return nil, configError("endpoint must be an http(s) URL without a path")
	}
	host := endpoint.Hostname()
	if host == "" {
		return nil, configError("endpoint has no host")
	}
	authority := strings.ToLower(host)
	if strings.Contains(authority, ":") {
		authority = "[" + authority + "]"
	}
	if port := endpoint.Port(); port != "" && port != defaultPort(endpoint.Scheme) {
		authority += ":" + port
	}
	if !validBucket(config.Bucket) {
		return nil, configError("bucket must use lowercase letters, digits, '-' and '.'")
	}
	region := strings.TrimSpace(config.Region)
	if region == "" {
		region = "us-east-1"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	transport.ResponseHeaderTimeout = 120 * time.Second
	transport.DisableCompression = true
	return &Client{
		config:    config,
		region:    region,
		prefix:    strings.Trim(config.Prefix, "/"),
		scheme:    endpoint.Scheme,
		authority: authority,
		http: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// defaultPort is the port of scheme, which the authority leaves out.
func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func validBucket(bucket string) bool {
	if bucket == "" {
		return false
	}
	for _, c := range []byte(bucket) {
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func (c *Client) Config() Config { return c.config }

// Probe writes, reads back, and deletes a small object: it proves the
// endpoint, the credentials, and the permissions work.
func (c *Client) Probe(ctx context.Context) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	key := ".owlee-probe/" + id.String()
	body := []byte("owlee storage check")
	if err := c.Put(ctx, key, body); err != nil {
		return err
	}
	read, err := c.Get(ctx, key, smallBodyBytes)
	if err != nil {
		return err
	}
	if err := c.Delete(ctx, key); err != nil {
		return err
	}
	if read == nil || !bytes.Equal(read, body) {
		return responseError("the test object read back differently")
	}
	return nil
}

func (c *Client) Put(ctx context.Context, key string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout(int64(len(body))))
	defer cancel()
	response, err := c.send(ctx, http.MethodPut, key, nil, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return expectSuccess(response)
}

// Get is nil without an error when the object does not exist (404
// NoSuchKey). An object larger than maxBytes is an error.
func (c *Client) Get(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout(maxBytes))
	defer cancel()
	response, err := c.send(ctx, http.MethodGet, key, nil, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if missing, err := expectObject(response); missing || err != nil {
		return nil, err
	}
	body, fits, err := readCapped(response, maxBytes)
	if err != nil {
		return nil, err
	}
	if !fits {
		return nil, &S3Error{kind: errTooLarge, detail: key, limit: maxBytes}
	}
	return body, nil
}

// Delete deletes the object. A missing object (404 NoSuchKey) is not an error.
func (c *Client) Delete(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, quickRequestTimeout)
	defer cancel()
	response, err := c.send(ctx, http.MethodDelete, key, nil, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, err = expectObject(response)
	return err
}

// List is up to 1000 objects whose key starts with prefix, in key order.
// after is the Next of the previous page.
func (c *Client) List(ctx context.Context, prefix, after string) (Page, error) {
	ctx, cancel := context.WithTimeout(ctx, smallRequestTimeout)
	defer cancel()
	strip := c.fullKey("")
	query := [][2]string{{"list-type", "2"}, {"max-keys", pageSize}, {"prefix", c.fullKey(prefix)}}
	if after != "" {
		query = append(query, [2]string{"continuation-token", after})
	}
	response, err := c.send(ctx, http.MethodGet, "", query, nil)
	if err != nil {
		return Page{}, err
	}
	defer response.Body.Close()
	if err := expectSuccess(response); err != nil {
		return Page{}, err
	}
	raw, fits, err := readCapped(response, listBodyBytes)
	if err != nil {
		return Page{}, err
	}
	if !fits {
		return Page{}, responseError(fmt.Sprintf("response is larger than %d bytes", listBodyBytes))
	}
	body := string(raw)
	var page Page
	for _, contents := range xmlElements(body, "Contents") {
		key, ok := xmlValue(contents, "Key")
		if !ok {
			return Page{}, responseError("listed object without a key")
		}
		text, _ := xmlValue(contents, "LastModified")
		modified, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return Page{}, responseError("invalid LastModified for " + key)
		}
		page.Objects = append(page.Objects, Object{Key: strings.TrimPrefix(key, strip), LastModified: modified.UTC()})
	}
	if truncated, _ := xmlValue(body, "IsTruncated"); truncated == "true" {
		next, ok := xmlValue(body, "NextContinuationToken")
		if !ok {
			return Page{}, responseError("truncated list without a continuation token")
		}
		page.Next = next
	}
	return page, nil
}

func (c *Client) fullKey(key string) string {
	if c.prefix == "" {
		return key
	}
	return c.prefix + "/" + key
}

type target struct{ url, host, path string }

// target is the URL of key. An empty key addresses the bucket itself.
func (c *Client) target(key string) target {
	object := ""
	if key != "" {
		object = uriEncode(c.fullKey(key), true)
	}
	bucket := c.config.Bucket
	var host, path string
	if c.config.PathStyle {
		host, path = c.authority, "/"+bucket
		if object != "" {
			path += "/" + object
		}
	} else {
		host, path = bucket+"."+c.authority, "/"+object
	}
	return target{url: c.scheme + "://" + host + path, host: host, path: path}
}

func (c *Client) send(ctx context.Context, method, key string, query [][2]string, body []byte) (*http.Response, error) {
	target := c.target(key)
	pairs := make([]string, 0, len(query))
	encoded := make([][2]string, 0, len(query))
	for _, pair := range query {
		encoded = append(encoded, [2]string{uriEncode(pair[0], false), uriEncode(pair[1], false)})
	}
	sort.Slice(encoded, func(i, j int) bool {
		if encoded[i][0] != encoded[j][0] {
			return encoded[i][0] < encoded[j][0]
		}
		return encoded[i][1] < encoded[j][1]
	})
	for _, pair := range encoded {
		pairs = append(pairs, pair[0]+"="+pair[1])
	}
	rawQuery := strings.Join(pairs, "&")
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	if !c.config.PathStyle && !whatwgHost(target.host) {
		return nil, requestError(errors.New("builder error: invalid virtual-host URL " + target.url))
	}
	request, err := http.NewRequestWithContext(ctx, method, target.url, reader)
	if err != nil {
		return nil, requestError(err)
	}
	request.URL.RawQuery = rawQuery
	request.Host = target.host
	headers := [][2]string{{"host", target.host}}
	authorization := sign(signingKey{c.config.AccessKeyID, c.config.SecretAccessKey, c.region},
		method, target.path, rawQuery, &headers, unsignedPayload, time.Now().UTC())
	for _, header := range headers {
		if header[0] != "host" {
			request.Header.Set(header[0], header[1])
		}
	}
	request.Header.Set("Authorization", authorization)
	if method == http.MethodPut {
		request.ContentLength = int64(len(body))
		request.Header.Set("Content-Type", "application/octet-stream")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, requestError(err)
	}
	return response, nil
}

// whatwgHost reports whether a URL parser following the WHATWG URL standard
// accepts the bucket.endpoint host. It refuses an IP endpoint: `bucket.[::1]`
// has a forbidden character, and `bucket.127.0.0.1` ends in a number but is
// no IPv4 address. A virtual-host request then fails before connecting,
// with "the request to the storage endpoint failed".
func whatwgHost(authority string) bool {
	host := authority
	if h, _, err := net.SplitHostPort(authority); err == nil {
		host = h
	} else if strings.ContainsAny(authority, "[]") {
		return false
	}
	if strings.ContainsAny(host, "[]:") {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) > 1 && labels[len(labels)-1] == "" {
		labels = labels[:len(labels)-1]
	}
	last := labels[len(labels)-1]
	if strings.HasPrefix(last, "0x") || strings.HasPrefix(last, "0X") {
		return strings.Trim(last[2:], "0123456789abcdefABCDEF") != ""
	}
	return last == "" || strings.Trim(last, "0123456789") != ""
}

// transferTimeout is 60 s plus 1 s per MiB.
func transferTimeout(bytes int64) time.Duration {
	return time.Duration(60+(bytes+1024*1024-1)/(1024*1024)) * time.Second
}

func expectSuccess(response *http.Response) error {
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	// The start of the body is enough for its code and message.
	body, _, _ := readCapped(response, smallBodyBytes)
	text := strings.ToValidUTF8(string(body), "�")
	code, _ := xmlValue(text, "Code")
	message, _ := xmlValue(text, "Message")
	return &S3Error{kind: errStatus, status: response.StatusCode, code: code, detail: message}
}

// expectObject is missing true for a 404 NoSuchKey. Any other 404, such as
// NoSuchBucket or a proxy's page, is an error: the object may still exist.
func expectObject(response *http.Response) (missing bool, err error) {
	err = expectSuccess(response)
	var s3Error *S3Error
	if errors.As(err, &s3Error) && s3Error.status == http.StatusNotFound && s3Error.code == "NoSuchKey" {
		return true, nil
	}
	return false, err
}

// readCapped is the body, or fits false when it is longer than limit.
func readCapped(response *http.Response, limit int64) (body []byte, fits bool, err error) {
	if response.ContentLength > limit {
		return nil, false, nil
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, false, requestError(err)
	}
	if int64(len(body)) > limit {
		return nil, false, nil
	}
	return body, true, nil
}

type signingKey struct{ accessKeyID, secretAccessKey, region string }

// sign is AWS Signature V4 for S3. It adds `x-amz-date` and
// `x-amz-content-sha256` to headers (which must hold `host` as the request
// sends it), lower-cases and sorts them, and returns the Authorization value.
// path is URI-encoded; query is encoded and sorted, empty for none.
func sign(key signingKey, method, path, query string, headers *[][2]string, payloadHash string, now time.Time) string {
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	*headers = append(*headers, [2]string{"x-amz-date", amzDate}, [2]string{"x-amz-content-sha256", payloadHash})
	for i := range *headers {
		(*headers)[i][0] = strings.ToLower((*headers)[i][0])
	}
	sort.Slice(*headers, func(i, j int) bool {
		a, b := (*headers)[i], (*headers)[j]
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		return a[1] < b[1]
	})
	var canonicalHeaders strings.Builder
	names := make([]string, 0, len(*headers))
	for _, header := range *headers {
		canonicalHeaders.WriteString(header[0] + ":" + strings.TrimSpace(header[1]) + "\n")
		names = append(names, header[0])
	}
	signedHeaders := strings.Join(names, ";")
	canonicalRequest := method + "\n" + path + "\n" + query + "\n" + canonicalHeaders.String() + "\n" + signedHeaders + "\n" + payloadHash
	scope := date + "/" + key.region + "/s3/aws4_request"
	requestHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(requestHash[:])
	signingKey := hmacSHA256([]byte("AWS4"+key.secretAccessKey), date)
	for _, part := range []string{key.region, "s3", "aws4_request"} {
		signingKey = hmacSHA256(signingKey, part)
	}
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))
	return "AWS4-HMAC-SHA256 Credential=" + key.accessKeyID + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

// uriEncode is S3's URI encoding: every byte except `A-Z a-z 0-9 - _ . ~`
// (and `/` in paths) as `%XX`.
func uriEncode(value string, keepSlash bool) string {
	var encoded strings.Builder
	for _, b := range []byte(value) {
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' ||
			b == '-' || b == '_' || b == '.' || b == '~' || (keepSlash && b == '/') {
			encoded.WriteByte(b)
		} else {
			fmt.Fprintf(&encoded, "%%%02X", b)
		}
	}
	return encoded.String()
}

// xmlElements is the inner text of every `<name>…</name>` element. S3
// responses have no attributes on these elements.
func xmlElements(xml, name string) []string {
	open, close := "<"+name+">", "</"+name+">"
	var elements []string
	rest := xml
	for {
		start := strings.Index(rest, open)
		if start < 0 {
			return elements
		}
		after := rest[start+len(open):]
		end := strings.Index(after, close)
		if end < 0 {
			return elements
		}
		elements = append(elements, after[:end])
		rest = after[end+len(close):]
	}
}

var xmlUnescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", "\"", "&apos;", "'", "&#39;", "'", "&amp;", "&")

func xmlValue(xml, name string) (string, bool) {
	elements := xmlElements(xml, name)
	if len(elements) == 0 {
		return "", false
	}
	return xmlUnescaper.Replace(elements[0]), true
}

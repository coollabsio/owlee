package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Handler is an HTTP handler that returns its failure. Return an *Error for a
// planned response (404, 422, …). Any other error is logged and becomes 500.
// A handler that returns an error must not have written the response.
type Handler func(w http.ResponseWriter, r *http.Request) error

// HostRedirect reports whether it wrote the response.
type HostRedirect func(w http.ResponseWriter, r *http.Request) bool

// JSONBodyLimit is above the 64 KiB monitor body that validation allows, after JSON escaping.
const JSONBodyLimit = 512 * 1024

type group int

const (
	groupCookie group = iota
	groupProduct
	groupOpen
	groupIngest
	groupRoot
)

// route is what the router knows about a matched route. Handlers reach it
// through the request context.
type route struct {
	// The path as registered, such as "/api/monitors/{id}".
	path    string
	group   group
	product APIProduct
	// Set for a route that needs this access whatever its method.
	access    Access
	bodyLimit int64
	handler   Handler
}

type routeKey struct{}

func routeOf(r *http.Request) *route {
	matched, _ := r.Context().Value(routeKey{}).(*route)
	return matched
}

type node struct {
	static   map[string]*node
	param    *node
	paramTag string
	// Matches the rest of the path, one segment or more.
	rest    *node
	restTag string
	methods map[string]*route
	first   *route
	// The Allow header of a 405: methods in registration order, HEAD after
	// GET, each once.
	allow []string
}

// Routes is the route table. Paths match by these rules: a literal
// segment wins over `{name}`, which wins over `{name...}`; a trailing slash is
// a different path; a known path with another method is 405 with Allow.
// GET routes also answer HEAD.
type Routes struct {
	app  *App
	root node
}

func NewRoutes(a *App) *Routes { return &Routes{app: a} }

// Cookie registers a session route under /api, as "GET /monitors/{id}".
// Writes need the public origin (CSRF), and an API token is refused with 403
// token_not_allowed. A new route belongs here unless it has a reason not to.
func (rs *Routes) Cookie(pattern string, handler Handler) {
	rs.add("/api", pattern, &route{group: groupCookie, bodyLimit: JSONBodyLimit, handler: handler})
}

// Product registers a route under /api that an API token with a scope of the
// product can call, next to the session cookie. Authorize with RequireMember.
func (rs *Routes) Product(product APIProduct, pattern string, handler Handler) {
	rs.add("/api", pattern, &route{group: groupProduct, product: product, bodyLimit: JSONBodyLimit, handler: handler})
}

// ProductAdminAccess registers a Product route that a token can call only
// with the `<product>:admin` scope, whatever the method. Use it for a route
// that rotates a secret, changes who can send data, makes data public, or
// deletes all the data of a resource.
func (rs *Routes) ProductAdminAccess(product APIProduct, pattern string, handler Handler) {
	if !slices.Contains(product.def().Accesses, AccessAdmin) {
		panic(fmt.Sprintf("app: %q: product %s grants no admin access", pattern, product))
	}
	rs.add("/api", pattern, &route{group: groupProduct, product: product, access: AccessAdmin, bodyLimit: JSONBodyLimit, handler: handler})
}

// Open registers a route under /api that other origins call on purpose with
// their own credential or none: agents, MCP, the OpenAPI document. No origin
// check. The handler authenticates.
func (rs *Routes) Open(pattern string, handler Handler) {
	rs.add("/api", pattern, &route{group: groupOpen, bodyLimit: JSONBodyLimit, handler: handler})
}

// Ingest registers a public ingest route under /api. The handler reads the
// raw body with its own cap.
func (rs *Routes) Ingest(pattern string, handler Handler) {
	rs.add("/api", pattern, &route{group: groupIngest, handler: handler})
}

// Root registers a route outside /api, as "POST /otlp/v1/logs".
func (rs *Routes) Root(pattern string, handler Handler) {
	rs.add("", pattern, &route{group: groupRoot, handler: handler})
}

func (rs *Routes) add(prefix, pattern string, matched *route) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || !strings.HasPrefix(path, "/") || method != strings.ToUpper(method) {
		panic(fmt.Sprintf("app: route pattern %q is not \"METHOD /path\"", pattern))
	}
	current := &rs.root
	segments := strings.Split(strings.TrimPrefix(prefix+path, "/"), "/")
	for index, segment := range segments {
		switch {
		case strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "...}"):
			if index != len(segments)-1 {
				panic(fmt.Sprintf("app: %q: a `{name...}` segment must be last", pattern))
			}
			name := segment[1 : len(segment)-4]
			if current.rest == nil {
				current.rest, current.restTag = &node{}, name
			} else if current.restTag != name {
				panic(fmt.Sprintf("app: %q: this position is already named {%s...}", pattern, current.restTag))
			}
			current = current.rest
		case strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}"):
			name := segment[1 : len(segment)-1]
			if current.param == nil {
				current.param, current.paramTag = &node{}, name
			} else if current.paramTag != name {
				panic(fmt.Sprintf("app: %q: this position is already named {%s}", pattern, current.paramTag))
			}
			current = current.param
		default:
			if current.static == nil {
				current.static = make(map[string]*node)
			}
			next := current.static[segment]
			if next == nil {
				next = &node{}
				current.static[segment] = next
			}
			current = next
		}
	}
	matched.path = prefix + path
	if current.methods == nil {
		current.methods = make(map[string]*route)
	}
	if _, taken := current.methods[method]; taken {
		panic(fmt.Sprintf("app: route %q is registered twice", pattern))
	}
	current.methods[method] = matched
	allowed := []string{method}
	if method == http.MethodGet {
		allowed = append(allowed, http.MethodHead)
	}
	for _, allowed := range allowed {
		if !slices.Contains(current.allow, allowed) {
			current.allow = append(current.allow, allowed)
		}
	}
	if current.first == nil {
		current.first = matched
	}
}

type pathValue struct{ name, value string }

func (n *node) match(segments []string, values []pathValue) (*node, []pathValue) {
	if len(segments) == 0 {
		if n.methods == nil {
			return nil, nil
		}
		return n, values
	}
	if next := n.static[segments[0]]; next != nil {
		if found, out := next.match(segments[1:], values); found != nil {
			return found, out
		}
	}
	if n.param != nil && segments[0] != "" {
		if found, out := n.param.match(segments[1:], append(values, pathValue{n.paramTag, segments[0]})); found != nil {
			return found, out
		}
	}
	if n.rest != nil && n.rest.methods != nil && strings.Join(segments, "/") != "" {
		return n.rest, append(values, pathValue{n.restTag, strings.Join(segments, "/")})
	}
	return nil, nil
}

// lookup finds the route of a request. pathRoute is nil when no path matches.
// allow is set, and matched nil, when the path exists with other methods.
func (rs *Routes) lookup(r *http.Request) (matched *route, values []pathValue, pathRoute *route, allow string) {
	found, values := rs.root.match(strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/"), nil)
	if found == nil {
		return nil, nil, nil, ""
	}
	matched = found.methods[r.Method]
	if matched == nil && r.Method == http.MethodHead {
		matched = found.methods[http.MethodGet]
	}
	if matched != nil {
		return matched, values, matched, ""
	}
	return nil, values, found.first, strings.Join(found.allow, ",")
}

// Serve answers the request from the route table and reports whether a path
// matched. The caller serves its fallback when it did not.
func (rs *Routes) Serve(w http.ResponseWriter, r *http.Request) bool {
	matched, values, pathRoute, allow := rs.lookup(r)
	if pathRoute == nil {
		return false
	}
	handler := Handler(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	})
	if matched != nil {
		handler = matched.handler
	} else {
		// Also on a response the group guard writes.
		w.Header().Set("Allow", allow)
	}
	for _, value := range values {
		decoded, err := url.PathUnescape(value.value)
		if err != nil {
			decoded = value.value
		}
		r.SetPathValue(value.name, decoded)
	}
	// Like ServeMux, on the caller's request too: the access log reads it.
	r.Pattern = pathRoute.path
	r = r.WithContext(context.WithValue(r.Context(), routeKey{}, pathRoute))
	if err := rs.guard(pathRoute, r); err != nil {
		WriteError(w, r, err)
		return true
	}
	if err := handler(w, r); err != nil {
		WriteError(w, r, err)
	}
	return true
}

// ServeProduct is Serve for the product routes alone, the router MCP calls.
// Any other route reports no match.
func (rs *Routes) ServeProduct(w http.ResponseWriter, r *http.Request) bool {
	if matched, _, _, _ := rs.lookup(r); matched == nil || matched.group != groupProduct {
		return false
	}
	return rs.Serve(w, r)
}

// guard runs the checks of the route's group before the handler.
func (rs *Routes) guard(matched *route, r *http.Request) error {
	if matched.group != groupCookie && matched.group != groupProduct {
		return nil
	}
	if err := sameOrigin(rs.app.Config.PublicOrigin, r); err != nil {
		return err
	}
	if matched.group == groupCookie {
		if _, token := Bearer(r.Header); token {
			return TokenNotAllowed()
		}
	}
	return nil
}

// sameOrigin is the cross-site request forgery guard of the cookie routes.
// SameSite=Lax alone still lets a sibling subdomain post with the cookie.
func sameOrigin(publicOrigin string, r *http.Request) error {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil
	}
	// A token request never reads the cookie: RequireMember prefers the token,
	// and the cookie group refuses tokens. Browsers cannot add the header cross-site.
	if _, token := Bearer(r.Header); token {
		return nil
	}
	expected := strings.TrimRight(publicOrigin, "/")
	origins := r.Header.Values("Origin")
	if len(origins) > 0 {
		if origins[0] == expected {
			return nil
		}
		return CrossOrigin(expected, &origins[0])
	}
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 0 && sites[0] == "cross-site" {
		return CrossOrigin(expected, nil)
	}
	return nil
}

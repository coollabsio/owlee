package errortrack

import (
	"slices"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/insights"
)

// inboundFilter drops noise before it is stored or counted against a cap.
// The value is the id stored in `error_apps.inbound_filters`.
type inboundFilter string

const (
	filterBrowserExtensions inboundFilter = "browser_extensions"
	filterWebCrawlers       inboundFilter = "web_crawlers"
	filterLocalhost         inboundFilter = "localhost"
	filterLegacyBrowsers    inboundFilter = "legacy_browsers"
)

type filterInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Every filter, in the order the API lists them.
var allFilters = []filterInfo{
	{string(filterBrowserExtensions), "Browser extension errors", "Errors thrown by browser extensions, not by your code."},
	{string(filterWebCrawlers), "Web crawlers", "Errors from search engine bots and other crawlers."},
	{string(filterLocalhost), "Localhost", "Errors from localhost, 127.0.0.1, and ::1."},
	{string(filterLegacyBrowsers), "Legacy browsers", "Internet Explorer, Opera Presto, Edge Legacy, Chrome below 80, Firefox below 78, and Safari below 14."},
}

var extensionSchemes = []string{
	"chrome-extension://",
	"moz-extension://",
	"safari-extension://",
	"safari-web-extension://",
	"ms-browser-extension://",
}

// Sentry's list of errors thrown by common browser extensions.
var extensionErrors = []string{
	"top.GLOBALS",
	"originalCreateNotification",
	"canvas.contentDocument",
	"MyApp_RemoveAllHighlights",
	"atomicFindClose",
	"conduitPage",
	"Can't find variable: ZiteReader",
	"jigsaw is not defined",
	"ComboSearch is not defined",
	"loading.retry.widdit.com",
	"NS_ERROR_NOT_CONNECTED",
}

func filterFromID(id string) (inboundFilter, bool) {
	for _, info := range allFilters {
		if info.ID == id {
			return inboundFilter(id), true
		}
	}
	return "", false
}

func (f inboundFilter) matches(event *normalizedEvent) bool {
	switch f {
	case filterBrowserExtensions:
		return fromExtension(event)
	case filterWebCrawlers:
		agent, ok := eventUserAgent(event)
		return ok && insights.IsBot(agent)
	case filterLocalhost:
		return fromLocalhost(event)
	case filterLegacyBrowsers:
		agent, ok := eventUserAgent(event)
		return ok && legacyBrowser(agent)
	}
	return false
}

// parseFilterList skips unknown ids, so a removed filter needs no migration.
func parseFilterList(text string) []inboundFilter {
	filters := []inboundFilter{}
	ids := strings.Split(text, ",")
	for _, info := range allFilters {
		if slices.ContainsFunc(ids, func(id string) bool { return strings.TrimSpace(id) == info.ID }) {
			filters = append(filters, inboundFilter(info.ID))
		}
	}
	return filters
}

func filterList(filters []inboundFilter) string {
	ids := make([]string, len(filters))
	for i, filter := range filters {
		ids[i] = string(filter)
	}
	return strings.Join(ids, ",")
}

func fromExtension(event *normalizedEvent) bool {
	if count := len(event.Exceptions); count > 0 {
		if frames := event.Exceptions[count-1].Frames; len(frames) > 0 {
			frame := frames[len(frames)-1]
			path := frame.AbsPath
			if path == nil {
				path = frame.Filename
			}
			if path != nil && slices.ContainsFunc(extensionSchemes, func(scheme string) bool { return strings.HasPrefix(*path, scheme) }) {
				return true
			}
		}
	}
	known := func(text *string) bool {
		return text != nil && slices.ContainsFunc(extensionErrors, func(pattern string) bool { return strings.Contains(*text, pattern) })
	}
	for _, exception := range event.Exceptions {
		if known(exception.Value) {
			return true
		}
	}
	return known(event.Message)
}

func fromLocalhost(event *normalizedEvent) bool {
	if url, ok := event.Request["url"].(string); ok {
		if host, ok := insights.HostOf(url); ok && insights.IsLocalHost(host) {
			return true
		}
	}
	address, _ := event.User["ip_address"].(string)
	return address == "127.0.0.1" || address == "::1"
}

// eventUserAgent is the end user's agent, from the event's `request.headers`.
// Sentry SDKs send headers as an object or as a list of name and value pairs.
func eventUserAgent(event *normalizedEvent) (string, bool) {
	switch headers := event.Request["headers"].(type) {
	case map[string]any:
		for _, name := range sortedKeys(headers) {
			if asciiLower(name) == "user-agent" {
				agent, ok := headers[name].(string)
				return agent, ok
			}
		}
	case []any:
		for _, pair := range headers {
			items, _ := pair.([]any)
			if len(items) == 0 {
				continue
			}
			if name, ok := items[0].(string); ok && asciiLower(name) == "user-agent" && len(items) > 1 {
				if agent, ok := items[1].(string); ok {
					return agent, true
				}
			}
		}
	}
	return "", false
}

func legacyBrowser(agent string) bool {
	for _, marker := range []string{"MSIE", "Trident/", "Presto/", "Edge/"} {
		if strings.Contains(agent, marker) {
			return true
		}
	}
	below := func(marker string, min uint64) bool {
		major, ok := majorAfter(agent, marker)
		return ok && major < min
	}
	if strings.Contains(agent, "Chrome/") || strings.Contains(agent, "Chromium/") {
		return below("Chrome/", 80) || below("Chromium/", 80)
	}
	if strings.Contains(agent, "Firefox/") {
		return below("Firefox/", 78)
	}
	return strings.Contains(agent, "Safari/") && below("Version/", 14)
}

func majorAfter(agent, marker string) (uint64, bool) {
	_, rest, found := strings.Cut(agent, marker)
	if !found {
		return 0, false
	}
	end := 0
	for end < len(rest) && '0' <= rest[end] && rest[end] <= '9' {
		end++
	}
	major, err := strconv.ParseUint(rest[:end], 10, 32)
	return major, err == nil
}

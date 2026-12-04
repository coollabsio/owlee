package insights

import "strings"

// ParseUserAgent is a coarse browser, OS, and device class. (parse_user_agent)
func ParseUserAgent(ua string) (browser, os, device string) {
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(ua, part) {
				return true
			}
		}
		return false
	}
	switch {
	case has("DuckDuckGo/"):
		browser = "DuckDuckGo"
	case has("SamsungBrowser/"):
		browser = "Samsung Internet"
	case has("Vivaldi/"):
		browser = "Vivaldi"
	case has("Edg/", "EdgiOS/", "EdgA/"):
		browser = "Edge"
	case has("OPR/", "OPT/", "Opera"):
		browser = "Opera"
	case has("Firefox/", "FxiOS/"):
		browser = "Firefox"
	case has("Chromium/"):
		browser = "Chromium"
	case has("Chrome/", "CriOS/"):
		browser = "Chrome"
	case has("Safari/"):
		browser = "Safari"
	case has("Trident/", "MSIE "):
		browser = "Internet Explorer"
	default:
		browser = "Other"
	}
	switch {
	case has("Windows"):
		os = "Windows"
	case has("Android"):
		os = "Android"
	case has("iPhone", "iPad"):
		os = "iOS"
	case has("Mac OS"):
		os = "macOS"
	case has("Linux"):
		os = "Linux"
	default:
		os = "Other"
	}
	switch {
	case has("iPad", "Tablet") || has("Android") && !has("Mobile"):
		device = "Tablet"
	case has("Mobile", "iPhone"):
		device = "Mobile"
	default:
		device = "Desktop"
	}
	return browser, os, device
}

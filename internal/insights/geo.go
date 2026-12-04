package insights

import (
	"net/http"
	"net/netip"
	"strings"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/coollabsio/owlee/internal/platform"
)

type place struct{ country, region, city *string }

func locate(reader *maxminddb.Reader, headers http.Header, proxyHops int, ip string, precision platform.GeoPrecision) place {
	if precision == platform.GeoOff {
		return place{}
	}
	cloudflare := fromCloudflare(headers, proxyHops)
	database := fromDatabase(reader, ip)
	out := place{
		country: firstOf(cloudflare.country, database.country),
		region:  firstOf(cloudflare.region, database.region),
		city:    firstOf(cloudflare.city, database.city),
	}
	if precision != platform.GeoCity {
		out.city = nil
	}
	if precision == platform.GeoCountry {
		out.region = nil
	}
	return out
}

func firstOf(left, right *string) *string {
	if left != nil {
		return left
	}
	return right
}

func header(headers http.Header, name string, max int) *string {
	values := headers.Values(name)
	if len(values) == 0 || !visibleASCII(values[0]) {
		return nil
	}
	return nonEmpty(clip(strings.TrimSpace(values[0]), max))
}

// visibleASCII is HeaderValue::to_str: visible ASCII, space, and tab only.
func visibleASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if c := value[i]; c != '\t' && (c < 0x20 || c > 0x7e) {
			return false
		}
	}
	return true
}

func nonEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func fromCloudflare(headers http.Header, proxyHops int) place {
	if proxyHops < 2 {
		return place{}
	}
	country := header(headers, "cf-ipcountry", 2)
	if country != nil {
		upper := *country
		for _, c := range upper {
			if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
				country = nil
				break
			}
		}
		if country != nil {
			upper = strings.ToUpper(upper)
			country = &upper
			if upper == "XX" {
				country = nil
			}
		}
	}
	if country == nil {
		return place{}
	}
	return place{country: country, region: header(headers, "cf-region", 50), city: header(headers, "cf-ipcity", 50)}
}

type cityRecord struct {
	City struct {
		Names struct {
			English *string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"city"`
	Country struct {
		ISOCode *string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		Names struct {
			English *string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
}

func fromDatabase(reader *maxminddb.Reader, ip string) place {
	if reader == nil {
		return place{}
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Zone() != "" {
		return place{}
	}
	result := reader.Lookup(addr)
	if !result.Found() {
		return place{}
	}
	var record cityRecord
	if result.Decode(&record) != nil {
		return place{}
	}
	named := func(value *string, max int) *string {
		if value == nil {
			return nil
		}
		return nonEmpty(clip(*value, max))
	}
	out := place{country: named(record.Country.ISOCode, 2), city: named(record.City.Names.English, 50)}
	if len(record.Subdivisions) > 0 {
		out.region = named(record.Subdivisions[0].Names.English, 50)
	}
	return out
}

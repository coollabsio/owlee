package platform

import (
	"encoding/json"
	"testing"
)

func TestTimestampMillisReadsEverySpellingChronoReads(t *testing.T) {
	const want = TimestampMillis(1795600800250)
	for _, text := range []string{
		"2026-11-25T10:00:00.250Z",
		"2026-11-25t10:00:00.250Z",
		"2026-11-25 10:00:00.250Z",
		"2026-11-25T10:00:00.250z",
		"2026-11-25 10:00:00.250z",
		"2026-11-25t12:00:00.250+02:00",
	} {
		var got TimestampMillis
		if err := json.Unmarshal([]byte(`"`+text+`"`), &got); err != nil || got != want {
			t.Errorf("%s: %d, %v", text, got, err)
		}
	}
	for _, text := range []string{"2026-11-25_10:00:00Z", "2026-11-25T10:00:00", "2026-11-25T10:00:00.2501Z", "2026-11-25"} {
		var got TimestampMillis
		if err := json.Unmarshal([]byte(`"`+text+`"`), &got); err == nil {
			t.Errorf("%s was read as %d", text, got)
		}
	}
}

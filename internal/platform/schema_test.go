package platform_test

import (
	"context"
	"strings"
	"testing"
)

// Deleting an insight event deletes its data rows through the foreign key.
// Without an index that starts with event_id, each deleted event reads the
// whole insight_event_data table, and a retention batch holds the SQLite
// write lock for seconds.
func TestInsightEventDataIsFoundByEvent(t *testing.T) {
	ctx := context.Background()
	for name, database := range freshEngines(t) {
		t.Run(name, func(t *testing.T) {
			if _, err := goRunner(t).Run(ctx, database); err != nil {
				t.Fatal(err)
			}
			conn, err := database.Pool().Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			explain := "EXPLAIN QUERY PLAN SELECT 1 FROM insight_event_data WHERE event_id = 'e'"
			if name == "postgres" {
				// An empty table reads fastest in full, so ask for any other plan.
				if _, err := conn.ExecContext(ctx, "SET enable_seqscan = off"); err != nil {
					t.Fatal(err)
				}
				defer conn.ExecContext(ctx, "RESET enable_seqscan")
				explain = "EXPLAIN SELECT 1 FROM insight_event_data WHERE event_id = 'e'"
			}
			rows, err := conn.QueryContext(ctx, explain)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			columns, err := rows.Columns()
			if err != nil {
				t.Fatal(err)
			}
			var plan []string
			for rows.Next() {
				values := make([]any, len(columns))
				pointers := make([]any, len(columns))
				for i := range values {
					pointers[i] = &values[i]
				}
				if err := rows.Scan(pointers...); err != nil {
					t.Fatal(err)
				}
				// The plan text is the last column on both engines.
				switch detail := values[len(values)-1].(type) {
				case string:
					plan = append(plan, detail)
				case []byte:
					plan = append(plan, string(detail))
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			text := strings.Join(plan, "\n")
			if strings.Contains(text, "SCAN insight_event_data") || strings.Contains(text, "Seq Scan") {
				t.Fatalf("the data of one event is not read through an index:\n%s", text)
			}
		})
	}
}

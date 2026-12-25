package arcadeinternal

import (
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// FindRecordsByValues reads selected records by ID or relation. Batching keeps the
// filter below SQLite's parameter limit on larger public arcade catalogs.
func FindRecordsByValues(app core.App, collection, field string, values []string, filters ...dbx.Expression) ([]*core.Record, error) {
	const batchSize = 400
	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	if len(unique) == 0 {
		return []*core.Record{}, nil
	}

	records := make([]*core.Record, 0, len(unique))
	for start := 0; start < len(unique); start += batchSize {
		end := min(start+batchSize, len(unique))
		batchValues := make([]any, end-start)
		for i, value := range unique[start:end] {
			batchValues[i] = value
		}
		conditions := append([]dbx.Expression{dbx.In(field, batchValues...)}, filters...)
		batch, err := app.FindAllRecords(collection, conditions...)
		if err != nil {
			return nil, err
		}
		records = append(records, batch...)
	}
	return records, nil
}

func recordValues(records []*core.Record, field string) []string {
	values := make([]string, len(records))
	for i, record := range records {
		values[i] = record.GetString(field)
	}
	return values
}

func recordsByID(records []*core.Record) map[string]*core.Record {
	out := make(map[string]*core.Record, len(records))
	for _, record := range records {
		out[record.Id] = record
	}
	return out
}

func groupRecords(records []*core.Record, field string) map[string][]*core.Record {
	out := map[string][]*core.Record{}
	for _, record := range records {
		id := record.GetString(field)
		out[id] = append(out[id], record)
	}
	return out
}

package main

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
)

const (
	csvName    = "technical_metadata.csv"
	errorsName = "errors.jsonl"
)

// writeOutputs writes the CSV and errors.jsonl into dir.
func writeOutputs(dir string, res RunResult) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(dir, csvName))
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write(Columns)
	row := make([]string, len(Columns))
	for _, r := range res.Records {
		for i, c := range Columns {
			row[i] = r.Values[c]
		}
		_ = w.Write(row)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	ef, err := os.Create(filepath.Join(dir, errorsName))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(ef)
	for _, e := range res.Errors {
		if err := enc.Encode(e); err != nil {
			ef.Close()
			return err
		}
	}
	return ef.Close()
}

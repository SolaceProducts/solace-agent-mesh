// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package focus

import (
	"compress/gzip"
	"encoding/csv"
	"fmt"
	"io"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const dayCompleteAfterLateCallsGrace = time.Hour

type Writer struct {
	gz      *gzip.Writer
	csv     *csv.Writer
	account Account
	now     time.Time
	rows    int64
	record  []string
}

func NewWriter(w io.Writer, account Account, now time.Time) (*Writer, error) {
	gz := gzip.NewWriter(w)
	fw := &Writer{gz: gz, csv: csv.NewWriter(gz), account: account, now: now, record: make([]string, len(columns))}
	if err := fw.csv.Write(Header()); err != nil {
		return nil, fmt.Errorf("focus: write header: %w", err)
	}
	return fw, nil
}

func (w *Writer) WriteDay(day int64, rows []store.SpendExportRow) error {
	start := time.UnixMilli(day).UTC()
	r := row{day: start, account: w.account, complete: !start.AddDate(0, 0, 1).Add(dayCompleteAfterLateCallsGrace).After(w.now)}
	for i := range rows {
		spec, ok := buckets[rows[i].Bucket]
		if !ok {
			return fmt.Errorf("focus: row has unknown token bucket %q", rows[i].Bucket)
		}
		r.SpendExportRow, r.bucket, r.host = rows[i], spec, hostOf(rows[i].Host)
		for c := range columns {
			w.record[c] = columns[c].value(&r)
		}
		if err := w.csv.Write(w.record); err != nil {
			return fmt.Errorf("focus: write row: %w", err)
		}
		w.rows++
	}
	return w.Flush()
}

func (w *Writer) Flush() error {
	w.csv.Flush()
	if err := w.csv.Error(); err != nil {
		return fmt.Errorf("focus: flush csv: %w", err)
	}
	if err := w.gz.Flush(); err != nil {
		return fmt.Errorf("focus: flush gzip: %w", err)
	}
	return nil
}

func (w *Writer) Rows() int64 { return w.rows }

func (w *Writer) Close() error {
	w.csv.Flush()
	if err := w.csv.Error(); err != nil {
		return fmt.Errorf("focus: flush csv: %w", err)
	}
	if err := w.gz.Close(); err != nil {
		return fmt.Errorf("focus: close gzip: %w", err)
	}
	return nil
}

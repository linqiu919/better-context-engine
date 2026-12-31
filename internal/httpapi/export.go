package httpapi

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// exportJSON streams rows as one JSON array.
func exportJSON[T any](w http.ResponseWriter) (write func(T) error, finish func()) {
	w.Header().Set("Content-Type", "application/json")
	enc, separator := json.NewEncoder(w), "["
	write = func(row T) error {
		if _, err := io.WriteString(w, separator); err != nil {
			return err
		}
		separator = ","
		return enc.Encode(row)
	}
	return write, func() {
		if separator == "[" {
			_, _ = io.WriteString(w, separator)
		}
		_, _ = io.WriteString(w, "]\n")
	}
}

// exportCSV streams rows as a table spreadsheets open.
func exportCSV[T any](w http.ResponseWriter, header []string, cells func(T) []string) (write func(T) error, finish func()) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	out := csv.NewWriter(w)
	started := false
	start := func() {
		if !started {
			started = true
			// Without a byte order mark Excel misreads names that are not ASCII.
			_ = out.Write(append([]string{"\ufeff" + header[0]}, header[1:]...))
		}
	}
	write = func(v T) error {
		start()
		row := cells(v)
		for i, cell := range row {
			// Spreadsheets run cells that begin like a formula.
			if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
				row[i] = "'" + cell
			}
		}
		return out.Write(row)
	}
	return write, func() {
		start()
		out.Flush()
	}
}

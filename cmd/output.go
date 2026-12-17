package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

// isTTY returns true if stdout is a terminal (not piped).
func isTTY() bool {
	return term.IsTerminal(int(os.Stdout.Fd()))
}

// printTSV prints rows as tab-separated values (for piping to awk/cut/grep).
func printTSV(headers []string, rows [][]string) error {
	// Preserve empty fields and literal separators. One record per line,
	// even if a Jira field contains a tab or a line break.
	w := bufio.NewWriter(os.Stdout)
	clean := strings.NewReplacer("\t", " ", "\r\n", " ", "\r", " ", "\n", " ")
	fmt.Fprintln(w, strings.Join(headers, "\t"))
	for _, row := range rows {
		for i, field := range row {
			if i > 0 {
				w.WriteByte('\t')
			}
			w.WriteString(clean.Replace(field))
		}
		w.WriteByte('\n')
	}
	return w.Flush()
}

// printJSON marshals v as indented JSON to stdout.
func printJSON(v interface{}) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func printCompact(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

package cqlai

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func readAll(t *testing.T, src string, comma, quote, escape rune, max int) ([][]string, []int, error) {
	t.Helper()
	r := newCSVReader(strings.NewReader(src), comma, quote, escape, max)
	var recs [][]string
	var lines []int
	for {
		f, line, err := r.next()
		if err == io.EOF {
			return recs, lines, nil
		}
		if err == errCSVMalformed {
			recs = append(recs, []string{"!malformed"})
			lines = append(lines, line)
			continue
		}
		if err != nil {
			return recs, lines, err
		}
		recs = append(recs, append([]string(nil), f...))
		lines = append(lines, line)
	}
}

func TestCSVReader(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want [][]string
	}{
		{"simple", "a,b,c\n1,2,3\n", [][]string{{"a", "b", "c"}, {"1", "2", "3"}}},
		{"no final newline", "a,b", [][]string{{"a", "b"}}},
		{"crlf", "a,b\r\nc,d\r\n", [][]string{{"a", "b"}, {"c", "d"}}},
		{"empty fields", "a,,c\n,,\n", [][]string{{"a", "", "c"}, {"", "", ""}}},
		{"trailing comma at eof", "a,", [][]string{{"a", ""}}},
		{"blank lines skipped", "\n\na\n\n", [][]string{{"a"}}},
		{"quoted empty is a value", "\"\"\n", [][]string{{""}}},
		{"quoted delimiter and newline", "\"a,b\",\"c\nd\"\n", [][]string{{"a,b", "c\nd"}}},
		{"doubled quote", "\"say \"\"hi\"\"\",x\n", [][]string{{"say \"hi\"", "x"}}},
		{"escaped quote", "\"say \\\"hi\\\"\",x\n", [][]string{{"say \"hi\"", "x"}}},
		{"escape of escape", "\"a\\\\b\"\n", [][]string{{"a\\b"}}},
		{"escape of other keeps both", "\"a\\nb\"\n", [][]string{{"a\\nb"}}},
		{"quote inside unquoted", "a\"b,c\n", [][]string{{"a\"b", "c"}}},
		{"unicode", "héllo,☃\n", [][]string{{"héllo", "☃"}}},
		{"crlf in quotes kept", "\"a\r\nb\"\n", [][]string{{"a\r\nb"}}},
		{"junk after closing quote", "\"a\"x,b\nok,fine\n", [][]string{{"!malformed"}, {"ok", "fine"}}},
		{"never closed", "ok\n\"open,1\nmore\n", [][]string{{"ok"}, {"!malformed"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := readAll(t, c.src, ',', '"', '\\', 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
			for i := range got {
				if strings.Join(got[i], "\x00") != strings.Join(c.want[i], "\x00") {
					t.Fatalf("record %d: got %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestCSVReader_LinesAndCaps(t *testing.T) {
	_, lines, err := readAll(t, "a\n\"b\nc\"\nd\n", ',', '"', '\\', 100)
	if err != nil || len(lines) != 3 || lines[0] != 1 || lines[1] != 2 || lines[2] != 4 {
		t.Fatalf("lines %v, %v", lines, err)
	}
	_, _, err = readAll(t, "a,"+strings.Repeat("x", 500)+"\n", ',', '"', '\\', 100)
	if !errors.Is(err, errCSVRecordTooLong) {
		t.Fatalf("long record: %v", err)
	}
	_, _, err = readAll(t, "\""+strings.Repeat("x\n", 500), ',', '"', '\\', 100)
	if !errors.Is(err, errCSVRecordTooLong) {
		t.Fatalf("open quote: %v", err)
	}
	// Each record is measured on its own.
	if _, _, err = readAll(t, strings.Repeat("0123456789\n", 100), ',', '"', '\\', 50); err != nil {
		t.Fatalf("many short records: %v", err)
	}
	_, _, err = readAll(t, "a,\xff\n", ',', '"', '\\', 100)
	if !errors.Is(err, errCSVMalformed) && err != nil {
		t.Fatalf("invalid utf-8: %v", err)
	}
}

func TestCSVWriterThenReader(t *testing.T) {
	rows := [][]string{
		{"plain", "with,comma", "with \"quote\"", "multi\nline", "", " lead", "trail ", "ünï☃", "a;b"},
		{"|", "||", "\"", "\\", "\r\n", "x"},
	}
	for _, dq := range []struct{ comma, quote rune }{{',', '"'}, {';', '|'}, {'\t', '\''}} {
		w := csvWriter{comma: dq.comma, quote: dq.quote}
		for _, r := range rows {
			w.record(r)
		}
		got, _, err := readAll(t, w.buf.String(), dq.comma, dq.quote, '\\', 1<<20)
		if err != nil || len(got) != len(rows) {
			t.Fatalf("%q: %v %q", dq, err, got)
		}
		for i := range rows {
			if strings.Join(got[i], "\x00") != strings.Join(rows[i], "\x00") {
				t.Fatalf("%q record %d: %q != %q", dq, i, got[i], rows[i])
			}
		}
	}
}

func FuzzCSVReader(f *testing.F) {
	for _, s := range []string{"a,b\n", "\"a\"\"b\"\n", "\"", "a\r\n", ",,,", "\"a\\\"\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		r := newCSVReader(strings.NewReader(s), ',', '"', '\\', 1<<12)
		for i := 0; i < len(s)+5; i++ {
			_, _, err := r.next()
			if err != nil && err != errCSVMalformed {
				return
			}
		}
		t.Fatal("reader did not end")
	})
}

package terminfo

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// ticPath is the tic that the tests compare with. infocmp, which the other
// tests use, comes in the same package.
const ticPath = "/usr/bin/tic"

// sourceFilesEnv names more source files for TestSourceMatchesTic, with a ':'
// between them, such as the files of FreeBSD and NetBSD.
const sourceFilesEnv = "TERMINFO_TEST_SOURCES"

// TestSourceMatchesTic checks that each entry of a source file has the same
// values as the entry that tic of ncurses compiles from it (D3).
func TestSourceMatchesTic(t *testing.T) {
	t.Parallel()
	// the count of the names that tic writes a file for
	entries := map[string]int{
		filepath.Join("testdata", "termcap"):  21,
		filepath.Join("testdata", "terminfo"): 10,
	}
	files := slices.Sorted(maps.Keys(entries))
	if s := os.Getenv(sourceFilesEnv); s != "" {
		files = append(files, strings.Split(s, ":")...)
	}
	for _, file := range files {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			//nolint:gosec // the test names the file
			if out, err := exec.CommandContext(t.Context(), ticPath, "-x", "-o", dir, file).CombinedOutput(); err != nil {
				t.Fatalf("running tic: %v\n%s", err, out)
			}
			buf, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			s := newSource(buf)
			var n int
			err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				n++
				name := filepath.Base(path)
				buf, err := os.ReadFile(path) //nolint:gosec // tic wrote the file for this test
				if err != nil {
					return err
				}
				want, err := Decode(buf)
				if err != nil {
					t.Errorf("%s: decoding the entry of tic: %v", name, err)
					return nil
				}
				e, err := s.resolve(name, 0)
				if err != nil {
					t.Errorf("%s: expected no error, got: %v", name, err)
					return nil
				}
				compareTerminfo(t, name, e.terminfo(), want)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := max(entries[file], 1); n < want {
				t.Fatalf("tic wrote %d entries, want at least %d", n, want)
			}
			t.Logf("compared %d entries", n)
		})
	}
}

// compareTerminfo reports each value of got that is not that of want. An
// absent capability has no value in got, and Decode gives it an empty value.
func compareTerminfo(t *testing.T, term string, got, want *Terminfo) {
	t.Helper()
	if !slices.Equal(got.Names, want.Names) {
		t.Errorf("%s: names are %q, want %q", term, got.Names, want.Names)
	}
	for i := range CapCountBool {
		// tic writes a cancelled bool as an absent one
		if got.Bools[i] != want.Bools[i] {
			t.Errorf("%s: %s is %t, want %t", term, BoolCapNameShort(i), got.Bools[i], want.Bools[i])
		}
	}
	for i := range CapCountNum {
		if got.Num(i) != want.Num(i) || got.NumsM[i] != want.NumsM[i] {
			t.Errorf("%s: %s is %d, want %d", term, NumCapNameShort(i), got.Num(i), want.Num(i))
		}
	}
	for i := range CapCountString {
		g, w := sameNumbers(got.Strings[i]), sameNumbers(want.Strings[i])
		if !bytes.Equal(g, w) || (g == nil) != (w == nil) || got.StringsM[i] != want.StringsM[i] {
			t.Errorf("%s: %s is %q, cancelled %t, want %q, %t", term, StringCapNameShort(i),
				g, got.StringsM[i], w, want.StringsM[i])
		}
	}
	g, w := got.ExtBoolCaps(), want.ExtBoolCaps()
	for name, v := range g {
		// tic loses the "@" of an extended bool that an included entry sets
		if !v {
			delete(w, name)
			delete(g, name)
		}
	}
	if _, ok := g["AX"]; !ok && got.Num(MaxColors) == -1 {
		// the same fault of tic, in an entry such as cons30-m of FreeBSD,
		// which includes the monochrome cons25-m. AX is about the default
		// colors, and the entry has no colors
		delete(w, "AX")
	}
	if _, ok := w["KJ"]; !ok {
		// tic knows KJ as a string, and drops the bool of kterm
		delete(g, "KJ")
	}
	if !maps.Equal(g, w) {
		t.Errorf("%s: extended bools are %v, want %v", term, g, w)
	}
	if g, w := got.ExtNumCaps(), want.ExtNumCaps(); !maps.Equal(g, w) {
		t.Errorf("%s: extended nums are %v, want %v", term, g, w)
	}
	gs, ws := got.ExtStringCaps(), want.ExtStringCaps()
	if _, ok := ws["U8"]; !ok {
		// tic knows U8 as a num, and drops the string of the ibm3151
		delete(gs, "U8")
	}
	if !maps.EqualFunc(gs, ws, bytes.Equal) {
		t.Errorf("%s: extended strings are %q, want %q", term, gs, ws)
	}
}

// numberRE matches a number in a string with parameters.
var numberRE = regexp.MustCompile(`%\{([0-9]+)\}`)

// sameNumbers writes each number in s in one way. tic writes some numbers as a
// character, such as %' ' for %{32}, and both forms have the same meaning.
func sameNumbers(s []byte) []byte {
	if s == nil {
		return nil
	}
	return numberRE.ReplaceAllFunc(s, func(m []byte) []byte {
		n, err := strconv.Atoi(string(m[2 : len(m)-1]))
		if err != nil || n < ' ' || n > '~' {
			return m
		}
		return []byte{'%', '\'', byte(n), '\''}
	})
}

// writeSource writes a source file for a test, and returns its name.
func writeSource(t *testing.T, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// TestSourceMatchesInfocmp checks the values of the entries of the system. It
// writes them in the source form with infocmp, and compares what OpenSource
// reads from that with the compiled entries.
func TestSourceMatchesInfocmp(t *testing.T) {
	t.Parallel()
	for term, filename := range terms(t) {
		t.Run(filepath.Base(filename), func(t *testing.T) {
			t.Parallel()
			dir := filepath.Dir(filepath.Dir(filename))
			//nolint:gosec // the terminal is one of the system
			out, err := exec.CommandContext(t.Context(), "/usr/bin/infocmp", "-A", dir, "-1", "-x", term).Output()
			if err != nil {
				t.Fatalf("running infocmp: %v", err)
			}
			buf, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			want, err := Decode(buf)
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeSource(out, term)
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			compareTerminfo(t, term, got, want)
		})
	}
}

// TestOpenSource checks the values that a program sees, and that they work
// with Printf.
func TestOpenSource(t *testing.T) {
	t.Parallel()
	file := writeSource(t, "xo-source|first:\\\n\t:co#80:cm=5\\E[%i%d;%dH:kh=\\EOH:\n"+
		"xo-source|second:co#90:\n")
	ti, err := OpenSource(file, "xo-source")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if ti.File != file {
		t.Errorf("expected file %s, got: %s", file, ti.File)
	}
	if want := []string{"xo-source", "first"}; !slices.Equal(ti.Names, want) {
		t.Errorf("expected names %q, got: %q", want, ti.Names)
	}
	// the first of two entries with one name wins
	if n := ti.Num(Columns); n != 80 {
		t.Errorf("expected 80 columns, got: %d", n)
	}
	if s, want := ti.Printf(CursorAddress, 4, 9), "\x1b[5;10H$<5/>"; s != want {
		t.Errorf("expected cup %q, got: %q", want, s)
	}
	if s, want := string(ti.Strings[KeyHome]), "\x1bOH"; s != want {
		t.Errorf("expected khome %q, got: %q", want, s)
	}
	// Load gets the entry from the cache
	if c, err := Load("xo-source"); err != nil || c != ti {
		t.Errorf("Load did not return the cached entry: %v", err)
	}
}

// TestDecodeSource checks that DecodeSource gives what OpenSource gives, keeps
// no part of the buffer, and leaves the cache of Load alone.
func TestDecodeSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ file, term string }{
		{"termcap", "codes"},
		{"termcap", "child"},
		{"termcap", "acs2"},
		{"terminfo", "forms"},
		{"terminfo", "cancels"},
	} {
		t.Run(tc.file+"/"+tc.term, func(t *testing.T) {
			t.Parallel()
			buf, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeSource(buf, tc.term)
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			clear(buf)
			want, err := OpenSource(filepath.Join("testdata", tc.file), tc.term)
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if got.File != "" {
				t.Errorf("expected no file, got: %s", got.File)
			}
			got.File = want.File
			if !reflect.DeepEqual(got, want) {
				t.Errorf("expected %+v, got: %+v", want, got)
			}
		})
	}
	if _, err := DecodeSource([]byte("xo-decode|a,\n\tam,\n"), "xo-decode"); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	termCache.RLock()
	_, ok := termCache.db["xo-decode"]
	termCache.RUnlock()
	if ok {
		t.Error("DecodeSource added the entry to the cache")
	}
}

func TestOpenSourceErrors(t *testing.T) {
	t.Parallel()
	// each entry includes the next one, and the last one includes none
	var deep, loop strings.Builder
	for i := range maxUseDepth + 2 {
		fmt.Fprintf(&deep, "d%d|deep,\n\tuse=d%d,\n", i, i+1)
	}
	fmt.Fprintf(&deep, "d%d|end,\n\tam,\n", maxUseDepth+2)
	loop.WriteString("a|a,\n\tuse=b,\nb|b,\n\tuse=a,\nc|c,\n\tuse=c,\n")
	for _, tc := range []struct {
		name, text, term string
		err              error
	}{
		{"no entry", "a|a,\n\tam,\n", "b", ErrFileNotFound},
		{"empty file", "", "a", ErrFileNotFound},
		{"empty name", "a|a,\n\tam,\n", "", ErrEmptyTermName},
		{"use of no entry", "a|a,\n\tuse=b,\n", "a", ErrInvalidUse},
		{"tc of no entry", "a|a:tc=b:\n", "a", ErrInvalidUse},
		{"loop of two", loop.String(), "a", ErrInvalidUse},
		{"loop of one", loop.String(), "c", ErrInvalidUse},
		{"too deep", deep.String(), "d0", ErrInvalidUse},
		{"deep enough", deep.String(), "d2", nil},
		{"large entry", "a|a,\n\tcup=" + strings.Repeat("x", maxSourceEntry) + ",\n", "a", ErrInvalidFileSize},
		{"large file", strings.Repeat("#\n", maxSourceLength/2+1), "a", ErrInvalidFileSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := OpenSource(writeSource(t, tc.text), tc.term); !errors.Is(err, tc.err) {
				t.Errorf("expected %v, got: %v", tc.err, err)
			}
			if _, err := DecodeSource([]byte(tc.text), tc.term); !errors.Is(err, tc.err) {
				t.Errorf("DecodeSource: expected %v, got: %v", tc.err, err)
			}
		})
	}
	if _, err := OpenSource(filepath.Join(t.TempDir(), "none"), "a"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("expected %v for no file, got: %v", ErrFileNotFound, err)
	}
}

// TestLoadSource checks that Load reads the source files when no directory
// holds the entry, and that a directory wins.
func TestLoadSource(t *testing.T) { //nolint:paralleltest // it changes sourceFiles
	old := sourceFiles
	t.Cleanup(func() { sourceFiles = old })
	sourceFiles = []string{
		filepath.Join(t.TempDir(), "none"),
		writeSource(t, "xo-load-a|a,\n\tcols#1,\nxterm|not this one,\n\tcols#1,\n"),
		writeSource(t, "xo-load-a|a:co#2:\nxo-load-b|b:co#2:\n"),
	}
	for name, want := range map[string]int{"xo-load-a": 1, "xo-load-b": 2, "xterm": 80} {
		ti, err := Load(name)
		if err != nil {
			t.Fatalf("%s: expected no error, got: %v", name, err)
		}
		if n := ti.Num(Columns); n != want {
			t.Errorf("%s: expected %d columns, got: %d", name, want, n)
		}
	}
	if _, err := Load("xo-load-c"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("expected %v, got: %v", ErrFileNotFound, err)
	}
}

// FuzzSource checks that no text makes the reader of source files panic or run
// for ever.
func FuzzSource(f *testing.F) {
	for _, name := range []string{"termcap", "terminfo"} {
		buf, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		for text := range bytes.SplitSeq(buf, []byte("\n\n")) {
			f.Add(text)
		}
	}
	f.Fuzz(func(_ *testing.T, buf []byte) {
		s := newSource(buf)
		for name := range s.text {
			if e, err := s.resolve(name, 0); err == nil {
				e.terminfo()
			}
		}
	})
}

func BenchmarkOpenSource(b *testing.B) {
	file := os.Getenv(sourceFilesEnv)
	if file == "" {
		file = filepath.Join("testdata", "termcap") + ":"
	}
	file, _, _ = strings.Cut(file, ":")
	buf, err := os.ReadFile(file)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		newSource(buf)
	}
}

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

// sourceTestFiles returns the files names in testdata, and the files of sourceFilesEnv.
func sourceTestFiles(names ...string) []string {
	var files []string
	for _, name := range names {
		files = append(files, filepath.Join("testdata", name))
	}
	if s := os.Getenv(sourceFilesEnv); s != "" {
		files = append(files, strings.Split(s, ":")...)
	}
	return files
}

// TestSourceMatchesTic checks that each entry of a source file has the same
// values as the entry that tic of ncurses compiles from it, and that Encode
// writes the same file (D3).
func TestSourceMatchesTic(t *testing.T) {
	t.Parallel()
	// the count of the names that tic writes a file for
	entries := map[string]int{
		filepath.Join("testdata", "termcap"):  21,
		filepath.Join("testdata", "terminfo"): 13,
	}
	for _, file := range sourceTestFiles("termcap", "terminfo") {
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
				ti, err := s.Decode(name)
				if err != nil {
					t.Errorf("%s: expected no error, got: %v", name, err)
					return nil
				}
				compareTerminfo(t, name, ti, want)
				withTicFaults(ti, want)
				if got, err := ti.Encode(); err != nil || !bytes.Equal(got, buf) {
					i := 0
					for i < min(len(got), len(buf)) && got[i] == buf[i] {
						i++
					}
					t.Errorf("%s: Encode gives %d bytes, %v, want %d. From byte %d on, they are %.60q, want %.60q",
						name, len(got), err, len(buf), i, got[i:], buf[i:])
				}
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
		for name := range s.index {
			_, _ = s.Decode(name)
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

// ticFaultRE matches a line that tic writes about a fault.
var ticFaultRE = regexp.MustCompile(`line ([0-9]+)(, col [0-9]+)?, terminal '[^']*': (.*)`)

// ticFaults holds the start of the text that tic writes for each fault. An
// empty value is for advice, and for a fault that another line also tells.
var ticFaults = []struct {
	text string
	err  error
}{
	{"empty longname", ErrInvalidNames},
	{"whitespace in name", ErrInvalidNames},
	{"slashes aren't allowed", ErrInvalidNames},
	{"dubious character", ErrInvalidNames},
	{"Illegal character (expected", ErrInvalidCharacter},
	{"Illegal character -", ErrInvalidCharacter},
	{"Illegal character '", ErrInvalidEscape},
	{"Illegal ^ character", ErrInvalidEscape},
	{"Non-octal digit", ErrInvalidEscape},
	{"no value given", ErrInvalidNumber},
	{"limiting value", ErrInvalidNumber},
	{"Missing separator", ErrMissingSeparator},
	{"Missing backslash", ErrMissingBackslash},
	{"wrong type used", ErrInvalidType},
	{"missing name for use", ErrInvalidUse},
	{"invalid name for use", ErrInvalidUse},
	{"too many use", ErrInvalidUse},
	{"unknown % code", nil},
	{"invalid entry name", nil},
	{"older tic versions", nil},
	{"resolution of use", nil},
	{"alias `", nil},
	{"primary name `", nil},
	{"acsc string synthesized", nil},
	{"hardware tabs", nil},
	{"no value for ko", nil},
	{"unknown capability", nil},
	{"expected ", nil},
	{"Legacy termcap allows", nil},
	{"possibly too many use", nil},
	{"cannot link alias", nil},
}

// ticNoteRE matches advice of tic that starts with the name of a capability.
var ticNoteRE = regexp.MustCompile(`^\S+ \((.* (termcap|terminfo) extension\) |.*\) already has an explicit value)`)

// TestFaultsMatchTic checks the line and the kind of each fault against what
// tic of ncurses reports (D3).
func TestFaultsMatchTic(t *testing.T) {
	t.Parallel()
	for _, file := range sourceTestFiles("faults", "termcap", "terminfo") {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			// tic reports an error for the faults, and writes no entry
			//nolint:gosec // the test names the file
			out, _ := exec.CommandContext(t.Context(), ticPath, "-x", "-o", t.TempDir(), file).CombinedOutput()
			var want, got []string
			var last string
			for line := range strings.Lines(string(out)) {
				m := ticFaultRE.FindStringSubmatch(line)
				if m == nil || ticNoteRE.MatchString(m[3]) {
					continue
				}
				after := last
				last = m[3]
				if strings.HasPrefix(after, "Illegal character -") && strings.HasPrefix(last, "wrong type") {
					// the same fault again
					continue
				}
				i := slices.IndexFunc(ticFaults, func(v struct {
					text string
					err  error
				},
				) bool {
					return strings.HasPrefix(m[3], v.text)
				})
				if i == -1 {
					t.Errorf("unknown text of tic: %s", line)
					continue
				}
				n, err := strconv.Atoi(m[1])
				if err != nil {
					t.Fatal(err)
				}
				if m[2] == "" {
					// tic is already at the start of the next entry
					n--
				}
				if err := ticFaults[i].err; err != nil {
					want = append(want, fmt.Sprintf("line %d: %v", n, err))
				}
			}
			buf, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			s, err := NewSource(buf)
			if err != nil {
				t.Fatal(err)
			}
			for e := range s.Entries() {
				for _, f := range e.Errors {
					got = append(got, SourceError{Line: f.Line, Err: f.Err}.Error())
				}
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("faults are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if len(want) == 0 && filepath.Base(file) == "faults" {
				t.Error("tic reports no fault")
			}
			t.Logf("compared %d faults", len(want))
		})
	}
}

// TestSourceExtBoolsM checks an extended bool that the entry cancels, which tic
// does not write as cancelled, and one that an included entry cancels.
func TestSourceExtBoolsM(t *testing.T) {
	t.Parallel()
	buf, err := os.ReadFile(filepath.Join("testdata", "terminfo"))
	if err != nil {
		t.Fatal(err)
	}
	for term, want := range map[string]bool{"cancels": true, "whole": false, "forms": false} {
		ti, err := DecodeSource(buf, term)
		if err != nil {
			t.Fatal(err)
		}
		if name := string(ti.ExtBoolNames[0]); name != "XT" || ti.ExtBoolsM[0] != want {
			t.Errorf("%s: expected XT with a mark of %t, got: %s, %t", term, want, name, ti.ExtBoolsM[0])
		}
	}
}

func TestSourceEntries(t *testing.T) {
	t.Parallel()
	s, err := NewSource([]byte("# a comment\na|first,\n\tam, use=b,\n# in the entry\n\tuse=none, cols=1,\n\n" +
		"b|second:\\\n\t:co#80:\\\n\t:tc=c:\na|third,\n\tcols#1,\nc:am:"))
	if err != nil {
		t.Fatal(err)
	}
	got := slices.Collect(s.Entries())
	want := []SourceEntry{
		{
			Names: []string{"a", "first"}, Line: 2,
			Uses:   []SourceUse{{"b", 3}, {"none", 5}},
			Errors: []SourceError{{5, "cols", ErrInvalidType}},
		},
		{Names: []string{"b", "second"}, Line: 7, Uses: []SourceUse{{"c", 9}}},
		{Names: []string{"a", "third"}, Line: 10},
		{Names: []string{"c"}, Line: 12},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %+v, got: %+v", want, got)
	}
	for e := range s.Entries() {
		if e.Line != 2 {
			t.Error("the iterator goes on after a break")
		}
		break
	}
	f := got[0].Errors[0]
	if s, want := f.Error(), "line 5: cols: invalid type"; s != want || !errors.Is(f, ErrInvalidType) {
		t.Errorf("expected %q, got: %q", want, s)
	}
	if _, err := NewSource(make([]byte, maxSourceLength+1)); !errors.Is(err, ErrInvalidFileSize) {
		t.Errorf("expected %v, got: %v", ErrInvalidFileSize, err)
	}
}

// TestSourceDecode checks that a Source gives what DecodeSource gives, also
// after an error, and that a caller can change a value.
func TestSourceDecode(t *testing.T) {
	t.Parallel()
	var text strings.Builder
	for i := range maxUseDepth + 2 {
		fmt.Fprintf(&text, "d%d|deep,\n\tuse=d%d,\n", i, i+1)
	}
	fmt.Fprintf(&text, "d%d|end,\n\tcols#80,\n", maxUseDepth+2)
	s, err := NewSource([]byte(text.String()))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.Decode("d0"); !errors.Is(err, ErrInvalidUse) {
			t.Errorf("expected %v, got: %v", ErrInvalidUse, err)
		}
		// d0 is too deep, and that must not stop an entry that it includes
		ti, err := s.Decode("d2")
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if n := ti.Num(Columns); n != 80 {
			t.Errorf("expected 80 columns, got: %d", n)
		}
		ti.Nums[Columns] = 1
	}
	if _, err := s.Decode(""); !errors.Is(err, ErrEmptyTermName) {
		t.Errorf("expected %v, got: %v", ErrEmptyTermName, err)
	}
}

// TestSourceLookupMatchesTic checks entries that include one of the system, and
// a second entry of one name, against the files of tic (D3).
func TestSourceLookupMatchesTic(t *testing.T) {
	t.Parallel()
	const text = "xo-look|includes an entry of the system,\n\tcols#7, kf1@, XT@, xo=a, use=xterm-256color, use=vt100,\n" +
		"xterm|includes the entry of its own name,\n\tcols#8, use=xterm,\n" +
		"xo-cap|the form of termcap:\\\n\t:co#9:tc=vt220:\n" +
		"xo-twice|the first,\n\tcols#1, lines#1,\n" +
		"xo-twice|the second,\n\tcols#2, use=xo-twice,\n"
	file, dir := writeSource(t, text), t.TempDir()
	//nolint:gosec // the test names the file
	if out, err := exec.CommandContext(t.Context(), ticPath, "-x", "-o", dir, file).CombinedOutput(); err != nil {
		t.Fatalf("running tic: %v\n%s", err, out)
	}
	s, err := NewSource([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	s.Lookup = Load
	// the last of two entries of one name is the one that tic keeps
	got := make(map[string]*Terminfo)
	for e := range s.Entries() {
		if got[e.Names[0]], err = s.DecodeEntry(e); err != nil {
			t.Fatalf("%s: expected no error, got: %v", e.Names[0], err)
		}
	}
	for name, ti := range got {
		want, err := os.ReadFile(filepath.Join(dir, name[:1], name))
		if err != nil {
			t.Fatal(err)
		}
		wantTi, err := Decode(want)
		if err != nil {
			t.Fatal(err)
		}
		compareTerminfo(t, name, ti, wantTi)
		withTicFaults(ti, wantTi)
		if buf, err := ti.Encode(); err != nil || !bytes.Equal(buf, want) {
			t.Errorf("%s: Encode gives\n%q, %v\nwant\n%q", name, buf, err, want)
		}
	}
	if len(got) != 4 {
		t.Errorf("expected 4 names, got: %d", len(got))
	}
}

func TestSourceLookup(t *testing.T) {
	t.Parallel()
	const text = "a|a,\n\tcols#1, use=out,\nb|b,\n\tuse=out,\nc|c,\n\tuse=none,\nd|d,\n\tuse=nil,\n" +
		"loop1|a,\n\tuse=loop2,\nloop2|b,\n\tuse=loop1,\nself|a,\n\tuse=self,\ntwice|a,\n\tlines#1,\ntwice|b,\n\tlines#2,\n" +
		"num|a,\n\tuse=out, use=num2,\nnum2|b,\n\tXN#9,\n"
	out := &Terminfo{
		Names:  []string{"out"},
		BoolsM: map[int]bool{AutoRightMargin: true}, Bools: map[int]bool{BackColorErase: true},
		Nums: map[int]int{Columns: 80, Lines: -1}, NumsM: map[int]bool{InitTabs: true},
		Strings: map[int][]byte{Bell: []byte("\a"), BackTab: nil},
		ExtNums: map[int]int{0: 5}, ExtNumNames: map[int][]byte{0: []byte("XN")},
	}
	calls := make(map[string]int)
	lookup := func(name string) (*Terminfo, error) {
		calls[name]++
		switch name {
		case "out":
			return out, nil
		case "nil":
			return nil, nil //nolint:nilnil // the test is about this
		}
		return nil, ErrFileNotFound
	}
	s, err := NewSource([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decode("a"); !errors.Is(err, ErrInvalidUse) {
		t.Errorf("expected %v with no Lookup, got: %v", ErrInvalidUse, err)
	}
	s.Lookup = lookup
	for name, columns := range map[string]int{"a": 1, "b": 80} {
		ti, err := s.Decode(name)
		if err != nil {
			t.Fatalf("%s: expected no error, got: %v", name, err)
		}
		if n := ti.Num(Columns); n != columns || ti.Num(Lines) != -1 || !ti.Has(BackColorErase) {
			t.Errorf("%s: expected %d columns, got: %d, in %+v", name, columns, n, ti)
		}
		// the entry of Lookup can be one that other callers share
		ti.Strings[Bell][0] = 'x'
	}
	if calls["out"] != 1 || string(out.Strings[Bell]) != "\a" {
		t.Errorf("expected 1 call and no change, got: %d, %q", calls["out"], out.Strings[Bell])
	}
	// the first of two entries to include wins
	if ti, err := s.Decode("num"); err != nil || ti.ExtNumCaps()["XN"] != 5 {
		t.Errorf("expected XN#5, got: %v, %v", ti, err)
	}
	for _, name := range []string{"c", "d", "loop1", "self"} {
		if _, err := s.Decode(name); !errors.Is(err, ErrInvalidUse) {
			t.Errorf("%s: expected %v, got: %v", name, ErrInvalidUse, err)
		}
	}
	if calls["loop1"]+calls["loop2"] != 0 || calls["self"] != 1 {
		t.Errorf("expected a call for self and none for a loop, got: %v", calls)
	}
	if _, err := s.Decode("c"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("expected the error of Lookup, got: %v", err)
	}
	// Decode does not ask Lookup for the entry itself
	if _, err := s.Decode("out"); !errors.Is(err, ErrFileNotFound) || calls["out"] != 1 {
		t.Errorf("expected %v and no call, got: %v", ErrFileNotFound, err)
	}
	var lines []int
	for e := range s.Entries() {
		if e.Names[0] == "twice" {
			ti, err := s.DecodeEntry(e)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, ti.Num(Lines))
		}
	}
	if !slices.Equal(lines, []int{1, 2}) {
		t.Errorf("expected both entries of one name, got: %v", lines)
	}
	if _, err := s.DecodeEntry(SourceEntry{}); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("expected %v, got: %v", ErrFileNotFound, err)
	}
}

// TestNewSourceEntry checks that an entry of Lookup keeps each value and each
// mark, for every entry of the system and for one that has them all.
func TestNewSourceEntry(t *testing.T) {
	t.Parallel()
	all, err := DecodeSource([]byte("a|a,\n\tam@, bce, cols#80, it@, acsc=qqaa, bel=, cbt@, AX, XT@, U8#1, Se=x, Ss@,\n"), "a")
	if err != nil {
		t.Fatal(err)
	}
	all.ExtNumNames[1], all.ExtNums[1] = []byte("XN"), cancelledCap
	all.ExtBoolNames[2], all.ExtNumNames[2], all.ExtStringNames[2] = []byte("Xa"), []byte("Xb"), []byte("Xc")
	entries := map[string]*Terminfo{"all": all}
	for term, filename := range terms(t) {
		buf, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		if entries[term], err = Decode(buf); err != nil {
			t.Fatal(err)
		}
	}
	for name, ti := range entries {
		e := newSourceEntry(ti)
		e.names = strings.Join(ti.Names, "|")
		got := e.terminfo()
		for i := range CapCountBool {
			if got.BoolsM[i] != ti.BoolsM[i] {
				t.Errorf("%s: %s has a mark of %t, want %t", name, BoolCapName(i), got.BoolsM[i], ti.BoolsM[i])
			}
		}
		want, err := ti.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if buf, err := got.Encode(); err != nil || !bytes.Equal(buf, want) {
			t.Errorf("%s: got\n%q, %v\nwant\n%q", name, buf, err, want)
		}
	}
}

package terminfo

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

// strayPaddingRE matches padding with no '$', which is a fault in an entry.
// infocmp writes the number also at the start.
var strayPaddingRE = regexp.MustCompile(`[^$]<[0-9.*]+/?>$`)

// ticXorRE matches %{96}%^ in the form that tic gives it. infocmp converts only
// the form with the number.
var ticXorRE = regexp.MustCompile("%'`'%\\^")

// TestTermcapStringMatchesInfocmp checks each string of the entries of the
// system against what "infocmp -C" writes (D3).
func TestTermcapStringMatchesInfocmp(t *testing.T) {
	t.Parallel()
	var total atomic.Int64
	t.Cleanup(func() { t.Logf("compared %d strings", total.Load()) })
	for term, filename := range terms(t) {
		t.Run(filepath.Base(filename), func(t *testing.T) {
			t.Parallel()
			dir := filepath.Dir(filepath.Dir(filename))
			//nolint:gosec // the terminal is one of the system
			out, err := exec.CommandContext(t.Context(), "/usr/bin/infocmp", "-A", dir, "-1", "-x", "-C", "-T", "-r", term).Output()
			if err != nil {
				t.Fatalf("running infocmp: %v", err)
			}
			// a name that starts with ".." is that of a string that infocmp
			// cannot convert
			want := make(map[string]string)
			for line := range strings.Lines(string(out)) {
				line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\\")
				line = strings.TrimSuffix(strings.TrimPrefix(line, "\t:"), ":")
				if name, value, ok := strings.Cut(line, "="); ok {
					want[name] = value
				}
			}
			buf, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			ti, err := Decode(buf)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			check := func(i int, name string, z []byte) {
				// infocmp takes the codes for rmacs out of sgr0
				if z == nil || i == ExitAttributeMode || strayPaddingRE.Match(z) || ticXorRE.Match(z) {
					return
				}
				value, ok := want[name]
				_, isErr := want[".."+name]
				if !ok && !isErr {
					// a name of more than two characters, or an obsolete one
					return
				}
				n++
				got, err := TermcapString(i, z)
				if isErr != errors.Is(err, ErrNoTermcap) || got != value {
					t.Errorf("%s: %q gives %q, %v, want %q, an error %t", name, z, got, err, value, isErr)
				}
			}
			for i, z := range ti.Strings {
				check(i, StringCapNameTermcap(i), z)
			}
			for i, z := range ti.ExtStrings {
				check(ExtCap, string(ti.ExtStringNames[i]), z)
			}
			if n == 0 && len(want) != 0 {
				t.Error("no string was compared")
			}
			total.Add(int64(n))
		})
	}
}

func TestTermcapString(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		i    int
		z    string
		want string
		err  error
	}{
		{"parameters", CursorAddress, "\x1b[%i%p1%d;%p2%dH$<5>", `5\E[%i%d;%dH`, nil},
		{"reversed", CursorAddress, "\x1b%p2%c%p1%c", `\E%r%.%.`, nil},
		{"add", CursorAddress, "\x1b=%p1%' '%+%c%p2%{200}%+%c", `\E=%+ %+\310`, nil},
		{"add a control", CursorAddress, "%p1%{1}%+%c%p2%':'%+%c", `%+^A%+\:`, nil},
		{"compare", CursorAddress, "%p1%?%{57}%>%t%{8}%+%;%c", `%>9^H%.`, nil},
		{"decimal", CursorAddress, "%p1%{10}%/%{16}%*%p1%{10}%m%+%c", `%B%.`, nil},
		{"delta", CursorAddress, "%p1%{2}%*%-%c", `%D%.`, nil},
		{"xor", CursorAddress, "%p1%{96}%^%c%p2%{96}%^%c", `%n%.%.`, nil},
		{"xor in the form of tic", CursorAddress, "%p1%'`'%^%c%p2%'`'%^%c", `%n%.%.`, nil},
		{"xor with 127", CursorAddress, "%p1%{127}%^%d", `%m%d`, nil},
		{"width", CursorAddress, "%p1%02d%p2%3d", `%2%3`, nil},
		{"percent", CursorAddress, "%p1%d%%", `%d%%`, nil},
		{"condition", CursorAddress, "%?%p1%t1%;", "", ErrNoTermcap},
		{"third parameter", CursorAddress, "%p3%d", "", ErrNoTermcap},
		{"octal", CursorAddress, "%p1%o", "", ErrNoTermcap},
		{"wide", CursorAddress, "%p1%4d", "", ErrNoTermcap},
		{"half a code", CursorAddress, "%p1%", "", ErrNoTermcap},
		{"half a number", CursorAddress, "%p1%{65", "", ErrNoTermcap},
		{"no parameters", KeyF1, "50%d%p3", `50%d%p3`, nil},
		{"extended", ExtCap, "\x1b[%p1%d q", `\E[%d q`, nil},
		{"extended with no parameter", ExtCap, "%d", `%d`, nil},
		{"escapes", KeyF1, "a:b,c^d\\e\x80\x7f\r\n ", `a\072b,c\136d\\e\0\177\r\n\s`, nil},
		{"short controls", KeyF1, "\x01\x7f", `^A\177`, nil},
		{"control and digit", KeyF1, "\x012345", `^A2345`, nil},
		{"padding in the middle", KeyF1, "abc$<5/>def$<2*/>", `2*abcdef`, nil},
		{"no padding", KeyF1, "abcd$<x>", `abcd$<x>`, nil},
		{"empty", KeyF1, "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := TermcapString(tc.i, []byte(tc.z))
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("expected %q, %v, got: %q, %v", tc.want, tc.err, got, err)
			}
		})
	}
}

// TestCapNamesTermcap checks each termcap name against what infocmp writes for
// an entry with every capability (D3).
func TestCapNamesTermcap(t *testing.T) {
	t.Parallel()
	ti := &Terminfo{
		Names: []string{"xo-all", "every capability"},
		Bools: make(map[int]bool), Nums: make(map[int]int), Strings: make(map[int][]byte),
	}
	// -r writes a name for the capabilities of terminfo too, so each value
	// says which capability it is
	var want []string
	for i := range CapCountNum {
		ti.Nums[i] = 1000 + i
		if name := NumCapNameTermcap(i); name != "" {
			want = append(want, fmt.Sprintf("%s#%d", name, 1000+i))
		}
	}
	for i := range CapCountString {
		ti.Strings[i] = fmt.Appendf(nil, "s%d", i)
		if i == AcsChars {
			// infocmp sorts the pairs of characters
			ti.Strings[i] = []byte("s1")
		}
		if name := StringCapNameTermcap(i); name != "" {
			want = append(want, fmt.Sprintf("%s=%s", name, ti.Strings[i]))
		}
	}
	for i := range CapCountBool {
		ti.Bools[i] = true
		// infocmp leaves NL out, and TestSourceMatchesTic covers it
		if name := BoolCapNameTermcap(i); name != "" && i != LinefeedIsNewline {
			want = append(want, name)
		}
	}
	buf, err := ti.Encode()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x", "xo-all"), buf, 0o600); err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // the test wrote the entry
	out, err := exec.CommandContext(t.Context(), "/usr/bin/infocmp", "-A", dir, "-1", "-C", "-T", "-r", "xo-all").Output()
	if err != nil {
		t.Fatalf("running infocmp: %v", err)
	}
	got := make(map[string]bool)
	for line := range strings.Lines(string(out)) {
		got[strings.Trim(line, "\t\n:\\")] = true
	}
	for _, s := range want {
		if !got[s] {
			t.Errorf("infocmp does not write %s", s)
		}
	}
	t.Logf("compared %d names, infocmp wrote %d lines", len(want), len(got))
}

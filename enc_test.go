package terminfo

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEncodeMatchesSystem checks that an entry of the system is the same file
// after Decode and Encode (D3).
func TestEncodeMatchesSystem(t *testing.T) {
	t.Parallel()
	for term, filename := range terms(t) {
		want, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		ti, err := Decode(want)
		if err != nil {
			t.Fatalf("%s: %v", term, err)
		}
		got, err := ti.Encode()
		if err != nil {
			t.Errorf("%s: expected no error, got: %v", term, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: got\n%q\nwant\n%q", term, got, want)
		}
	}
}

// withTicFaults puts the faults of tic that compareTerminfo allows into ti, so
// that its compiled form can equal that of tic. want is the entry of tic.
func withTicFaults(ti, want *Terminfo) {
	has := want.ExtBoolCaps()
	for i, name := range ti.ExtBoolNames {
		switch v, ok := has[string(name)]; {
		case !ok && string(name) == "KJ":
			delete(ti.ExtBoolNames, i)
			delete(ti.ExtBools, i)
		case v && !ti.ExtBools[i]:
			// tic loses the "@" of an entry, or of one that it includes
			ti.ExtBools[i] = true
			delete(ti.ExtBoolsM, i)
		}
	}
	for i, name := range ti.ExtStringNames {
		if _, ok := want.ExtStringCaps()[string(name)]; !ok && string(name) == "U8" {
			delete(ti.ExtStringNames, i)
			delete(ti.ExtStrings, i)
		}
	}
}

func TestEncode(t *testing.T) {
	t.Parallel()
	ext := func(name string) map[int][]byte { return map[int][]byte{0: []byte(name)} }
	for _, tc := range []struct {
		name string
		ti   Terminfo
		want string
		err  error
	}{
		{"names only", Terminfo{Names: []string{"a", "b"}}, "\x1a\x01\x04\x00\x00\x00\x00\x00\x00\x00\x00\x00a|b\x00", nil},
		{
			// the bool and the num at the end are absent, and need no place
			"16 bits", Terminfo{
				Names: []string{"a"}, Bools: map[int]bool{AutoRightMargin: true, EatNewlineGlitch: false},
				Nums: map[int]int{Columns: 32767, Lines: -1}, NumsM: map[int]bool{InitTabs: true},
				Strings: map[int][]byte{BackTab: {}, Bell: []byte("\a"), CarriageReturn: nil},
			},
			"\x1a\x01\x02\x00\x02\x00\x02\x00\x02\x00\x03\x00a\x00\x00\x01\xff\x7f\xfe\xff\x00\x00\x01\x00\x00\a\x00", nil,
		},
		{
			"32 bits", Terminfo{Names: []string{"a"}, Nums: map[int]int{Columns: 32768}},
			"\x1e\x02\x02\x00\x00\x00\x01\x00\x00\x00\x00\x00a\x00\x00\x80\x00\x00", nil,
		},
		{
			"an extended num of 32 bits", Terminfo{Names: []string{"a"}, ExtNums: map[int]int{0: 1 << 24}, ExtNumNames: ext("RGB")},
			"\x1e\x02\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00a\x00\x00\x00\x01\x00\x00\x00\x01\x00\x04\x00\x00\x00\x00\x01\x00\x00RGB\x00", nil,
		},
		{
			"cancelled", Terminfo{
				Names: []string{"a"}, BoolsM: map[int]bool{AutoRightMargin: true}, StringsM: map[int]bool{BackTab: true},
				ExtBoolsM: map[int]bool{0: true}, ExtBoolNames: ext("AX"),
				ExtStringsM: map[int]bool{0: true}, ExtStringNames: ext("Se"),
			},
			"\x1a\x01\x02\x00\x00\x00\x00\x00\x01\x00\x00\x00a\x00\xfe\xff" +
				"\x01\x00\x00\x00\x01\x00\x02\x00\x06\x00\xfe\x00\xfe\xff\x00\x00\x03\x00AX\x00Se\x00", nil,
		},
		{
			// tic writes no extended capability for this entry
			"only a cancelled extended bool", Terminfo{Names: []string{"a"}, ExtBoolsM: map[int]bool{0: true}, ExtBoolNames: ext("AX")},
			"\x1a\x01\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00a\x00", nil,
		},
		{"no names", Terminfo{}, "", ErrInvalidNames},
		{"a zero byte in a name", Terminfo{Names: []string{"a\x00"}}, "", ErrInvalidNames},
		{"long names", Terminfo{Names: []string{strings.Repeat("a", maxNameLength+1)}}, "", ErrInvalidNames},
		{"an extended value with no name", Terminfo{Names: []string{"a"}, ExtNums: map[int]int{1: 1}, ExtNumNames: ext("RGB")}, "", ErrInvalidNames},
		{"an empty extended name", Terminfo{Names: []string{"a"}, ExtNumNames: ext("")}, "", ErrInvalidNames},
		{"a zero byte in a string", Terminfo{Names: []string{"a"}, Strings: map[int][]byte{Bell: {0}}}, "", ErrInvalidStringTable},
		{"a large number", Terminfo{Names: []string{"a"}, Nums: map[int]int{Columns: math.MaxInt32 + 1}}, "", ErrInvalidNumber},
		{"a large entry", Terminfo{Names: []string{"a"}, Strings: map[int][]byte{Bell: bytes.Repeat([]byte("a"), maxFileLength)}}, "", ErrInvalidFileSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.ti.Encode()
			if !errors.Is(err, tc.err) || string(got) != tc.want {
				t.Fatalf("expected %q, %v, got: %q, %v", tc.want, tc.err, got, err)
			}
			if err != nil {
				return
			}
			ti, err := Decode(got)
			if err != nil {
				t.Fatalf("decoding the result: %v", err)
			}
			again, err := ti.Encode()
			if err != nil || !bytes.Equal(again, got) {
				t.Errorf("expected %q again, got: %q, %v", got, again, err)
			}
		})
	}
}

// TestEncodeAcsChars checks that Encode keeps the order of acs_chars in the
// entry, and uses the value of a caller that changed it.
func TestEncodeAcsChars(t *testing.T) {
	t.Parallel()
	ti, err := DecodeSource([]byte("a|a,\n\tacsc=qqaa,\n"), "a")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"qqaa", "xxaa"} {
		if want != "qqaa" {
			ti.Strings[AcsChars] = []byte(want)
		}
		buf, err := ti.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasSuffix(buf, []byte(want+"\x00")) {
			t.Errorf("expected %q at the end, got: %q", want, buf)
		}
	}
}

func TestShortenNumbers(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]string{
		"%p1%{65}%+%c":     "%p1%'A'%+%c",
		"%{32}%{126}":      "%' '%'~'",
		"%{31}%{127}":      "%{31}%{127}",
		"%{92}":            "%{92}",
		"%{065}%{300}%{x}": "%{065}%{300}%{x}",
		"%{65":             "%{65",
		`\%{65}\`:          `\%{65}\`,
		"{65}":             "{65}",
	} {
		if got := string(shortenNumbers([]byte(s))); got != want {
			t.Errorf("%q: expected %q, got: %q", s, want, got)
		}
	}
}

// FuzzEncode checks that Decode reads what Encode writes, with the same values.
func FuzzEncode(f *testing.F) {
	for _, name := range []string{"termcap", "terminfo"} {
		buf, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		s, err := NewSource(buf)
		if err != nil {
			f.Fatal(err)
		}
		for e := range s.Entries() {
			ti, err := s.Decode(e.Names[0])
			if err != nil {
				f.Fatal(err)
			}
			if buf, err = ti.Encode(); err != nil {
				f.Fatal(err)
			}
			f.Add(buf)
		}
	}
	f.Fuzz(func(t *testing.T, buf []byte) {
		ti, err := Decode(buf)
		if err != nil {
			return
		}
		got, err := ti.Encode()
		if err != nil {
			return
		}
		ti, err = Decode(got)
		if err != nil {
			t.Fatalf("decoding %q: %v", got, err)
		}
		if again, err := ti.Encode(); err != nil || !bytes.Equal(again, got) {
			t.Errorf("expected %q again, got: %q, %v", got, again, err)
		}
	})
}

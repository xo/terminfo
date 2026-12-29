package terminfo

import (
	"strings"
	"testing"
)

func TestPrintfFormattedValues(t *testing.T) {
	for _, test := range []struct {
		format string
		params []any
		want   string
	}{
		{"%p1%02d", []any{3}, "03"},
		{"%p1%02dX", []any{3}, "03X"},
		{"%p1%02d;%p2%03d!", []any{3, 4}, "03;004!"},
		{"%p1%:04x", []any{15}, "000f"},
		{"%p1%:-4s!", []any{"ab"}, "ab  !"},
		{"%p1%3c!", []any{byte('a')}, "a!"},
		// the values below are the output of tput in ncurses 6.6
		{"%p1%:-4d!", []any{97}, "97  !"},
		{"%p1%:#-5x!", []any{97}, "0x61 !"},
		{"%p1%#o!", []any{97}, "0141!"},
		{"%p1%#x!", []any{97}, "0x61!"},
		{"%p1% d!", []any{97}, " 97!"},
		{"%p1%.3d!", []any{97}, "097!"},
		{"%p1%:+d!", []any{97}, "d!"},
		{"%p1%-d!", []any{97}, "d!"},
		{"%p1%5.2.3d!", []any{97}, "97!"},
		{"%p1%10001d!", []any{97}, "97!"},
		{"%p1%10000d!", []any{97}, strings.Repeat(" ", 9998) + "97!"},
		{"%p1%:%%999999XX", []any{97}, "%61X"},
	} {
		t.Run(test.format, func(t *testing.T) {
			if got := Printf([]byte(test.format), test.params...); got != test.want {
				t.Fatalf("Printf = %q, want %q", got, test.want)
			}
		})
	}
}

// TestPrintfNumbers checks how a number is kept and written. Each value is the
// output of tiparm_s in ncurses 6.6.
func TestPrintfNumbers(t *testing.T) {
	for _, test := range []struct {
		format string
		params []any
		want   string
	}{
		{"%p1%c%p2%d", []any{65, 0}, "A0"},
		{"%p1%c%p2%d", []any{321, 0}, "A0"},
		{"%p1%c%p2%p1%+%d", []any{0, 0}, "\x800"},
		{"%p1%3c%p2%d", []any{0, 0}, "\x800"},
		{"%p1%p2%=%c", []any{0, 0}, "\x01"},
		{"%p1%' '%+%c%p2%' '%+%c", []any{1, 7}, "!'"},
		{"%p1%'a'%+%d%p2%c", []any{5, 3}, "102\x03"},
		{"%'%'%d%p1%p2%+%d", []any{5, 3}, "378"},
		{"%p1%x %p2%o", []any{-3, 1}, "fffffffd 1"},
		{"%p1%X%p2%d", []any{-3, 1}, "FFFFFFFD1"},
		{"%p1%#x%p2%#o", []any{0, 3}, "003"},
		{"%p1% x %p2% d", []any{5, -5}, "5 -5"},
		{"%?%p1%t%p2%d%e0%;", []any{5, 7}, "7"},
		{"%p1%p2%A%d", []any{5, 7}, "1"},
		{"%p1%p2%A%d", []any{5, 0}, "0"},
		{"%p1%p2%O%d", []any{0, 7}, "1"},
		{"%p1%!%d%p2%!%d", []any{5, 0}, "01"},
		{"%p1%p2%>%p1%+%d", []any{5, 3}, "6"},
		{"%i%i%p1%d;%p2%d", []any{5, 3}, "6;4"},
		{"%p1%p2%+%d", []any{2147483647, 2}, "-2147483647"},
		{"%p1%p2%*%d", []any{70000, 70000}, "605032704"},
		{"%p1%p2%/%d %p1%p2%m%d", []any{-7, 2}, "-3 -1"},
		{"%i%p1%d%p2%s", []any{5, "abc"}, "6abc"},
		{"%p1%d%p2%l%d", []any{5, "abc"}, "53"},
	} {
		t.Run(test.format, func(t *testing.T) {
			if got := Printf([]byte(test.format), test.params...); got != test.want {
				t.Fatalf("Printf = %q, want %q", got, test.want)
			}
		})
	}
}

// FuzzPrintf checks that Printf does not panic, and that a width cannot make
// the output much longer than ncurses allows.
func FuzzPrintf(f *testing.F) {
	for _, z := range []string{"%p1%d", "%p1%:-4d", "%:%%999999XX", "%p1%p2%+%d", "%?%p1%t;%e%;"} {
		f.Add(z)
	}
	f.Fuzz(func(t *testing.T, z string) {
		if got := Printf([]byte(z), 97, "ab"); len(got) > 10000*len(z) {
			t.Errorf("Printf(%q) returned %d bytes", z, len(got))
		}
	})
}

// TestPrintfTermcap checks strings in the form of termcap. The values are what
// tparm of ncurses 6.6 returns, but for the ones with a comment.
func TestPrintfTermcap(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		z      string
		params []any
		want   string
	}{
		{"%d;%d", []any{4, 9}, "4;9"},
		{"%i%d", []any{4, 9}, "5"},
		{"%d;%d;%d", []any{4, 9, 65}, "4;9;0"},
		{"%2d/%:-4d|", []any{4, 9}, " 4/9   |"},
		{"%d%%p1", []any{4}, "4%p1"},
		{"%c%d", []any{65, 9}, "A9"},
		{"%+%d", []any{4, 9}, "13"},
		{"%~%d %d", []any{4, 9}, "-5 9"},
		{"%{7}%d %d", []any{4, 9}, "7 4"},
		{"%'a'%d %d %d", []any{4, 9}, "97 4 9"},
		{"%'a'%d%?%tx%ey%;", []any{4, 9}, "97y"},
		{"%?%d%t%d%;", []any{4, 9}, "40"},
		{"%gY%d", []any{4}, "0"},
		{"%d%p1%d", []any{4, 9}, "04"},
		{"%p0%d", []any{4, 9}, "0"},
		{"%d", nil, "0"},
		{"%", []any{4}, ""},
		// ncurses writes 10;5 and 4;5, because it swaps the parameters at %i
		{"\x1b[%i%d;%dH", []any{4, 9}, "\x1b[5;10H"},
		{"%d;%i%d", []any{4, 9}, "4;10"},
		// ncurses cannot tell the type of a parameter here, and writes "|"
		{"%s|%s", []any{"a", "b"}, "a|b"},
	} {
		if got := Printf([]byte(tc.z), tc.params...); got != tc.want {
			t.Errorf("%q: expected %q, got: %q", tc.z, tc.want, got)
		}
	}
}

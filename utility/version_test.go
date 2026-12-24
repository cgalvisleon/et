package utility

import "testing"

func TestSemver(t *testing.T) {
	for value, want := range map[string][3]int{"1.2.3": {1, 2, 3}, " 0.0.10 ": {0, 0, 10}} {
		got, err := Semver(value)
		if err != nil || got != want {
			t.Fatalf("%q: %v %v", value, got, err)
		}
	}
	for _, value := range []string{"", "1.2", "1.2.3.4", "01.2.3", "1.2.3-beta", "v1.2.3", "1.-2.3", "1..3"} {
		if _, err := Semver(value); err == nil {
			t.Fatalf("%q accepted", value)
		}
	}
	if !ValidVersion("1.2.3-beta.1+build") || ValidVersion("1.2") {
		t.Fatal("ValidVersion")
	}
}

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0}, {"1.2.3", "1.10.0", -1}, {"2.0.0", "1.99.99", 1}, {"1.2", "1.2.0", 0}, {"1.2.3-beta", "1.2.3", 0},
	}
	for _, c := range cases {
		if got := CompareVersion(c.a, c.b); got != c.want {
			t.Fatalf("%s vs %s: %d", c.a, c.b, got)
		}
	}
}

func TestNextVersion(t *testing.T) {
	cases := []struct {
		requested, last, draft, want string
		fails                        bool
	}{
		{"", "", "", "1.0.0", false},
		{"", "", "0.3.0", "0.3.0", false},
		{"", "", "bad", "1.0.0", false},
		{"", "1.2.3", "", "1.2.4", false},
		{"2.0.0", "1.2.3", "", "2.0.0", false},
		{"1.2.3", "1.2.3", "", "", true},
		{"1.0.0", "1.2.3", "", "", true},
		{"x", "", "", "", true},
		{"", "bad", "", "", true},
	}
	for _, c := range cases {
		got, err := NextVersion(c.requested, c.last, c.draft)
		if (err != nil) != c.fails || got != c.want {
			t.Fatalf("%+v: %q %v", c, got, err)
		}
	}
	if NextPatch("") != "1.0.0" || NextPatch("1.2.3") != "1.2.4" || NextPatch("1.2.3-rc") != "1.2.4" {
		t.Fatal("NextPatch")
	}
}

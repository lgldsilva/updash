package cleaner

import "testing"

func TestValidNamesAcceptsAptArchitectureSuffix(t *testing.T) {
	for _, name := range []string{"libfoo", "libfoo:i386", "libstdc++6:amd64", "linux-image-6.8.0-1:arm64"} {
		if _, err := validNames([]string{name}); err != nil {
			t.Errorf("validNames(%q) = %v, want accepted", name, err)
		}
	}
}

func TestValidNamesRefusesOptionLikeAndMalformedNames(t *testing.T) {
	for _, name := range []string{"-y", "--purge", "a b", "libfoo:", ":i386", "libfoo:-x", "a:b:c", "foo;rm", "foo=1.0", ""} {
		if _, err := validNames([]string{name}); err == nil {
			t.Errorf("validNames(%q) accepted, want refused", name)
		}
	}
}

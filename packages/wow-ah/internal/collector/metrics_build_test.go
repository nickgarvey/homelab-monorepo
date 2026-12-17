package collector

import "testing"

func TestNamespaceBuild(t *testing.T) {
	for ns, want := range map[string]int{"static-1.60.1_70399-forever-us": 70399, "static-1.60.1_71309-forever-us": 71309, "": -1, "static-us": -1} {
		n, ok := namespaceBuild(ns)
		if (want < 0) == ok || (ok && n != want) {
			t.Errorf("%q: %d %v, want %d", ns, n, ok, want)
		}
	}
}

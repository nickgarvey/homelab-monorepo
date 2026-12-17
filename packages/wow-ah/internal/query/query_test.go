package query

import "testing"

func TestMoney(t *testing.T) {
	for c, want := range map[int64]string{0: "0c", 50: "50c", 100: "1s 0c", 12345: "1g 23s 45c", 10000: "1g 0s 0c"} {
		if got := Money(c); got != want {
			t.Errorf("Money(%d) = %q, want %q", c, got, want)
		}
	}
}

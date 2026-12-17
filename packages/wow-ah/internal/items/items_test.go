package items

import (
	"reflect"
	"testing"
)

func TestEffects(t *testing.T) {
	for _, c := range []struct {
		name string
		raw  string
		want []string
	}{
		{"food", `{"id":4594,"preview_item":{"spells":[{"spell":{"id":1249511},"description":"Use: Restores 841 health over 27 sec."}]}}`,
			[]string{"Use: Restores 841 health over 27 sec."}},
		{"two spells, one blank", `{"preview_item":{"spells":[{"description":"Equip: +5 Stamina."},{"description":""},{"description":"Use: Heal."}]}}`,
			[]string{"Equip: +5 Stamina.", "Use: Heal."}},
		{"no spells", `{"id":2589,"preview_item":{}}`, nil},
		{"no raw", ``, nil},
		{"bad raw", `{`, nil},
	} {
		if got := (Record{Raw: c.raw}).Effects(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Effects() = %q, want %q", c.name, got, c.want)
		}
	}
}

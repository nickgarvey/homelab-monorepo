package main

import (
	"reflect"
	"testing"
)

func TestPhantomStock(t *testing.T) {
	p := func(s string) *string { return &s }
	n := func(i int) *int { return &i }
	lots := []BookLot{
		{ID: 0, Item: "Stew", Key: p("1"), Listed: 10, Held: 124},
		{ID: 1, Item: "Boots", Key: p("2"), Held: 1}, // own stock, still there
		{ID: 2, Item: "Bag", Key: p("3"), Held: 1},   // bought and worn
	}
	events := []BookEvent{
		{Kind: "own_stock", Pieces: []BookPiece{{0, 124}}},
		{Kind: "own_stock", Pieces: []BookPiece{{1, 1}}},
		{Kind: "buy", Pieces: []BookPiece{{2, 1}}},
	}
	holdings := func(letters int) []Holding {
		return []Holding{
			{Character: "Bankalt-Gur", Location: "gold", MailLettersTotal: n(letters)},
			{Character: "Bankalt-Gur", Location: "auction", Key: p("1"), Count: n(10)},
			{Character: "Bankalt-Gur", Location: "bags", Key: p("2"), Count: n(1)},
			{Character: "Fug-Gur", Location: "bags", Key: p("1"), Count: n(50)},
		}
	}
	if got, want := phantomStock(lots, events, holdings(0)), []string{"Stew x124"}; !reflect.DeepEqual(got, want) {
		t.Errorf("phantom = %v, want %v", got, want)
	}
	if got := phantomStock(lots, events, holdings(2)); got != nil {
		t.Errorf("with letters waiting: %v", got)
	}
}

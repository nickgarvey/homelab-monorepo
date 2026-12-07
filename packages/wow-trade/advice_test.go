package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Recipe: Superior Spellblasting Potion on 116, 2026-12-04: six sales at
// 1g44s-4g20s; the user listed it at 8g99s99c. The 80th percentile of the
// sales is 4g01s, and the step-down reaches it after three expiries.
func TestStepDownSpellblasting(t *testing.T) {
	m := MarketRow{Kind: "auction", SalePrices: []int64{14400, 25000, 20000, 20100, 42000, 40100}}
	target := saleTarget(m)
	if target != 40100 {
		t.Fatalf("target = %d", target)
	}
	want := []int64{89999, 73366, 56733, 40100, 40100}
	for n, w := range want {
		if got := stepDown(89999, target, n); got != w {
			t.Errorf("stepDown after %d expiries = %d, want %d", n, got, w)
		}
	}
	// No target: 20% off per expiry. A start at or below the target stays.
	if got := stepDown(10000, 0, 2); got != 6400 {
		t.Errorf("no target, 2 expiries = %d", got)
	}
	if got := stepDown(30000, target, 2); got != 30000 {
		t.Errorf("start below target = %d", got)
	}
	// Fewer than 3 sales, or a commodity: no target.
	if saleTarget(MarketRow{Kind: "auction", SalePrices: []int64{1, 2}}) != 0 || saleTarget(MarketRow{Kind: "commodity", SalePrices: []int64{1, 2, 3}}) != 0 {
		t.Error("target from too little evidence")
	}
}

// A run starts at the first post, counts one step per batch of expiries
// collected together, and ends at a sale.
func TestParsePostsRuns(t *testing.T) {
	now := time.Unix(2_000_000, 0)
	in := `{"section":"Posting","item_id":7,"key":"7","count":1,"deposit":1,"buyout":89999,"house":116,"duration_h":8,"time":1000}
{"section":"Failures","item_id":7,"key":"7","count":1,"house":116,"time":30000}
{"section":"Failures","item_id":7,"key":"7","count":1,"house":116,"time":30010}
{"section":"Posting","item_id":7,"key":"7","count":1,"deposit":1,"buyout":95000,"house":116,"duration_h":8,"time":30100}
{"section":"Failures","item_id":7,"key":"7","count":1,"house":116,"time":60000}
{"section":"Posting","item_id":8,"key":"8","count":1,"deposit":1,"buyout":5000,"house":116,"duration_h":8,"time":1000}
{"section":"Failures","item_id":8,"key":"8","count":1,"house":116,"time":30000}
{"section":"Invoices","item_id":8,"key":"8","count":1,"invoiceType":"seller","house":116,"time":31000}
{"section":"Invoices","item_id":7,"key":"7","count":1,"invoiceType":"buyer","house":null,"time":31000}
`
	ps, err := parsePosts(strings.NewReader(in), now)
	if err != nil {
		t.Fatal(err)
	}
	r := ps["7"].runs[116]
	if r == nil || r.start != 89999 || r.fails != 2 {
		t.Errorf("item 7 run = %+v: want start 89999 (the first post, not the relist), 2 expiry periods", r)
	}
	if r := ps["8"].runs[116]; r != nil {
		t.Errorf("item 8 sold: run should have ended, got %+v", r)
	}
}

func TestAdvise(t *testing.T) {
	spell := MarketRow{Kind: "auction", SalePrices: []int64{14400, 25000, 20000, 20100, 42000, 40100}}
	items := []FlagItem{
		// Stopped: Enchanted Leather on 116.
		{Key: "12810", ItemID: 12810, Name: "Enchanted Leather", Here: 116, VendorSell: 1000},
		// Moved: Black Dragonscale from 116 to 110.
		{Key: "15416", ItemID: 15416, Name: "Black Dragonscale", Here: 116},
		// A plan resale on 110, posted on 116 by mistake: the plan wins.
		{Key: "5750", ItemID: 5750, Name: "Warchief's Girdle", Here: 116, ListPrice: 7999},
		// Listed on 116 at 8g99s, expired once.
		{Key: "250980", ItemID: 250980, Name: "Spellblasting", Here: 116, ListPrice: 89999, Market: map[int]MarketRow{116: spell}},
		// A commodity listed above the floor: list at the floor.
		{Key: "274971", ItemID: 274971, Name: "Briny Seafood Stew", Here: 116, ListPrice: 1750,
			Market: map[int]MarketRow{116: {Kind: "commodity", Floor: 1600}}},
		// Never posted, no plan, sells on 110: list there at the floor.
		{Key: "2592", ItemID: 2592, Name: "Wool Cloth", Units: 10, VendorSell: 33,
			Market: map[int]MarketRow{110: {Kind: "commodity", Floor: 500, Buys: 100, Hours: 24, Ladder: []Level{{500, 10}}}}},
		// Never posted, no plan, no market: nothing to say.
		{Key: "856", ItemID: 856, Name: "Blue Leather Bag"},
		// Two suffixes of one item: the stop wins over the list.
		{Key: "9756:1", ItemID: 9756, Name: "Nomad Trousers", Here: 116},
		{Key: "9756:2", ItemID: 9756, Name: "Nomad Trousers", Here: 116},
	}
	flags := []Flag{
		{Key: "12810", Flags: []string{"stop", "draining"}, Action: "stop listing"},
		{Key: "15416", Flags: []string{"move"}, Action: "move to 110",
			Outlook: []HouseOutlook{{House: 110, Price: 3899}, {House: 116, Price: 25735}}},
		{Key: "9756:2", Flags: []string{"stop"}, Action: "stop listing"},
	}
	posts := map[string]*postInfo{"250980": {runs: map[int]*priceRun{116: {start: 89999, fails: 1}}}}
	plans := map[string]planEntry{"5750": {plan: "Plan: Dec 4, 1:25pm", sellHouse: 110, listUnit: 6070}}
	got := map[int]Advice{}
	for _, a := range advise(items, flags, posts, plans, nil, 8) {
		got[a.ItemID] = a
	}
	check := func(id int, action string, house int, price int64) {
		t.Helper()
		a, ok := got[id]
		if !ok {
			t.Errorf("%d: no advice", id)
			return
		}
		if a.Action != action || a.House != house || a.Price != price {
			t.Errorf("%d: %s on %d at %d, want %s on %d at %d (%s)", id, a.Action, a.House, a.Price, action, house, price, a.Why)
		}
	}
	check(12810, "stop", 116, 0)
	check(15416, "list", 110, 3899)
	check(5750, "list", 110, 6070)
	check(250980, "list", 116, 73366)
	check(274971, "list", 116, 1600)
	check(9756, "stop", 116, 0)
	check(2592, "list", 110, 500)
	if _, ok := got[856]; ok {
		t.Error("never-posted item without a plan got advice")
	}
	if a := got[250980]; a.Expiries != 1 || a.Target != 40100 || a.Start != 89999 {
		t.Errorf("spellblasting step-down fields: %+v", a)
	}
	if a := got[12810]; a.Vendor != 1000 {
		t.Errorf("stop item vendor = %d", a.Vendor)
	}
}

func TestPlanEntriesAndInterval(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("old.json", `{"name":"Old","created":1799000000,"interval_h":24,"items":[{"item_id":1,"key":"1","sell_house":116,"list_unit":5}]}`)
	write("a.json", `{"name":"A","created":1799990000,"interval_h":8,"items":[{"item_id":2,"key":"2","sell_house":116,"list_unit":10}]}`)
	write("b.json", `{"name":"B","created":1799995000,"interval_h":2,"items":[{"item_id":2,"key":"2","sell_house":110,"list_unit":20}]}`)
	write("x.buylist.tsv", "not json")
	recs, err := readPlanRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	if adviceInterval(recs) != 2 {
		t.Errorf("interval = %d, want the newest record's 2", adviceInterval(recs))
	}
	es := planEntries(recs, now)
	if e := es["2"]; e.plan != "B" || e.sellHouse != 110 {
		t.Errorf("item 2 = %+v, want the newest plan B", e)
	}
	if _, ok := es["1"]; ok {
		t.Error("a plan older than 7 days gave advice")
	}
	if adviceInterval(nil) != DefaultIntervalH {
		t.Error("no records: default interval")
	}
}

func TestAdviceTSV(t *testing.T) {
	got := adviceTSV([]Advice{
		{ItemID: 5750, Name: `Warchief's "Girdle"`, Action: "list", House: 110, Price: 6070},
		{ItemID: 12810, Name: "Enchanted Leather", Action: "stop", House: 116, Vendor: 1000},
		{ItemID: 5784, Name: "", Action: "stop"},
	})
	want := "# item id\tname\taction\thouse\tprice\texpiries\ttarget\tvendor (copper)\n" +
		"5750\tWarchief's Girdle\tlist\t110\t6070\t0\t0\t0\n" +
		"12810\tEnchanted Leather\tstop\t116\t0\t0\t0\t1000\n" +
		"5784\titem 5784\tstop\t0\t0\t0\t0\t0\n"
	if got != want {
		t.Errorf("got %q", got)
	}
}

// Mighty Armsplints of the Prophet on 110, 2026-12-06: a plan from before the
// gear peer price listed it at 55g 28s 46c, set by four copies one seller
// pulled together; it expired once. The gear model values the copy at 2g 67s
// 34c there, so the step-down starts at 1.25x that, not at 55g.
func TestAdviseStepDownFromModel(t *testing.T) {
	m := MarketRow{Kind: "auction", SalePrices: []int64{18699, 18802, 29499, 46435, 69999}}
	it := FlagItem{Key: "10147:12749", ItemID: 10147, Name: "Mighty Armsplints of the Prophet", Here: 110, ListPrice: 552846,
		Market: map[int]MarketRow{110: m}}
	post := &postInfo{runs: map[int]*priceRun{110: {start: 552846, fails: 1}}}
	plan := &planEntry{plan: "Plan: Dec 6, 11:34", sellHouse: 110, listUnit: 552846}
	model := modelValuesFrom([]ValueRow{
		{Route: "110->110", ItemID: 10147, Bonus: 12749, List: 26734},
		{Route: "110->116", ItemID: 10147, Bonus: 12749, List: 99999},
	})

	a := adviseItem(it, nil, plan, post, model, 8)
	if a == nil || a.Price != 33418 || a.Start != 552846 || !strings.Contains(a.Why, "gear model") {
		t.Errorf("capped step-down: %+v", a)
	}
	// Without the model the run steps down from the first price.
	if a := adviseItem(it, nil, plan, post, nil, 8); a == nil || a.Price != stepDown(552846, saleTarget(m), 1) {
		t.Errorf("uncapped step-down: %+v", a)
	}
	// A first price within 1.25x the model is left alone.
	post.runs[110].start = 30000
	if a := adviseItem(it, nil, plan, post, model, 8); a == nil || a.Price != 30000 || strings.Contains(a.Why, "gear model") {
		t.Errorf("first price near the model: %+v", a)
	}
	// Before any expiry the first price stands.
	post.runs[110] = &priceRun{start: 552846}
	if a := adviseItem(it, nil, plan, post, model, 8); a == nil || a.Price != 552846 {
		t.Errorf("no expiry yet: %+v", a)
	}
}

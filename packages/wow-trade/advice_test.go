package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Recipe: Superior Spellblasting Potion on 116, 2026-12-04: six sales at
// 1g44s-4g20s; the user listed it at 8g99s. The expected sale is their median,
// 2g25s50c, and each expiry takes 10% more off it, up to 30%. The first price
// plays no part.
func TestStepDownSpellblasting(t *testing.T) {
	m := MarketRow{Kind: "auction", SalePrices: []int64{14400, 25000, 20000, 20100, 42000, 40100}}
	exp := expectedSale(m, 0)
	if exp != 22550 {
		t.Fatalf("expected sale = %d", exp)
	}
	want := []int64{22550, 20295, 18040, 15785, 15785}
	for n, w := range want {
		if got := stepDown(exp, n); got != w {
			t.Errorf("stepDown after %d expiries = %d, want %d", n, got, w)
		}
	}
	if stepDown(0, 2) != 0 {
		t.Error("no expected sale: no price")
	}
	// Fewer than 3 sales, or a commodity: no expected sale (without a model).
	if expectedSale(MarketRow{Kind: "auction", SalePrices: []int64{1, 2}}, 0) != 0 || expectedSale(MarketRow{Kind: "commodity", SalePrices: []int64{1, 2, 3}}, 0) != 0 {
		t.Error("expected sale from too little evidence")
	}
	// The gear model's value caps it, and stands in when there are no sales.
	if got := expectedSale(m, 20000); got != 20000 {
		t.Errorf("capped at the model: %d", got)
	}
	if got := expectedSale(MarketRow{Kind: "auction"}, 7500); got != 7500 {
		t.Errorf("model alone: %d", got)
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

// A listing in the snapshot whose time ran out after the last save counts
// one expiry step before its mail is opened; one already logged, one still
// running, a sold one and a second copy of the same key do not add another.
func TestCountLapsed(t *testing.T) {
	now := time.Unix(100_000, 0)
	in := `{"section":"Posting","item_id":7,"key":"7","count":1,"deposit":1,"buyout":89999,"house":116,"duration_h":8,"time":1000}
{"section":"Posting","item_id":7,"key":"7","count":1,"deposit":1,"buyout":89999,"house":116,"duration_h":8,"time":1001}
{"section":"Posting","item_id":8,"key":"8","count":1,"deposit":1,"buyout":5000,"house":116,"duration_h":8,"time":1000}
{"section":"Failures","item_id":8,"key":"8","count":1,"house":116,"time":40000}
{"section":"Posting","item_id":9,"key":"9","count":1,"deposit":1,"buyout":5000,"house":110,"duration_h":8,"time":90000}
{"section":"Posting","item_id":10,"key":"10:5","count":1,"deposit":1,"buyout":5000,"house":110,"duration_h":8,"time":1000}
{"section":"Failures","item_id":10,"key":"10:5","count":1,"house":110,"time":30000}
{"section":"Posting","item_id":10,"key":"10:5","count":1,"deposit":1,"buyout":4500,"house":110,"duration_h":8,"time":30100}
`
	ps, err := parsePosts(strings.NewReader(in), now)
	if err != nil {
		t.Fatal(err)
	}
	h := func(key string, house int, posted, updated int64, left float64, status string) Holding {
		return Holding{Character: "Bankalt-Gur", Location: "auction", House: ptr(house), Key: &key,
			Posted: i64(posted), Updated: i64(updated), TimeLeftS: &left, Status: &status}
	}
	hs := []Holding{
		h("7", 116, 1000, 2000, 27800, "active"),   // ran out at 29800
		h("7", 116, 1001, 2000, 27801, "active"),   // a second copy: counts once
		h("8", 116, 1000, 2000, 27800, "active"),   // its expiry is logged already
		h("9", 110, 90000, 91000, 27800, "active"), // still running
		h("10:5", 110, 30100, 31000, 27900, "active"),
		h("7", 110, 1000, 2000, 100, "sold"),
	}
	if n := countLapsed(ps, hs, now); n != 2 {
		t.Errorf("countLapsed = %d, want 2 (item 7 on 116, item 10:5 on 110)", n)
	}
	for _, c := range []struct {
		key   string
		house int
		fails int
	}{{"7", 116, 1}, {"8", 116, 1}, {"9", 110, 0}, {"10:5", 110, 2}} {
		if r := ps[c.key].runs[c.house]; r == nil || r.fails != c.fails {
			t.Errorf("%s on %d: run %+v, want %d expiry steps", c.key, c.house, r, c.fails)
		}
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
		// Two suffixes of one item: a line each, the stop first.
		{Key: "9756:12719", ItemID: 9756, Name: "Nomad Trousers of the Whale", Here: 116, ListPrice: 349},
		{Key: "9756:12745", ItemID: 9756, Name: "Nomad Trousers of the Sorcerer", Here: 116},
	}
	flags := []Flag{
		{Key: "12810", Flags: []string{"stop", "draining"}, Action: "stop listing"},
		{Key: "15416", Flags: []string{"move"}, Action: "move to 110",
			Outlook: []HouseOutlook{{House: 110, Price: 3899}, {House: 116, Price: 25735}}},
		{Key: "9756:12745", Flags: []string{"stop"}, Action: "stop listing"},
	}
	posts := map[string]*postInfo{"250980": {runs: map[int]*priceRun{116: {start: 89999, fails: 1}}}}
	plans := map[string]planEntry{"5750": {plan: "Plan: Dec 4, 1:25pm", sellHouse: 110, listUnit: 6070}}
	lines, _ := advise(items, flags, posts, plans, nil, 8, PostBudget)
	got := map[int]Advice{}
	for _, a := range lines {
		if _, ok := got[a.ItemID]; !ok {
			got[a.ItemID] = a // the strongest line of the item
		}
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
	check(250980, "list", 116, 20295)
	check(274971, "list", 116, 1600)
	check(9756, "stop", 116, 0)
	check(2592, "list", 110, 500)
	if _, ok := got[856]; ok {
		t.Error("never-posted item without a plan got advice")
	}
	if a := got[250980]; a.Expiries != 1 || a.Target != 22550 || a.Start != 89999 {
		t.Errorf("spellblasting step-down fields: %+v", a)
	}
	if a := got[12810]; a.Vendor != 1000 {
		t.Errorf("stop item vendor = %d", a.Vendor)
	}
	var nomad []Advice
	for _, a := range lines {
		if a.ItemID == 9756 {
			nomad = append(nomad, a)
		}
	}
	if len(nomad) != 2 || nomad[0].Bonus != "12745" || nomad[0].Action != "stop" ||
		nomad[1].Bonus != "12719" || nomad[1].Action != "list" || nomad[1].Price != 349 {
		t.Errorf("two suffixes: %+v", nomad)
	}
	if got[2592].Bonus != "" {
		t.Errorf("plain key bonus = %q", got[2592].Bonus)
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
	write("a.json", `{"name":"A","created":1799990000,"interval_h":8,"items":[{"item_id":2,"key":"2","sell_house":116,"list_unit":10},{"item_id":3,"key":"3","sell_house":116,"list_unit":7,"probe":true}]}`)
	write("c.json", `{"name":"C","created":1799654400,"interval_h":8,"items":[{"item_id":4,"key":"4","sell_house":116,"list_unit":9,"probe":true}]}`)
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
	// A probe stays one for ProbeWindow after its plan, then lists as a plan item.
	if e := es["3"]; !e.probe {
		t.Errorf("item 3 = %+v, want a probe (plan under 72h old)", e)
	}
	if e, ok := es["4"]; !ok || e.probe || e.plan != "C" {
		t.Errorf("item 4 = %+v, want plan C, no longer a probe after 4 days", e)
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
		{ItemID: 10147, Name: "Mighty Armsplints of the Prophet", Action: "list", House: 110, Price: 24061, Bonus: "12749", Probe: true},
		{ItemID: 13948, Name: "Recipe: Mightfish Steak", Action: "list", House: 116, Price: 42750, Cost: 20989, Deposit: 5000,
			SaleHours: 59.5, Sales: []int64{32000, 43500, 45000}},
	})
	want := "# item id\tname\taction\thouse\tprice\texpiries\ttarget\tvendor (copper)\tbonus ids\tprobe\tcost\tdeposit\tsale hours\tsale prices\n" +
		"5750\tWarchief's Girdle\tlist\t110\t6070\t0\t0\t0\t\t0\t0\t0\t0\t\n" +
		"12810\tEnchanted Leather\tstop\t116\t0\t0\t0\t1000\t\t0\t0\t0\t0\t\n" +
		"5784\titem 5784\tstop\t0\t0\t0\t0\t0\t\t0\t0\t0\t0\t\n" +
		"10147\tMighty Armsplints of the Prophet\tlist\t110\t24061\t0\t0\t0\t12749\t1\t0\t0\t0\t\n" +
		"13948\tRecipe: Mightfish Steak\tlist\t116\t42750\t0\t0\t0\t\t0\t20989\t5000\t59.5\t32000,43500,45000\n"
	if got != want {
		t.Errorf("got %q", got)
	}
}

// Mighty Armsplints of the Prophet on 110, 2026-12-06: a plan from before the
// gear peer price listed it at 55g 28s 46c, set by four copies one seller
// pulled together; it expired once. Its sales' median is 2g 94s 99c and the
// gear model values the copy at 2g 67s 34c there, so the relist is 10% under
// 2g 67s 34c. The 55g first price plays no part.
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

	if a := adviseItem(it, nil, plan, post, model, 8); a == nil || a.Price != 24061 || a.Target != 26734 || a.Start != 552846 {
		t.Errorf("step-down from the model's value: %+v", a)
	}
	// Without the model, from the sales' median.
	if a := adviseItem(it, nil, plan, post, nil, 8); a == nil || a.Price != 26549 {
		t.Errorf("step-down from the sales: %+v", a)
	}
	// A low first price does not hold the relist down: Cabalist Cloak of the
	// Tiger, first listed at 2g 10s, relists at 10% under what sells.
	post.runs[110].start = 21000
	if a := adviseItem(it, nil, plan, post, model, 8); a == nil || a.Price != 24061 {
		t.Errorf("low first price: %+v", a)
	}
	// Three expiries and more: 30% off.
	post.runs[110].fails = 5
	if a := adviseItem(it, nil, plan, post, model, 8); a == nil || a.Price != 18714 {
		t.Errorf("five expiries: %+v", a)
	}
	// Before any expiry the first price stands.
	post.runs[110] = &priceRun{start: 552846}
	if a := adviseItem(it, nil, plan, post, model, 8); a == nil || a.Price != 552846 {
		t.Errorf("no expiry yet: %+v", a)
	}
	// Expired with nothing to price it by: no price.
	bare := it
	bare.Market = map[int]MarketRow{110: {Kind: "auction", SalePrices: []int64{5000}}}
	post.runs[110].fails = 1
	if a := adviseItem(bare, nil, plan, post, nil, 8); a == nil || a.Price != 0 || !strings.Contains(a.Why, "by hand") {
		t.Errorf("no expected sale: %+v", a)
	}
}

// Phoenix Pants, 2026-12-07: a plan of Dec 6 sold it on 116; it expired
// there, a move flag sent it to 110, and the user listed it on 110. The
// plan's 116 no longer holds: the advice keeps it where it was moved.
func TestAdviseMovedAwayFromPlan(t *testing.T) {
	it := FlagItem{Key: "4317", ItemID: 4317, Name: "Phoenix Pants", Here: 110, Listed: 1, ListPrice: 5000}
	plan := &planEntry{plan: "Plan: Dec 6, 11:34", created: 1000, sellHouse: 116, listUnit: 23425}
	moved := &postInfo{lastHouse: 110, lastPost: map[int]int64{116: 2000, 110: 3000}, runs: map[int]*priceRun{}}
	if a := adviseItem(it, nil, plan, moved, nil, 8); a == nil || a.House != 110 || a.Price != 5000 || !strings.Contains(a.Why, "moved from") {
		t.Errorf("moved away: %+v", a)
	}
	// Posted to 110 before ever going to the plan's 116: the plan wins.
	first := &postInfo{lastHouse: 110, lastPost: map[int]int64{110: 3000}, runs: map[int]*priceRun{}}
	if a := adviseItem(it, nil, plan, first, nil, 8); a == nil || a.House != 116 {
		t.Errorf("first post on the wrong house: %+v", a)
	}
	// A newer plan for 116 after the move: it holds again.
	newer := *plan
	newer.created = 4000
	if a := adviseItem(it, nil, &newer, moved, nil, 8); a == nil || a.House != 116 {
		t.Errorf("newer plan: %+v", a)
	}
}

// The held lines with the best value per post are listed up to the budget;
// the rest hold. Lines with nothing held take no post.
func TestBudgetPosts(t *testing.T) {
	out := []Advice{
		{Key: "a", Action: "list", Posts: 1, PostValue: 5000},
		{Key: "b", Action: "list", Posts: 3, PostValue: 9000},
		{Key: "c", Action: "list", Posts: 1, PostValue: 4000},
		{Key: "d", Action: "list", Posts: 0, PostValue: 100},
		{Key: "e", Action: "stop", Posts: 2},
		{Key: "f", Action: "list", Posts: 1, PostValue: 3000},
	}
	used := budgetPosts(out, 5)
	want := map[string]string{"a": "list", "b": "list", "c": "list", "d": "list", "e": "stop", "f": "hold"}
	for _, a := range out {
		if a.Action != want[a.Key] {
			t.Errorf("%s: %s, want %s (%s)", a.Key, a.Action, want[a.Key], a.Why)
		}
	}
	if used != 5 {
		t.Errorf("used %d posts, want 5", used)
	}
	if !strings.Contains(out[5].Why, "over this check's 5 posts") {
		t.Errorf("hold why: %q", out[5].Why)
	}
}

// A held auction the flags can't judge (one sale of its key) is valued at
// UnknownPostP at its price: one at a few silver is a stop, one at gold a
// list.
func TestAdviseUnjudgedPostValue(t *testing.T) {
	mk := func(list int64) FlagItem {
		return FlagItem{Key: "9756:12719", ItemID: 9756, Name: "Nomad Trousers of the Whale", Units: 1, Here: 116, ListPrice: list, VendorSell: 294,
			Market: map[int]MarketRow{116: {Kind: "auction", Sales: 1, SalePrices: []int64{676}}}}
	}
	a := adviseItem(mk(473), nil, nil, nil, nil, 8)
	if a == nil || a.Action != "stop" || a.Posts != 1 || !strings.Contains(a.Why, "under the 50s over 24h a post selling less than half the time must") {
		t.Errorf("4s 73c: %+v", a)
	}
	if a := adviseItem(mk(50000), nil, nil, nil, nil, 8); a == nil || a.Action != "list" || a.PostValue < MinLowPPostValue {
		t.Errorf("5g: %+v", a)
	}
}

// A probe lists on its plan's house at the plan's price though the flags
// stop it, its own record there included (planEntries ends it after
// ProbeWindow).
func TestAdviseProbe(t *testing.T) {
	it := FlagItem{Key: "18255", ItemID: 18255, Name: "Runn Tum Tuber", Units: 6, VendorSell: 5,
		Market: map[int]MarketRow{116: {Kind: "commodity", Floor: 1500}}, OwnST: map[int]OwnSellThrough{}}
	stop := &Flag{Key: "18255", Flags: []string{"stop"}, Action: "stop listing"}
	plan := &planEntry{plan: "Plan: Dec 7, 19:05", sellHouse: 116, listUnit: 1500, probe: true}
	a := adviseItem(it, stop, plan, nil, nil, 8)
	if a == nil || a.Action != "list" || a.House != 116 || !a.Probe || !strings.Contains(a.Why, "probe of Plan: Dec 7, 19:05") {
		t.Errorf("probe: %+v", a)
	}
	// An own record that counts doesn't end it inside the window.
	it.OwnST[116] = OwnSellThrough{Listings: 3, Sold: 0, Expired: 6}
	if a := adviseItem(it, stop, plan, nil, nil, 8); a == nil || a.Action != "list" || !a.Probe {
		t.Errorf("probe with a record: %+v", a)
	}
	// Past the window (planEntries clears probe) the rules judge it again.
	plan.probe = false
	if a := adviseItem(it, stop, plan, nil, nil, 8); a == nil || a.Action != "stop" || a.Probe {
		t.Errorf("probe past its window: %+v", a)
	}
}

// flags skips an item planFor finds as probing, so a probe in its window is
// neither stopped nor moved; past the window, moved away by the user, or
// without a plan it is judged like any item.
func TestPlanForProbing(t *testing.T) {
	plans := map[string]planEntry{
		"4538": {plan: "A", probe: true, created: 1000, sellHouse: 116},
		"9224": {plan: "B", probe: false, created: 1000, sellHouse: 116},
	}
	if !planFor(plans, FlagItem{Key: "4538", ItemID: 4538, Here: 116}).probing(116, nil) {
		t.Error("probe in its window: want probing")
	}
	if planFor(plans, FlagItem{Key: "9224", ItemID: 9224, Here: 116}).probing(116, nil) {
		t.Error("plan item past the probe window: want not probing")
	}
	if planFor(plans, FlagItem{Key: "1", ItemID: 1}).probing(116, nil) {
		t.Error("no plan: want not probing")
	}
	moved := &postInfo{lastHouse: 110, lastPost: map[int]int64{116: 2000, 110: 3000}}
	if planFor(plans, FlagItem{Key: "4538", ItemID: 4538, Here: 110}).probing(110, moved) {
		t.Error("probe the user moved to 110: want not probing")
	}
	if p := planFor(plans, FlagItem{Key: "4538:12", ItemID: 4538}); p == nil || p.plan != "A" {
		t.Errorf("suffixed key falls back to the item id: got %+v", p)
	}
}

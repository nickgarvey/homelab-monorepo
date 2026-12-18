// Tunable thresholds and fixed facts of the trading system, in one place.
// Money is copper (1g = 100s = 10000c); shares are fractions of 1.
package main

import "time"

// The bank alt holds the bankroll (epic nix-g01HJ): its gold, bags, bank, mail
// and auctions. Matched against holdings and Journalator character names
// ignoring case, spaces and dashes.
const BankAlt = "Bankalt Gur"

// Allocation (used by later commands; kept here so every threshold is in one file).
const (
	CashBuffer      = 0.25 // share of the bankroll kept as cash by every plan (the user's rule, 25% since 2026-12-04)
	ExperimentSlice = 0.30 // share for unproven methods (the user's rule, 2026-12-04)
	MethodCap       = 0.45 // largest target share of one method (the user's rule, 2026-12-04); plan's overflow may take a graduated method past it (2026-12-06)
	// ItemMaxShare: the most of the bankroll one item may hold, at cost, held
	// and listed stock plus a plan's buy and deposits (the user's rule, 2026-12-04).
	ItemMaxShare = 0.08
	// BargainMaxShare: the bargain table's cap is at most this share of a
	// key's list price (what similar gear sells for), below the gear rules'
	// own buy limit (the user's rule, 2026-12-06: 50%; doc: "Bargain method").
	BargainMaxShare = 0.5
	// BargainMaxFloorShare: ...and at most this share of the key's 24h
	// median floor at the house scanned, so a copy at the floor of a deep
	// market is not a bargain (the user's review, 2026-12-06).
	BargainMaxFloorShare = 0.5
	// BargainRecentH: the list price is at most the median of the key's real
	// sales of these last hours, and a key with fewer (BargainMinRecent) is
	// left out: a five-day price lags a market that fell.
	BargainRecentH = 48
	// BargainMinRecent: real sales of the key in those hours a bargain needs,
	// so a few sales (often one seller's reposts) can't set its price (the
	// user's rule, 2026-12-12: Vermilion Band of the Bandit, listed from two
	// sales at 7.45g and 8.15g while the ring sold at 4g). 3, not 5 (the
	// user's call, 2026-12-14): the bank alt's real bargain lots on keys with
	// under 5 sold as well as the rest, and 5 cut the lists about 7x (doc:
	// "Bargain method", How many recent sales a key needs).
	BargainMinRecent = 3
)

// Houses.
const (
	HouseAlliance   = 110
	HouseBlackwater = 116
)

// Cut on a sale, by house.
func cut(house int) float64 {
	if house == HouseBlackwater {
		return 0.15
	}
	return 0.05
}

// Deposit charged as a share of the vendor sell price, by house, listing
// length and kind: Blackwater charges single auctions five times the faction
// rate, commodities the faction rate (docs/wow-forever-auction-house.md,
// "Fees").
func depositRate(house, intervalH int, commodity bool) float64 {
	rate := 0.60 // 24h
	switch intervalH {
	case 2:
		rate = 0.05
	case 8:
		rate = 0.20
	}
	if house == HouseBlackwater && !commodity {
		rate *= 5
	}
	return rate
}

// Freshness gate (`wow-trade fresh`).
const (
	FreshHoldings  = 30 * time.Minute // gold, bags and mail of the bank alt
	FreshCollector = 2 * time.Hour    // newest collector snapshot per house
	FreshScan      = 30 * time.Minute // Auctionator scan before a buy (--buy)
	// Journalator.lua may be saved a little before the holdings are read.
	FreshSaveSlack = 2 * time.Minute
)

// Carry screen: the doc's "Arbitrage method".
const (
	SettleWindow   = 24 * time.Hour     // floors since the market settled
	Lookback       = 7 * 24 * time.Hour // demand, daily floors, own history
	MaxFloorSpread = 1.35               // settled max floor ÷ min floor
	JumpRatio      = 1.35               // settled floor ÷ earlier daily floors that counts as a jump
	// SoldOutMarkup: a commodity with nothing listed on a house lists at its
	// earlier daily floor times this (the user's rule, 2026-12-07): a
	// sold-out house is the time to ask more, and under JumpRatio the reset
	// guard leaves the price alone.
	SoldOutMarkup  = 1.30
	NearJump       = 0.10           // within this share under JumpRatio, the margin must hold at the earlier floor
	MinNetUnit     = 150            // net per unit after the cut, copper
	MinROI         = 0.10           // total net ÷ cost: below this the gold is better left free
	MaxBreakEven   = 0.35           // deposit ÷ (deposit + net)
	MinFills       = 3              // partial fills on the destination over the lookback
	MinFillHours   = 4              // ...in at least this many hours
	OwnMinListings = 2              // own listings of an item at a house before own sell-through counts...
	OwnMinResolved = 3              // ...and units sold, expired or cancelled there
	OwnMinUnits    = 10             // ...and resolved units before a record is poor (Poor; the replays group by it)
	OwnPoor        = 0.35           // own sell-through below this is no demand evidence and stops probes
	DeadMinUnits   = 20             // resolved units before a record can say an item doesn't sell (Dead)...
	DeadRate       = 0.05           // ...selling under this: carry drops it
	MaxPSell       = 0.95           // market-estimated chance a unit sells in the interval
	FitPMin        = 0.03           // the market fit's least chance a unit sells in a listing
	FitMinUnits    = 1000           // resolved units of own posts at a house before its market fit stands
	FitMinPairs    = 96             // snapshot pairs (hours) of market data before a post, for the fit to take it
	PostMaxAge     = 24 * time.Hour // a post older than this has ended
)

// FitWindow is how far back the market p fit (calib.go) takes the user's
// posts. Refitted daily on the 2-7 days before each day from 2026-12-07 to
// 12-11 (116, 7,950 resolved units), the Brier score was 0.194 at 2 days,
// 0.195 at 3, 0.197 at 4 and 0.204 at 7, against 0.294 for the capped ratio:
// the share sold drifts within a week (76% on Dec 3-6, 54% on Dec 7-11 for
// the same items), and short windows follow it.
const FitWindow = 3 * 24 * time.Hour

// The epsilon (the user's rule, 2026-12-06): a share of carry's plan budget
// buys probes of items that clear the price rules but whose market demand is
// too thin, to build an own sell-through record for them.
const (
	EpsilonShare  = 0.04           // of carry's budget in each plan pass, spent on probes first
	ProbeUnits    = OwnMinResolved // a probe's size: enough units for an own record
	ProbeMaxUnits = 20             // a probe may grow to this to clear MinLineNet, no further
	// ProbeMinFills: a probe needs this many partial fills on the destination
	// over the lookback. Replayed at 22 checks from 2026-12-02 to 12-09
	// (doc: "Arbitrage method", Probes), probes of items with none sold 10% of
	// their units in 72h, against 33% with one and 70-80% with four or more.
	ProbeMinFills = 1
	// ProbeWindow is how long a probe lists on its plan's house at the plan's
	// price, whatever its own record says, from the plan that bought it (the
	// user's rule, 2026-12-08): a thin item needs days of buyers, not the one
	// day its record takes to count.
	ProbeWindow = 72 * time.Hour
	// ProbeRetryDemand: an item whose last carry to a house failed there
	// (an own record since that buy that counts, under OwnPoor) is probed
	// again only once the house's real buys a day are this many times what
	// they were when it was bought, with MinFills fills in MinFillHours
	// hours (the user's rule, 2026-12-14). However long ago it failed.
	ProbeRetryDemand = 2.0
	// PlanAttributionWindow: a buy belongs to the first plan, by creation,
	// with its item, created at most this long before it, whose buy limit
	// the unit price doesn't exceed (as journalator ledger attributes it).
	PlanAttributionWindow = 24 * time.Hour
)

// The thinnest evidence a carry pick may rest on: fewer fills, or a floor
// that moved more, drops it.
const (
	HighMinFills     = 2
	HighMinFillHours = 2
	HighMaxSpread    = 2.0
)

// Towns of a destination whose vendors carry and recipes flag. Coordinates
// are forever-db spawn positions (spz: tenths of a percent of the zone map).
type townBox struct {
	Name           string
	Map            int
	X0, X1, Y0, Y1 float64
}

var destinationTowns = map[int][]townBox{
	HouseBlackwater: {
		{"Booty Bay", 1434, 250, 320, 700, 820},
		{"Gadgetzan", 1446, 480, 560, 220, 330},
		{"Everlook", 1452, 590, 640, 340, 410},
	},
}

// Vendor kinds found in every town, flagged like a town vendor. Matched as
// substrings of the NPC's subname, lowercase.
var genericVendorKinds = []string{"reagent", "fish", "tackle", "bait", "trade supplies", "trade goods"}

// Vendors that don't count: unreachable or leftover data.
var ignoredVendorPrefixes = []string{"Mister Graphed", "[UNUSED]"}

// Recipe and gear methods: the doc's "Recipes, pets and bags" and "How gear
// picks are made".
const (
	RecipeWindow       = 60 * time.Hour      // sales counted over this
	RecipeMinSales     = 8                   // hours with a cheapest-copy sale on the destination
	RecipeMinSalesWrit = 5                   // ...for Craftsman's Writs (doc: "Craftsman's Writs")
	RecipeMaxWrits     = 6                   // writs held or listed at once, a plan's buys included: each needs relisting by hand (the user's rule)
	RecipeMinDays      = 2                   // ...on at least this many days
	RecipeMaxBuy       = 100000              // 10g: the most to pay on the source
	RecipeMaxDeposit   = 1.0 / 3             // deposit at the interval ÷ net
	RecipeRepostH      = 6                   // a cheaper copy this soon after a vanish makes it a cancel
	RecipeOwnLookback  = 30 * 24 * time.Hour // own posts that never sold
	GearWindow         = 5 * 24 * time.Hour  // the gear model's --since, back from now
	GearSplitShare     = 0.6                 // its --split, this share into the window
	GearRepostH        = 6                   // hours around a sale to look for the same seller's copies
	GearRepostEnding   = 5                   // copper: price endings this close count as one seller's (recipes and gear)
	GearMinGenuine116  = 3                   // genuine sales a 110→116 pick needs (the model's own minimum)
	GearMinGenuine110  = 5                   // ...and a 110→110 resale
	GearMinExpected    = 0.10                // expected profit over the selling horizon ÷ (buy + deposit): below it the gold is better left free
	GearMaxPSell       = 0.60                // the market sell chance per 8h listing is capped here (auctions, as in flags)
	GearOwnCopyFactor  = 1.3                 // our copies sell this multiple of the model's 8h p (gear screen and bargain table; doc "Own copies sell above the market")…
	GearOwnCopyCap     = 0.9                 // …capped here
	GearMaxDeposits    = 0.5                 // the horizon's deposits (listings × deposit) may be at most this share of the net
	GearMaxOverPeer    = 1.25                // a pick listed above this multiple of its peer price (similar gear's sales, gear-model/nn/peers.py) is dropped
	GearMaxOverNet     = 1.25                // ...or above this multiple of its network price (gear-model/nn/pricenet.py)
	HighEndReq         = 45                  // high-end gear: every epic, and rares (or unknown quality) requiring this level…
	HighEndIlvl        = 50                  // …or, with no required level (engineering items), of this item level
	ScanRealmAlliance  = "PvP Alliance"      // Auctionator's table for house 110, where most picks are bought
	ScanRealmNeutral   = "PvP Neutral"       // ...and for 116 (our addon's name), where 116→110 gear is bought
)

// HorizonH is the carry selling horizon in hours: how long a carry's stock
// may take to sell, relisted every check interval (the user's rule,
// 2026-12-04: a short listing is no reason to buy less, since unsold units
// are relisted). Carries are sized to DemandShare of the destination's real
// buys over it, and their expected profit counts every listing in it. A var
// so `plan --horizon` can set it.
var HorizonH = 24

// DemandShare is the most of the destination's real buys over the selling
// horizon (HorizonH) a carry line buys. A var so tests can pin it; a trial,
// see DemandShareRecheck.
var DemandShare = 0.45

// DemandShareRecheck ends the trial of DemandShare at 0.45 (the user's call,
// 2026-12-13; it was 0.30): from then plan says to judge it. A replay of the
// bank alt's carry posts of 12-07 to 12-13 put carry at 0.66 per gold-day and
// 55% of units sold per listing at 0.30, and expected 0.54 and 47% at 0.45;
// below either, go back to 0.30 (docs/wow-forever-auction-house.md,
// "Allocation", Sizing). Move or remove it when the trial is judged.
var DemandShareRecheck = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

// GearOwnCopyRecheck is when GearOwnCopyFactor, measured on 2026-12-08 over
// one week of ordinary gear, is due to be measured again (ait nix-KXA5Q.8):
// from then plan says so in its notes. Move it when the factor is re-measured.
var GearOwnCopyRecheck = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

// The user's click-worth rule (2026-12-04): every line of a plan must flow
// at least 35s if it all sells. An item that doesn't stack (gear, recipes)
// must net that per unit; a stacking one (a carry) over its whole stack.
// Vars so `plan --min-net` can set both, to measure what the rule costs.
var (
	MinNetSale int64 = 3500 // per sale of a non-stacking item
	MinLineNet int64 = 3500 // per line of a stacking item, all units sold
)

// MaxGearPicks caps how many gear lines a plan buys (`plan --max-gear`; 0:
// no cap), for a check when the user already has a lot of gear to list:
// each copy is its own listing. The best by expected profit per gold stay.
var MaxGearPicks = 0

// GearFresh (`plan --gear-fresh`) runs the gear model now and trains its
// networks from random weights instead of fine-tuning the last run's
// (gear-model README, "Warm starts"). It retrains fresh by itself when its
// code changes, the market moves, or the chain is a week old.
var GearFresh = false

// The user's posting time is a cost (2026-12-07: 103 expiries filled the
// bags and the plan's buys went unbought, as posting them all would have
// taken about 45 minutes at 17s a post). From the bank alt's first 1,307
// listings (Dec 3-7), the best half earned 92% of the net and the worst 30%
// about 1%.
//
// A post is worth listing when it sells at least half the time
// (SurePostP, postChance) and expects a profit, or, selling less often, when
// relisting it every interval for PostRuleH hours expects at least
// MinLowPPostValue: the user's rule (2026-12-07), so items that rarely sell
// aren't relisted check after check for little. A post's value is p × net −
// (1 − p) × deposit per unit for one listing, for every unit it lists (a
// commodity's whole stack, one copy of an auction), with p the chance of a
// sale within one listing. A held item failing it on the house it would go
// to is flagged stop; a plan line failing it isn't bought.
const SurePostP = 0.5
const MinLowPPostValue int64 = 5000
const PostRuleH = 24

// PostBudget, when over 0, caps a check at that many posts (about 2s each
// with the Selling tab's prefilled prices, median of Dec 13-14):
// the advice lists the held items with the best value per post up to it and
// holds the rest for a later check, and the plan buys only what fits the
// posts the relists leave. 0 (the default): no post cap, and the plan's buys
// are capped by the bags instead (slots.go). A var so `plan --posts` and
// `advice --posts` can set it.
var PostBudget = 0

// DefaultPostBudget is the post cap when the bags are unknown (a holdings
// snapshot from before the addon recorded them).
const DefaultPostBudget = 40

// UnknownPostP is the p a post's value is ranked with when neither own
// sell-through nor the market can judge the item (an auction with too few
// sales of its key): about what the gear model expects of a pick.
const UnknownPostP = 0.25

// The cancel advice (cancel.go; docs/wow-forever-auction-house.md, "When to
// cancel and reprice"; measured 2026-12-08 on 110 and 116 over Dec 4-8).
// A cancel forfeits the deposit, but so does an expiry: it costs only in the
// chance the listing would have sold where it stands.
const (
	// A listing with less time left than this is left to expire and relisted
	// at the check: a repost would barely run before it.
	CancelMinLeftCommodityH = 2.0
	CancelMinLeftAuctionH   = 4.0
	// CancelFrontH is how long a commodity reposted at the floor stays at
	// the front: on 116, 29% of front listings were still there an hour
	// later and 14% after 3 (110: 16% and 6%).
	CancelFrontH = 1.5
	// CancelFloorSlack: a commodity is not repriced to a floor more than 3%
	// under the advice's price (a dump or reset is not chased).
	CancelFloorSlack = 0.97
	// MinCancelGain is what a cancel must add over leaving the listing: the
	// click-worth minimum per line.
	MinCancelGain int64 = 3500
)

var (
	// A buried commodity is reposted only when a unit nets CancelMinNetUnit
	// or more over its vendor price and its queue takes CancelMinQueueRatio
	// times its time left or more to buy. Three replays of the bank alt's
	// commodity cancels of 2026-12-03 to 12-17 found no more units sold in
	// 24h overall, and a gain only in the top third by value (24% more
	// units sold, 4-48%) and the deepest queues (doc: "When to cancel and
	// reprice"). A trial: see CancelRuleRecheck.
	// Vars so tests can pin them.
	CancelMinNetUnit    int64 = 10000
	CancelMinQueueRatio       = 20.0
)

// CancelRuleRecheck ends the trial of the commodity repost rule
// (CancelMinNetUnit, CancelMinQueueRatio; the user's call, 2026-12-18): the
// rule came from a search over subgroups, so the reposts it advises from
// then are judged on data none of the replays saw (`go test -tags replay
// -run TestReplayCancelGain` with REPLAY_FROM=2026-12-18). Move or remove it
// when the trial is judged.
var CancelRuleRecheck = time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

// CancelHazard is the hourly chance an auction copy sells, by house, when it
// is the cheapest copy of its key and when another seller's copy undercuts
// it: copies of 20s+ that vanished at LONG or VERY_LONG time left with no
// repost, less the rate copies 50%+ over the cheapest vanish at (cancels).
var CancelHazard = map[int][2]float64{
	HouseAlliance:   {0.054, 0.005},
	HouseBlackwater: {0.029, 0.0025},
}

// MinMoveGain is the least a move flag must gain over the selling horizon
// (the user's rule, 2026-12-08: the click-worth minimum). Under it the two
// houses are within the estimates' noise: on 2026-12-08 12 of 21 moves
// gained under 35s, Blueprint: Anvil 1s 61c.
var MinMoveGain int64 = 3500

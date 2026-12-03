// Package forevermcp is the WoW Forever MCP server (ait nix-QXYA4.8): one
// front end over two internal HTTP APIs, holding no data of its own.
//
//   - The six auction tools of internal/mcpserver, with the same names,
//     schemas and descriptions, answered by the auction API
//     (internal/httpapi), whose bodies are internal/query's result types.
//   - game_item, npc, quest, zone and game_search, passing the game data
//     API's JSON through (packages/wow-gamedata, internal/api).
//   - crafting_cost and item_demand, which combine the two.
package forevermcp

import (
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab/wow-ah/internal/mcpserver"
)

const instructions = `World of Warcraft: Forever data. WoW Forever (2026) is a separate game, not
WoW Classic: it reuses Classic-era content but has new items, zones, recipes
and systems, so do not assume Classic facts hold. Read-only, and data only:
the tools return what is stored, without estimates or recommendations.

Three sources:
- Auction listings from the homelab's own collector, which reads the Battle.net
  API: every listing of every US auction house, saved about hourly as Blizzard
  publishes it, and kept forever. Tools: status, search_items, item, snapshots,
  listings, item_listings.
- Game data from forever-db (https://github.com/foreverfraddons/forever-db), an
  open WoW Forever database built from the game client's tables and community
  sources, refreshed about daily. Its licence is mixed (GPL-2/3, MIT,
  CC BY-SA 4.0); it is served here for private use. Tools: game_item, npc,
  quest, zone, game_search.
- Crafting recipes (reagents, crafted item) from the Battle.net Game Data API,
  fetched by the same collector, joined to forever-db's recipe items.

search_items and item are Battle.net's item records as the collector stores
them (name, quality, class, vendor sell and buy price, every version), and
search only items seen on an auction house. Their effects are the item's
tooltip text from the game ("Use: Restores 841 health over 27 sec. ... gain
10 Stamina for 15 min."): use them for what an item does, not Classic
knowledge, since Forever changed many items (its foods, for one, also raise
experience from kills while Well Fed). forever-db has no item effects. game_search and game_item are
forever-db: every item, NPC, quest and zone in the game, with where an item
comes from (drops with rates, vendors, quest rewards, recipes), what uses it
(recipes, quest objectives) and what a recipe item teaches. Item ids are the
same in both.

crafting_cost prices a recipe's reagents and its crafted item on one house
from the latest snapshot; item_demand puts an item's uses and sources next to
its listings and the units that disappeared from them over a window.

Houses are numbers; ` + "`status`" + ` lists them with names. The user's are 116 (Booty Bay,
"Blackwater Auction House", neutral) and 110 (their Alliance house). The AH
cut on a sale is 5% on a faction house and 15% on Blackwater.

Prices are copper (1g = 100s = 10000c); each comes with a formatted form.
"auctions" are items listed one by one (buyout and bid are for the whole
stack, unit_price is buyout / quantity); "commodities" are stackable goods
with a unit price. Every time is UTC with an age; say how old a snapshot is,
and call ` + "`status`" + ` when freshness matters (a house is stale after 2 hours
without a new snapshot).

For anything over many snapshots or houses, the data is also in Parquet for
DuckDB (k8s/manifests/mcp-wow-ah/README.md, "Bulk analysis").`

// New builds the MCP server with its tools.
func New(f *Front) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "wow-forever", Title: "WoW Forever", Version: "0.1.0"},
		&mcp.ServerOptions{Instructions: instructions})
	mcpserver.AddAuctionTools(srv, f.A)
	ro := mcpserver.ReadOnly
	g := f.G
	mcp.AddTool(srv, &mcp.Tool{Name: "game_item", Annotations: ro, Description: "One item from forever-db: details, " +
		"sources (drops with rates and where the source spawns, vendors with any price recorded in game, quest " +
		"rewards, the recipes crafting it with the recipe items teaching them), uses (recipes taking it as a reagent, " +
		"quests needing it), and for a recipe item what it teaches. Lists are capped by limit and say their total."},
		mcpserver.Tool(g.Item))
	mcp.AddTool(srv, &mcp.Tool{Name: "npc", Annotations: ro, Description: "One NPC from forever-db: level, zones and " +
		"spawn points, what it sells and drops, and the quests it gives and ends."}, mcpserver.Tool(g.NPC))
	mcp.AddTool(srv, &mcp.Tool{Name: "quest", Annotations: ro, Description: "One quest from forever-db: level, zone, " +
		"givers and enders, objectives (items, creatures, objects) and rewards (money, XP, items, choices)."},
		mcpserver.Tool(g.Quest))
	mcp.AddTool(srv, &mcp.Tool{Name: "zone", Annotations: ro, Description: "One zone or sub-zone (an area id) from " +
		"forever-db: its parent and sub-zones, notable NPCs (quest givers, vendors, rares, bosses) and its quests."},
		mcpserver.Tool(g.Zone))
	mcp.AddTool(srv, &mcp.Tool{Name: "game_search", Annotations: ro, Description: "Items, NPCs, quests and zones in " +
		"forever-db whose name contains query: exact matches first, then prefixes, then word starts. Unlike " +
		"search_items it covers every item in the game, not only those seen on an auction house."},
		mcpserver.Tool(g.Search))
	mcp.AddTool(srv, &mcp.Tool{Name: "crafting_cost", Annotations: ro, Description: "A crafting recipe priced on one " +
		"house from its latest snapshot: each reagent with its quantity, lowest unit buyout, units listed, line cost " +
		"and, where a vendor sells it, the vendor price; the total; the crafted item's lowest price, its value after " +
		"the house's AH cut (5% faction, 15% Blackwater), and the margin. Missing prices are listed, and leave the " +
		"total and margin null. Give recipe_id (Battle.net) or the crafted item_id."}, mcpserver.Tool(f.CraftingCost))
	mcp.AddTool(srv, &mcp.Tool{Name: "item_demand", Annotations: ro, Description: "An item's uses and sources from " +
		"forever-db (recipes with profession and quantity, quest objectives, drops, vendors with prices, quest " +
		"rewards, what it teaches; lists capped at 10 with their totals), and per house (default 110 and 116): its " +
		"listings, units and lowest price now, and over a window ending now (default 24 hours, at most 14 days) " +
		"the snapshots, average units listed, the listings and units that appeared, and the units that disappeared. " +
		"Method: the house's snapshots and the item's listings in them (item_listings, at most 30000 rows per " +
		"house; past that the window is cut short and says so), compared by auction id between consecutive " +
		"snapshots of the item's kind; a stack bought down counts the difference. Disappeared units are an upper " +
		"bound on sales, not sales: they include expiries and cancellations. units_gone_not_short leaves out " +
		"listings that had SHORT time left, which may have expired."}, mcpserver.Tool(f.ItemDemand))
	return srv
}

// NewFront is a Front over the two APIs.
func NewFront(auctionAPI, gameDataAPI string, timeout time.Duration) *Front {
	hc := &http.Client{Timeout: timeout}
	return &Front{A: NewAuctions(auctionAPI, hc), G: NewGameData(gameDataAPI, hc)}
}

var _ mcpserver.Auctions = (*Auctions)(nil)

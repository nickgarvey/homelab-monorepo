-- Unit test of AuctionatorNeutralHouse's Bargains.lua against a fake
-- Auctionator (event bus, shopping list API and list manager), for the flake
-- check. compat-test.lua checks NeutralHouse.lua's ProcessScan wrapper, which
-- fills ns.lastScan, against the real Auctionator on talos.
--
--   lua bargains-test.lua <AuctionatorNeutralHouse/Bargains.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local listener, messages, created, ns, lists, showTip
time, date = os.time, os.date -- WoW's globals

local function Reset()
  listener, messages, created, ns = nil, {}, {}, {}
  lists = {"Bargains: Dec 5, 10:00", "Plan: Dec 6, 14:21", "Bargains: Dec 6, 09:00"}
  AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = nil
  function GetUnitName() return "Bankalt" end
  WHITE_FONT_COLOR = {WrapTextInColorCode = function(_, s) return s end}
  function GetMoneyString(c)
    local g, s, cc = math.floor(c / 10000), math.floor(c / 100) % 100, c % 100
    return (g > 0 and g .. "g " or "") .. ((g > 0 or s > 0) and s .. "s " or "") .. cc .. "c"
  end
  local labels = {}
  labels[35] = "of the Bandit"
  labels[5] = "of the Eagle"
  Auctionator = {
    Constants = {IsForever = true},
    Utilities = {Message = function(m) table.insert(messages, m) end, SuffixLabels = labels},
    IncrementalScan = {Events = {ScanComplete = "full_incremental_scan_complete"}},
    FullScan = {Events = {ScanComplete = "replicate_scan_complete"}},
    EventBus = {Register = function(_, l, events)
      listener = l
      assert(#events == 2, "both scan-complete events")
    end},
    Tooltip = {ShowTipWithPricingDBKey = function(frame) frame:AddDoubleLine("Auction", "x") end},
    Shopping = {ListManager = {
      GetCount = function() return #lists end,
      GetByIndex = function(_, i) return {GetName = function() return lists[i] end} end,
      Delete = function(_, name)
        for i, n in ipairs(lists) do
          if n == name then table.remove(lists, i) return end
        end
        error("List doesn't exist")
      end,
    }},
    API = {v1 = {
      ConvertToSearchString = function(caller, t)
        return string.format("%s|%s|%s|%s|%s", caller, t.searchString, tostring(t.isExact), t.maxPrice, t.quantity)
      end,
      CreateShoppingList = function(caller, name, strings)
        table.insert(created, {caller = caller, name = name, strings = strings})
        table.insert(lists, name)
      end,
    }},
  }
  AUCTIONATOR_NEUTRAL_HOUSE_VALUES = {
    generated = 1, share = 0.5, deployable = 30000,
    items = {
      [110] = {
        ["15156:of the Bandit"] = {id = 15156, key = "15156:12751", name = "Nocturnal Cap of the Bandit", cap = 16000, list = 33000, sell = 110, expected = 2000},
        ["2059"] = {id = 2059, key = "2059", name = "Sentry Cloak", cap = 9000, list = 20000, sell = 116, expected = 20000},
        ["4000"] = {id = 4000, key = "4000", name = "Plain Hat", cap = 5000, list = 10000, sell = 110, expected = 3000},
        ["5000"] = {id = 5000, key = "5000", name = "Dear Ring", cap = 40000, list = 90000, sell = 110, expected = 5000},
      },
      [116] = {},
    },
  }
  assert(loadfile(path))("AuctionatorNeutralHouse", ns)
  showTip = Auctionator.Tooltip.ShowTipWithPricingDBKey
end

local function Scan(items, house)
  ns.lastScan = {items = items, house = house}
  listener.ReceiveEvent()
end

-- Prices in Auctionator's itemIndexes shape: dbKey → {{price, available}, ...}.
local function At(...)
  local out = {}
  for _, p in ipairs({...}) do
    table.insert(out, {price = p, available = 1})
  end
  return out
end

Reset()
check(listener ~= nil, "listens for both scan-complete events")
check(ns.BargainMatchKey("2059") == "2059" and ns.BargainMatchKey("gr:15156:35") == "15156:of the Bandit"
  and ns.BargainMatchKey("gr:15156:of the Eagle") == "15156:of the Eagle" and ns.BargainMatchKey("g:77:60") == "77"
  and ns.BargainMatchKey("p:1234") == nil, "dbKeys map to the table's keys (suffix index → name)")

Scan({
  ["gr:15156:35"] = At(6600, 20000),   -- 80% off, profit 11400, score 140: 1 copy under the cap
  ["15156"] = At(6600, 900),            -- the plain id holds every suffix: skipped
  ["gr:15156:5"] = At(100),             -- a suffix the table doesn't know
  ["2059"] = At(8000, 8500, 12000),     -- 60% off, profit 21000, score 235: 2 copies under the cap
  ["4000"] = At(5001),                  -- 1c over its cap
  ["5000"] = At(30000),                 -- profit 15000 but score 87: last, past the deployable gold
}, 110)
check(#created == 1 and created[1].name:match("^Bargains: %a+ %d+, %d%d:%d%d$") ~= nil, "one dated bargain list")
local s = created[1] and created[1].strings or {}
check(#s == 2, "two lines: under the cap and within the gold")
check(s[1] == "AuctionatorNeutralHouse|Sentry Cloak|true|9000.5|1"
  and s[2] == "AuctionatorNeutralHouse|Nocturnal Cap of the Bandit|true|16000.5|1",
  "best profit / sqrt(price) first (not biggest discount or biggest profit), exact search at the cap")
local found, over = ns.FindBargains(ns.lastScan.items, 110, AUCTIONATOR_NEUTRAL_HOUSE_VALUES)
check(over == 1 and found[1].copies == 2 and found[1].profit == 21000, "counts copies under the cap and lines past the gold")
check(#lists == 2 and lists[1] == "Plan: Dec 6, 14:21" and lists[2] == created[1].name, "earlier bargain lists deleted, others kept")
local saved = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS and AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS.lists
check(saved and #saved == 1 and saved[1].house == 110 and saved[1].items[2].key == "15156:12751"
  and saved[1].items[2].cap == 16000 and saved[1].items[2].price == 6600 and saved[1].items[1].sell == 116,
  "the list is saved for the homelab")
check(messages[#messages]:match("2 bargains in Stormwind %(best: Sentry Cloak at 80s 0c, sells for 2g 0s 0c, 60%% off, 2g 10s 0c expected profit%)")
  and messages[#messages]:match("1 more past the deployable gold"), "says what it found: " .. tostring(messages[#messages]))

local tip = {lines = {}}
function tip:AddDoubleLine(a, b) table.insert(self.lines, a .. ": " .. b) end
showTip(tip, {"gr:15156:35", "15156"}, "item:15156")
check(tip.lines[2] == "Bargain: buy ≤ 1g 60s 0c, sell on Stormwind at 3g 30s 0c, 1g 14s 0c expected profit", "tooltip on a listed bargain: " .. tostring(tip.lines[2]))
tip.lines = {}
showTip(tip, {"gr:15156:5", "15156"}, "item:15156")
check(#tip.lines == 1, "no tooltip line on another suffix")

-- nothing under any cap: no list, a message
created = {}
Scan({["2059"] = At(19000)}, 110)
check(#created == 0 and messages[#messages] == "Neutral House: no bargains in this scan of Stormwind", "no bargains: no list")

-- Booty Bay's table is separate
Scan({["2059"] = At(100)}, 116)
check(#created == 0, "a scan at 116 reads 116's table")

-- no table installed
AUCTIONATOR_NEUTRAL_HOUSE_VALUES = nil
Scan({["2059"] = At(100)}, 110)
check(#created == 0 and messages[#messages]:match("no bargain table"), "no table: says so")

-- every scan is recorded, bargains or not, with its house and character
local scans = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS.scans
check(scans and #scans == 4 and scans[2].house == 110 and scans[3].house == 116 and scans[4].house == 110
  and scans[4].character == "Bankalt" and type(scans[4].time) == "number", "each scan recorded with house and character")

-- many lists: only the newest KEEP_LISTS are kept
Reset()
for i = 1, 35 do
  Scan({["2059"] = At(100)}, 110)
end
check(#AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS.lists == 30, "keeps the newest 30 lists")
check(#AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS.scans == 30, "keeps the newest 30 scan records")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

-- Unit test of AuctionatorNeutralHouse against fake Auctionator mixins, for
-- the flake check (Auctionator's own code isn't in the repo; compat-test.lua
-- runs against it on talos).
--
--   lua unit-test.lua <AuctionatorNeutralHouse/NeutralHouse.lua> [missing]

local path, variant = arg[1], arg[2]
local handler, timers, now = nil, {}, 1000
local npcFaction = "Alliance"
function GetTime() return now end
function CreateFrame()
  return {RegisterEvent = function() end, SetScript = function(_, _, f) handler = f end}
end
Enum = {PlayerInteractionType = {Auctioneer = 21}}
function UnitFactionGroup(u) if u == "player" then return "Alliance" end return npcFaction end
function UnitGUID() return "Creature-0-1-2-3-15681-0000" end
function strsplit(sep, s)
  local t = {}
  for p in (s .. sep):gmatch("(.-)" .. sep) do t[#t + 1] = p end
  return unpack(t)
end
function hooksecurefunc(t, name, hook)
  local orig = t[name]
  t[name] = function(...) local r = {orig(...)}; hook(...); return unpack(r) end
end
C_Timer = {After = function(_, f) timers[#timers + 1] = f end}
-- CBOR strings named in cborParts decode to those tables.
local cborParts = {}
C_EncodingUtil = {DeserializeCBOR = function(s) return cborParts[s] or {fromcbor = s, version = 2} end}
function LibStub() return {} end

local msgs = {}
local faction = {version = 2}
AUCTIONATOR_PRICE_DATABASE = {["PvP Alliance"] = faction, ["PvP Neutral"] = "CBORBYTES"}
local ticker
local DB = {}
function DB:Init(db) self.db = db end
function DB:GetFirstPrice(keys) local e = self.db[keys[1]]; return e and e.m end
function DB:GetPriceAge(key) local e = self.db[key]; return e and e.age end
function CreateAndInitFromMixin(mixin, ...)
  local o = {}
  for k, v in pairs(mixin) do o[k] = v end
  o:Init(...)
  return o
end
WHITE_FONT_COLOR = {WrapTextInColorCode = function(_, s) return s end}
-- Auctionator's tooltip: an Auction line and an Auction Age line.
local tipLines = {}
local Tooltip = {}
function Tooltip.AddAuctionTip(frame, price, countString) frame:AddDoubleLine("Auction" .. countString, tostring(price)) end
function Tooltip.AddAuctionAgeTip(frame) frame:AddDoubleLine("Auction Age", "?") end
function Tooltip.ShowTipWithPricingDBKey(frame, dbKeys, _, itemCount)
  local price = Auctionator.Database:GetFirstPrice(dbKeys)
  Auctionator.Tooltip.AddAuctionTip(frame, price, itemCount > 1 and " x" .. itemCount or "", false)
  Auctionator.Tooltip.AddAuctionAgeTip(frame)
end
local tipFrame = {AddDoubleLine = function(_, l, r) tipLines[#tipLines + 1] = l .. "=" .. r end}
function DB:ProcessScan()
  ticker = {c = false, IsCancelled = function(t) return t.c end}
  self.ticker = ticker
  self.lastWrite = self.db
end
local batchCallbacks = {}
AuctionatorIncrementalScanFrameMixin = {AddPrices = function(_, _, cb) batchCallbacks[#batchCallbacks + 1] = cb end}
AuctionatorFullScanFrameMixin = {CacheScanData = function() end}
if variant == "missing" then AuctionatorFullScanFrameMixin = nil end

local function newDatabase()
  local d = {db = faction}
  for k, v in pairs(DB) do d[k] = v end -- CreateAndInitFromMixin copies methods
  return d
end
Auctionator = {
  Constants = {IsForever = true},
  State = {CurrentRealm = "PvP Alliance"},
  DatabaseMixin = DB,
  Config = {Get = function(o) return o == "at" end, Options = {NO_PRICE_DATABASE = "n", AUCTION_TOOLTIPS = "at"}},
  Utilities = {Message = function(m) msgs[#msgs + 1] = m end,
               CreatePaddedMoneyString = function(a) return tostring(a) end},
  Tooltip = Tooltip,
  Locales = {Apply = function(k) return ({AUCTION = "Auction", UNKNOWN = "unknown"})[k] end},
  Variables = {InitializeDatabase = function() Auctionator.Database = newDatabase() end},
}
-- Auctionator has built its database before our addon loads.
Auctionator.Database = newDatabase()
local Database = Auctionator.Database
dofile(path)

local inc = setmetatable({}, {__index = AuctionatorIncrementalScanFrameMixin})
local full = setmetatable({}, {__index = AuctionatorFullScanFrameMixin or {}})
local function ev(e) handler(nil, e, 21) end
local function run() local t = timers; timers = {}; for _, f in ipairs(t) do f() end end
local SHOW, HIDE = "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", "PLAYER_INTERACTION_MANAGER_FRAME_HIDE"

if variant == "missing" then
  npcFaction = nil
  ev(SHOW)
  assert(Database.db == faction, "a disabled addon must not swap")
  assert(msgs[1] and msgs[1]:find("not found"), "a disabled addon must say so")
  print("missing ok")
  return
end

-- faction AH: no swap
ev(SHOW); assert(Database.db == faction); ev(HIDE)
-- neutral: swap, CBOR decoded and stored back
npcFaction = nil; ev(SHOW)
local n = Database.db
assert(n.fromcbor == "CBORBYTES" and AUCTIONATOR_PRICE_DATABASE["PvP Neutral"] == n)

-- 1. summary scan: close while waiting on item data
inc:AddPrices({}, function() Database:ProcessScan({}) end)
ev(HIDE); run(); assert(Database.db == n, "must wait for batch")
now = now + 5; run(); assert(Database.db == n)
batchCallbacks[1](); assert(Database.lastWrite == n, "batch wrote to neutral")
run(); assert(Database.db == n, "must wait for ticker")
ticker.c = true; run(); assert(Database.db == faction, "restored after ticker")

-- 2. full scan: replicate data arrives, close, ProcessScan later
ev(SHOW); full:CacheScanData()
ev(HIDE); now = now + 10; run(); run(); assert(Database.db == n, "must wait for full scan")
Database:ProcessScan({}); assert(Database.lastWrite == n)
run(); assert(Database.db == n); ticker.c = true; run(); assert(Database.db == faction)

-- 3. a batch whose callback never fires expires after the timeout
ev(SHOW); inc:AddPrices({}, function() end)
ev(HIDE); run(); assert(Database.db == n)
now = now + 61; run(); assert(Database.db == faction, "stale batch expires")
ev(SHOW); ev(HIDE); run(); assert(Database.db == faction, "next visit restores at once")

-- 4. a summary scan's ProcessScan doesn't clear a pending full scan
ev(SHOW); full:CacheScanData(); inc:AddPrices({}, function() Database:ProcessScan({}) end)
batchCallbacks[#batchCallbacks](); ticker.c = true
ev(HIDE); run(); assert(Database.db == n, "full scan still pending")
Database:ProcessScan({}); ticker.c = true; run(); assert(Database.db == faction)

-- 5. reopening neutral while a restore is pending: the earlier restore gives up
ev(SHOW); Database:ProcessScan({}); ev(HIDE); ev(SHOW); ticker.c = true; run()
assert(Database.db == n); ev(HIDE); run(); assert(Database.db == faction)

-- 6. a rebuilt database is wrapped too
Auctionator.Variables.InitializeDatabase()
Database = Auctionator.Database
ev(SHOW); full:CacheScanData(); ev(HIDE); run()
assert(Database.db ~= faction, "rebuilt database: waits for full scan")
Database:ProcessScan({}); ticker.c = true; run(); assert(Database.db == faction)

-- 7. tooltips: one line per house with ages; stack prices; unknown; at the neutral AH
faction["7"] = {m = 500, age = 0}
AUCTIONATOR_PRICE_DATABASE["PvP Neutral"]["7"] = {m = 100, age = 3}
local function tip(count)
  tipLines = {}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(tipFrame, {"7"}, "item:7", count)
  return table.concat(tipLines, ";")
end
assert(tip(1) == "  Auction (Alliance)=500  today;  Auction (Booty Bay)=100  3 days", tip(1))
assert(tip(4) == "  Auction (Alliance) x4=2000  today;  Auction (Booty Bay) x4=400  3 days", tip(4))
AUCTIONATOR_PRICE_DATABASE["PvP Neutral"]["7"] = nil
assert(tip(1) == "  Auction (Alliance)=500  today;  Auction (Booty Bay)=unknown  ", tip(1))
AUCTIONATOR_PRICE_DATABASE["PvP Neutral"]["7"] = {m = 100, age = 1}
ev(SHOW)
assert(tip(1) == "  Auction (Alliance)=500  today;  Auction (Booty Bay)=100  1 day", "at the neutral AH: " .. tip(1))
ev(HIDE); run(); run()
-- 8. collector lines from AuctionatorNeutralHouse_Data, above each house line
function time() return 1800000000 end
C_Item = {GetItemInfoInstant = function(link) return tonumber(link:match("item:(%d+)")) end}
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {generated = 1800000000, houses = {
  [110] = {time = 1800000000 - 40 * 60, items = {[7] = {450, 20}}},
  [116] = {time = 1800000000 - 3 * 3600, items = {}},
}}
assert(tip(1) == "garvey.sh=450  40 min;  Auction (Alliance)=500  today;"
  .. "garvey.sh=none listed  3 h;  Auction (Booty Bay)=100  1 day", tip(1))
assert(tip(2) == "garvey.sh=900  40 min;  Auction (Alliance) x2=1000  today;"
  .. "garvey.sh=none listed  3 h;  Auction (Booty Bay) x2=200  1 day", tip(2))
AUCTIONATOR_NEUTRAL_HOUSE_DATA.houses[110].time = 1800000000 - 3 * 86400
assert(tip(1):find("garvey.sh=450  3 days", 1, true), tip(1))
-- gear with a random suffix: each suffix (bonus id) has its own price, and a
-- suffix with no listing is "none listed", not the cheapest other suffix
AUCTIONATOR_NEUTRAL_HOUSE_DATA.houses[110].time = 1800000000 - 40 * 60
AUCTIONATOR_NEUTRAL_HOUSE_DATA.houses[110].items["9849:12761"] = {30000, 1}
AUCTIONATOR_NEUTRAL_HOUSE_DATA.houses[110].items["9849:12719"] = {2400, 4}
local function suffixTip(bonus)
  tipLines = {}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(tipFrame, {"7"},
    "|cff1eff00|Hitem:9849::::::::30:1491:::1:" .. bonus .. "::::::|h[Conjurer's Hood]|h|r", 1)
  return tipLines[1]
end
assert(suffixTip(12761) == "garvey.sh=30000  40 min", suffixTip(12761))
assert(suffixTip(12719) == "garvey.sh=2400  40 min", suffixTip(12719))
assert(suffixTip(12720) == "garvey.sh=none listed  40 min", suffixTip(12720))
AUCTIONATOR_NEUTRAL_HOUSE_DATA = nil

-- AuctionTip from elsewhere (no ShowTipWithPricingDBKey) is left alone
tipLines = {}
Auctionator.Tooltip.AddAuctionTip(tipFrame, 9, "", false)
assert(tipLines[1] == "Auction=9", tipLines[1])

-- 9. a parts table (Auctionator's format for other realms) is decoded,
-- nested parts included, and prices saved beside its parts are merged in
cborParts.P1 = {version = 2, ["1"] = {m = 10, h = {["5"] = 10}}, ["2"] = {m = 20, h = {["4"] = 20}, l = {["4"] = 18}}}
cborParts.P3 = {["3"] = {m = 30, h = {}}}
AUCTIONATOR_PRICE_DATABASE["PvP Neutral"] = {
  "P1", {"P3", serialized = true}, serialized = true,
  ["2"] = {m = 25, h = {["4"] = 19, ["6"] = 25}, l = {["4"] = 17}, a = {["6"] = 3}},
  ["4"] = {m = 40, h = {["6"] = 40}},
}
npcFaction = nil; ev(SHOW)
local p = Database.db
assert(AUCTIONATOR_PRICE_DATABASE["PvP Neutral"] == p, "decoded table stored back")
assert(p.serialized == nil and p[1] == nil and p[2] == nil, "parts dropped")
assert(p.version == 2 and p["1"].m == 10 and p["3"].m == 30 and p["4"].m == 40, "all items present")
assert(p["2"].m == 25, "loose copy's last minimum wins")
assert(p["2"].h["4"] == 20 and p["2"].h["6"] == 25, "daily highs: max of both")
assert(p["2"].l["4"] == 17 and p["2"].a["6"] == 3, "daily lows: min of both")
ev(HIDE); run(); run()

assert(AUCTIONATOR_PRICE_DATABASE["PvP Alliance"] == faction)
for _, m in ipairs(msgs) do assert(not m:find("not found"), m) end
print("all ok")

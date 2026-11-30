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
C_EncodingUtil = {DeserializeCBOR = function(s) return {fromcbor = s, version = 2} end}
function LibStub() return {} end

local msgs = {}
local faction = {version = 2}
AUCTIONATOR_PRICE_DATABASE = {["PvP Alliance"] = faction, ["PvP Neutral"] = "CBORBYTES"}
local ticker
local DB = {}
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
  Config = {Get = function() return false end, Options = {}},
  Utilities = {Message = function(m) msgs[#msgs + 1] = m end},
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

assert(AUCTIONATOR_PRICE_DATABASE["PvP Alliance"] == faction)
for _, m in ipairs(msgs) do assert(not m:find("not found"), m) end
print("all ok")

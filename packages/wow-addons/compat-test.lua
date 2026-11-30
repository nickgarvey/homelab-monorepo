-- Runs AuctionatorNeutralHouse against one Auctionator version's own price
-- database and scan code, under stubs of the WoW API with a simulated clock,
-- and checks every scan's prices land in the right table.
--
--   lua compat-test.lua <Auctionator folder> <AuctionatorNeutralHouse/NeutralHouse.lua>
--
-- Loaded from the Auctionator folder: Source/Database/Mixin.lua,
-- Source_ModernAH/IncrementalScan/Mixins/Frame.lua and
-- Source_ModernAH/FullScan/Mixins/Frame.lua. Exits non-zero on the first
-- failed check, naming it.

local auctionatorDir, companionFile = arg[1], arg[2]
assert(auctionatorDir and companionFile, "usage: compat-test.lua AUCTIONATOR_DIR NEUTRALHOUSE_LUA")

local failures = 0
local function check(cond, what)
  if cond then
    print("ok    " .. what)
  else
    print("FAIL  " .. what)
    failures = failures + 1
  end
end

---------------------------------------------------------------------------
-- Clock, timers and frames

local now = 0
local FRAME = 1 / 60
local timers = {}
local frames = {}

function GetTime() return now end
function time() return 1800000000 + math.floor(now) end
function debugprofilestop() return now * 1000 end

local function schedule(delay, fn, interval)
  local t = {at = now + delay, fn = fn, interval = interval, cancelled = false}
  function t:Cancel() self.cancelled = true end
  function t:IsCancelled() return self.cancelled end
  timers[#timers + 1] = t
  return t
end

C_Timer = {
  After = function(delay, fn) schedule(delay, fn) end,
  NewTicker = function(interval, fn) local t; t = schedule(interval, function() fn(t) end, interval); return t end,
}

local function dispatch(event, ...)
  for _, f in ipairs(frames) do
    if f._events[event] then
      if f._scripts.OnEvent then
        f._scripts.OnEvent(f, event, ...)
      elseif f.OnEvent then
        f:OnEvent(event, ...)
      end
    end
  end
end

local function step()
  now = now + FRAME
  local due = {}
  for _, t in ipairs(timers) do
    if not t.cancelled and t.at <= now then
      due[#due + 1] = t
    end
  end
  for _, t in ipairs(due) do
    if not t.cancelled then
      if t.interval then
        t.at = now + math.max(t.interval, FRAME)
      else
        t.cancelled = true
      end
      t.fn()
    end
  end
  local live = {}
  for _, t in ipairs(timers) do
    if not t.cancelled then live[#live + 1] = t end
  end
  timers = live
  for _, f in ipairs(frames) do
    if f._scripts.OnUpdate then
      f._scripts.OnUpdate(f, FRAME)
    end
  end
end

local function advance(seconds)
  local stop = now + seconds
  while now < stop do step() end
end

function CreateFrame()
  local f = {_events = {}, _scripts = {}}
  function f:RegisterEvent(e) self._events[e] = true end
  function f:UnregisterEvent(e) self._events[e] = nil end
  function f:SetScript(name, fn) self._scripts[name] = fn end
  frames[#frames + 1] = f
  return f
end

FrameUtil = {
  RegisterFrameForEvents = function(f, events) for _, e in ipairs(events) do f._events[e] = true end end,
  UnregisterFrameForEvents = function(f, events) for _, e in ipairs(events) do f._events[e] = nil end end,
}

function Mixin(object, ...)
  for _, mixin in ipairs({...}) do
    for k, v in pairs(mixin) do object[k] = v end
  end
  return object
end
function CreateAndInitFromMixin(mixin, ...)
  local object = Mixin({}, mixin)
  object:Init(...)
  return object
end
function hooksecurefunc(t, name, hook)
  local orig = t[name]
  t[name] = function(...)
    local results = {orig(...)}
    hook(...)
    return unpack(results)
  end
end
function GetKeysArray(t)
  local keys = {}
  for k in pairs(t) do keys[#keys + 1] = k end
  return keys
end
function strsplit(sep, s)
  local out = {}
  for part in (s .. sep):gmatch("(.-)" .. sep:gsub("%p", "%%%0")) do out[#out + 1] = part end
  return unpack(out)
end

---------------------------------------------------------------------------
-- Game state the tests steer

local shiftDown = false
function IsShiftKeyDown() return shiftDown end
local plainColor = {WrapTextInColorCode = function(_, s) return s end}
WHITE_FONT_COLOR, LIGHTBLUE_FONT_COLOR = plainColor, plainColor

local npcFaction = "Alliance"
function UnitFactionGroup(unit)
  if unit == "player" then return "Alliance" end
  return npcFaction
end
function UnitGUID() return "Creature-0-1-2-3-15681-0000000000" end
Enum = {PlayerInteractionType = {Auctioneer = 21}}

local LibCBOR = {
  Serialize = function(_, t) return t end,
  Deserialize = function(_, s) return s end,
}
function LibStub() return LibCBOR end
C_EncodingUtil = nil

setmetatable(_G, {__index = function(_, k)
  if type(k) == "string" and k:match("^AUCTIONATOR_L_") then return k end
end})

-- Browse results and replicate rows the server "sends".
local browseResults = {}
local replicate = {}

-- DBKeyFromItemKey waits on item data; while holding, callbacks queue up.
local holdItemKeys = false
local heldItemKeys = {}

C_AuctionHouse = {
  GetBrowseResults = function() return browseResults end,
  ReplicateItems = function() C_Timer.After(1, function() dispatch("REPLICATE_ITEM_LIST_UPDATE") end) end,
  GetNumReplicateItems = function() return #replicate end,
  GetReplicateItemInfo = function(i)
    local r = replicate[i + 1]
    if not r then return end
    -- [3] count, [10] buyout, [17] item id, [18] has all info
    return nil, nil, r.count, nil, nil, nil, nil, nil, nil, r.buyout, nil, nil, nil, nil, nil, nil, r.id, r.loaded
  end,
  GetReplicateItemLink = function(i) local r = replicate[i + 1]; return r and ("item:" .. r.id) end,
  GetReplicateItemTimeLeft = function() return 4 end,
}
C_Item = {
  DoesItemExistByID = function() return true end,
  GetItemInfo = function() end,
  GetItemInfoInstant = function(link) return tonumber(tostring(link):match("item:(%d+)")) end,
  RequestLoadItemDataByID = function(id)
    C_Timer.After(0.3, function() dispatch("ITEM_DATA_LOAD_RESULT", id, true) end)
  end,
}

local function soon(fn) C_Timer.After(FRAME, fn) end

AUCTIONATOR_PRICE_DATABASE = {["__dbversion"] = 8, ["PvP Alliance"] = {version = 2}}
local factionTable = AUCTIONATOR_PRICE_DATABASE["PvP Alliance"]

local messages = {}
Auctionator = {
  Constants = {IsForever = true, SCAN_DAY_0 = 0, SummaryBatchSize = 500},
  Config = {
    Options = {PRICE_HISTORY_DAYS = "p", NO_PRICE_DATABASE = "n", AUTOSCAN_INTERVAL = "a",
               AUCTION_TOOLTIPS = "at", AUCTION_AGE_TOOLTIPS = "aa", SHIFT_STACK_TOOLTIPS = "ss",
               AUCTION_MEAN_TOOLTIPS = "am"},
    Get = function(o)
      if o == "p" then return 21 elseif o == "a" then return 15 end
      return o == "at" or o == "aa" or o == "ss"
    end,
  },
  Debug = {Message = function() end, IsOn = function() return false end},
  Tooltip = {},
  Locales = {Apply = function(k) return k end},
  Utilities = {
    Message = function(m) messages[#messages + 1] = m end,
    DBKeyFromItemKey = function(itemKey, cb)
      local run = function() cb({tostring(itemKey.itemID)}) end
      if holdItemKeys then heldItemKeys[#heldItemKeys + 1] = run else soon(run) end
    end,
    DBKeyFromLink = function(link, cb) soon(function() cb({link:match("item:(%d+)")}) end) end,
  },
  EventBus = {RegisterSource = function() end, Fire = function() end},
  AH = {HasFullBrowseResults = function() return true end, RequestMoreBrowseResults = function() end,
        SendBrowseQuery = function() end},
  IncrementalScan = {Events = {}},
  FullScan = {Events = {}},
  SavedState = {},
  State = {CurrentRealm = "PvP Alliance"},
  Variables = {},
}

---------------------------------------------------------------------------
-- Load Auctionator's code, build its database, load our addon

local function load(rel)
  local path = auctionatorDir .. "/" .. rel
  local chunk, err = loadfile(path)
  if not chunk then
    print("FAIL  load " .. rel .. ": " .. tostring(err))
    os.exit(1)
  end
  local ok, runErr = pcall(chunk)
  if not ok then
    print("FAIL  run " .. rel .. ": " .. tostring(runErr))
    os.exit(1)
  end
end

load("Source/Database/Mixin.lua")
load("Source_ModernAH/IncrementalScan/Mixins/Frame.lua")
load("Source_ModernAH/FullScan/Mixins/Frame.lua")
load("Source/Utilities/TableKeys.lua")
load("Source/Utilities/IsPetDBKey.lua")
load("Source/Utilities/CreateCountString.lua")
load("Source/Tooltips/Main.lua")

function Auctionator.Variables.InitializeDatabase()
  Auctionator.Database = CreateAndInitFromMixin(Auctionator.DatabaseMixin, factionTable)
end
Auctionator.Variables.InitializeDatabase()

dofile(companionFile)

for _, m in ipairs(messages) do
  check(not m:find("not found"), "our addon hooked Auctionator (" .. m .. ")")
end

-- The scan frames, as Auctionator creates them when the AH first opens.
local function newScanFrame(mixin)
  local f = Mixin(CreateFrame(), mixin)
  f:OnLoad()
  return f
end
local incremental = newScanFrame(AuctionatorIncrementalScanFrameMixin)
local full = newScanFrame(AuctionatorFullScanFrameMixin)

---------------------------------------------------------------------------
-- Helpers

local function neutralTable() return AUCTIONATOR_PRICE_DATABASE["PvP Neutral"] end

local function openAH(faction)
  npcFaction = faction
  dispatch("PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
  dispatch("AUCTION_HOUSE_SHOW")
end
local function closeAH()
  dispatch("AUCTION_HOUSE_CLOSED")
  dispatch("PLAYER_INTERACTION_MANAGER_FRAME_HIDE", 21)
end

local function makeBrowse(from, n, base)
  base = base or 100
  browseResults = {}
  for i = 1, n do
    browseResults[i] = {itemKey = {itemID = from + i}, minPrice = base + i, totalQuantity = 5}
  end
end
local function makeReplicate(from, n)
  replicate = {}
  for i = 1, n do
    replicate[i] = {id = from + i, count = 2, buyout = 200 + 2 * i, loaded = (i % 2 == 0)}
  end
end

-- Counts how many of ids from+1..from+n are in a table.
local function count(t, from, n)
  local c = 0
  if t then
    for i = 1, n do
      if t[tostring(from + i)] then c = c + 1 end
    end
  end
  return c
end

local function usingFaction() return Auctionator.Database.db == factionTable end
local function usingNeutral() return neutralTable() ~= nil and Auctionator.Database.db == neutralTable() end

local function releaseItemKeys()
  holdItemKeys = false
  local held = heldItemKeys
  heldItemKeys = {}
  for _, run in ipairs(held) do run() end
end

---------------------------------------------------------------------------
-- Scenarios

-- 1. Faction house: summary scan stays in the faction table.
openAH("Alliance")
check(usingFaction(), "faction AH: faction table in use")
makeBrowse(10000, 400)
dispatch("AUCTION_HOUSE_BROWSE_RESULTS_UPDATED")
advance(2)
check(count(factionTable, 10000, 400) == 400, "faction AH: summary scan written to faction table")
check(count(neutralTable(), 10000, 400) == 0, "faction AH: nothing written to neutral table")
closeAH(); advance(1)

-- 2. Neutral house: summary scan closed while waiting on item data.
openAH(nil)
check(usingNeutral(), "neutral AH: neutral table in use")
holdItemKeys = true
makeBrowse(20000, 450)
dispatch("AUCTION_HOUSE_BROWSE_RESULTS_UPDATED")
advance(0.5)
closeAH()
advance(5)
check(usingNeutral(), "summary scan pending after close: neutral table kept")
releaseItemKeys()
advance(3)
check(count(neutralTable(), 20000, 450) == 450, "summary scan after close: written to neutral table")
check(count(factionTable, 20000, 450) == 0, "summary scan after close: nothing in faction table")
check(usingFaction(), "summary scan done: faction table back")

-- 3. Neutral house: full scan, closed while its batches are still loading.
openAH(nil)
makeReplicate(30000, 3000)
full:InitiateScan()
advance(1.05) -- replicate data has arrived, batches have started
closeAH()
advance(10)
check(count(factionTable, 30000, 3000) == 0, "full scan closed mid-batch: nothing in faction table")
check(usingFaction(), "full scan closed mid-batch: faction table back")

-- 4. Neutral house: full scan, closed while merging.
advance(16 * 60) -- Auctionator allows one full scan per 15 minutes
openAH(nil)
makeReplicate(40000, 3000)
full:InitiateScan()
local merging = false
for _ = 1, 60 * 30 do
  step()
  if full.inProgress == false and now > 1 then merging = true; break end
end
check(merging, "full scan reached its merge")
closeAH()
advance(10)
check(count(neutralTable(), 40000, 3000) == 3000, "full scan closed mid-merge: written to neutral table")
check(count(factionTable, 40000, 3000) == 0, "full scan closed mid-merge: nothing in faction table")
check(usingFaction(), "full scan closed mid-merge: faction table back")

-- 5. Neutral house reopened while a restore is pending.
openAH(nil)
holdItemKeys = true
makeBrowse(50000, 300)
dispatch("AUCTION_HOUSE_BROWSE_RESULTS_UPDATED")
closeAH(); advance(1)
openAH(nil)
releaseItemKeys(); advance(3)
check(usingNeutral(), "reopened neutral AH: neutral table still in use")
closeAH(); advance(2)
check(count(neutralTable(), 50000, 300) == 300, "reopened neutral AH: written to neutral table")
check(usingFaction(), "reopened neutral AH: faction table back after close")

-- 6. A rebuilt database (as /auctionator database commands do) is still wrapped.
Auctionator.Variables.InitializeDatabase()
openAH(nil)
holdItemKeys = true
makeBrowse(60000, 300)
dispatch("AUCTION_HOUSE_BROWSE_RESULTS_UPDATED")
closeAH(); advance(2)
check(usingNeutral(), "rebuilt database: neutral table kept while scan pends")
releaseItemKeys(); advance(3)
check(count(neutralTable(), 60000, 300) == 300 and count(factionTable, 60000, 300) == 0,
  "rebuilt database: written to neutral table only")
check(usingFaction(), "rebuilt database: faction table back")

-- 7. Tooltips: one Auction line per house, through Auctionator's own tooltip code.
Auctionator.Utilities.CreatePaddedMoneyString = function(amount) return tostring(amount) end
-- Item info loaded, tradeable, no vendor or disenchant price.
C_Item.GetItemInfo = function(link) return "item", link end
Auctionator.Constants.ITEM_INFO = {SELL_PRICE = 11, BIND_TYPE = 14}
Auctionator.Utilities.IsBound = function() return false end
Auctionator.Utilities.IsVendorable = function() return false end
Auctionator.Enchant = {DisenchantStatus = function() end, GetDisenchantAuctionPrice = function() end}
-- 20001..20005 are already in the neutral table at 101..105; scan them at the
-- faction house at 501..505.
openAH("Alliance")
makeBrowse(20000, 5, 500)
dispatch("AUCTION_HOUSE_BROWSE_RESULTS_UPDATED")
advance(2)
closeAH(); advance(1)

local function tooltip(id, itemCount)
  local lines = {}
  local frame = {AddDoubleLine = function(_, l, r) lines[#lines + 1] = {l, r} end,
                 AddLine = function(_, l) lines[#lines + 1] = {l, ""} end}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(frame, {tostring(id)}, "item:" .. id, itemCount)
  return lines
end
local function line(lines, left)
  for _, l in ipairs(lines) do
    if l[1] == left then return l[2] end
  end
end
local function hasPlain(lines)
  for _, l in ipairs(lines) do
    if l[1] == "AUCTION" or l[1] == "AUCTIONATOR_L_AUCTION_AGE" then return true end
  end
  return false
end

local t = tooltip(20001, 1)
check(line(t, "AUCTION (Alliance)") == "501  today", "tooltip: Alliance line (" .. tostring((line(t, "AUCTION (Alliance)"))) .. ")")
check(line(t, "AUCTION (Booty Bay)") == "101  today", "tooltip: Booty Bay line (" .. tostring((line(t, "AUCTION (Booty Bay)"))) .. ")")
check(not hasPlain(t), "tooltip: no plain Auction or Auction Age line")

t = tooltip(10001, 1)
check(line(t, "AUCTION (Alliance)") == "101  today", "tooltip: item only at the faction house")
check(line(t, "AUCTION (Booty Bay)") == "UNKNOWN  ", "tooltip: unknown at Booty Bay")

shiftDown = true
t = tooltip(20001, 5)
check(line(t, "AUCTION (Alliance) x5") == "2505  today", "tooltip: shift shows stack price (Alliance)")
check(line(t, "AUCTION (Booty Bay) x5") == "505  today", "tooltip: shift shows stack price (Booty Bay)")
shiftDown = false

openAH(nil)
t = tooltip(20001, 1)
check(line(t, "AUCTION (Alliance)") == "501  today" and line(t, "AUCTION (Booty Bay)") == "101  today",
  "tooltip at the neutral AH: lines still match their houses")
closeAH(); advance(1)

-- 8. With the collector's data addon: a collector line under each house line.
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {generated = time(), houses = {
  [110] = {time = time() - 40 * 60, items = {[20001] = {480, 9}}},
  [116] = {time = time() - 3 * 3600, items = {}},
}}
t = tooltip(20001, 1)
local order = {}
for _, l in ipairs(t) do order[#order + 1] = l[1] .. "=" .. l[2] end
check(table.concat(order, ";") == "AUCTION (Alliance)=501  today;  collector=480  40 min;"
  .. "AUCTION (Booty Bay)=101  today;  collector=none listed  3 h",
  "tooltip with collector data: four lines (" .. table.concat(order, ";") .. ")")
check(not hasPlain(t), "tooltip with collector data: no plain Auction or Auction Age line")
AUCTIONATOR_NEUTRAL_HOUSE_DATA = nil

check(AUCTIONATOR_PRICE_DATABASE["PvP Alliance"] == factionTable, "faction table never replaced")

if failures > 0 then
  print(failures .. " check(s) failed")
  os.exit(1)
end
print("all checks passed")

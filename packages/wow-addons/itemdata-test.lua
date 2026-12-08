-- Unit test of AuctionatorNeutralHouse's ItemData.lua against a fake game
-- client, for the flake check.
--
--   lua itemdata-test.lua <AuctionatorNeutralHouse/ItemData.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local frames, messages, clock, build, wall, timers, replicateIDs
local loaded, requested, neverLoads, replicate, answers, maxOut, out, rejects

-- item id -> GetItemInfo values; class 4 = armor, 7 = trade goods.
local ITEMS = {
  [9756] = {name = "Nomad Trousers", quality = 2, ilvl = 14, req = 9, equip = "INVTYPE_LEGS", sell = 54, class = 4, subclass = 1, bind = 2},
  [10331] = {name = "Scarlet Gauntlets", quality = 3, ilvl = 38, req = 33, equip = "INVTYPE_HAND", sell = 3403, class = 4, subclass = 3, bind = 2},
  [2589] = {name = "Linen Cloth", quality = 1, ilvl = 5, req = 0, equip = "", sell = 13, class = 7, subclass = 5, bind = 0, stack = 20},
  [99999] = {name = "Never Loads", quality = 1, ilvl = 1, req = 0, equip = "", sell = 1, class = 4, subclass = 1, bind = 0},
}
local SUFFIX = {[12719] = {name = "of the Whale", stats = {ITEM_MOD_STAMINA_SHORT = 3, ITEM_MOD_SPIRIT_SHORT = 3}}}

local function LinkParts(link)
  local id = tonumber(link:match("item:(%d+)"))
  local bonus = tonumber(link:match("item:%d+::::::::%d*:%d*:[^:]*:[^:]*:1:(%d+)"))
  return id, bonus
end

-- A replicate row's link: the item with at most one bonus id.
local function Link(id, bonus)
  if bonus then
    return string.format("|cnIQ2:|Hitem:%d::::::::24:1490:::1:%d::::::|h[x]|h|r", id, bonus)
  end
  return string.format("|cnIQ1:|Hitem:%d::::::::1:1491:::::::::|h[x]|h|r", id)
end

local function Reset()
  frames, messages, clock, build, wall = {}, {}, 100, "1.16.0.64000", 1800000000
  loaded, requested, neverLoads, replicate, answers, maxOut, out, rejects = {}, {}, {[99999] = true}, {}, {}, 0, {}, {}
  function CreateFrame()
    local f = {events = {}, scripts = {}}
    function f:RegisterEvent(e) self.events[e] = true end
    function f:SetScript(name, fn) self.scripts[name] = fn end
    table.insert(frames, f)
    return f
  end
  function GetTime() return clock end
  time = function() return wall + math.floor(clock) end
  date = os.date
  function GetBuildInfo() return build:match("^(%d+%.%d+%.%d+)%.(%d+)$") end
  C_Item = {
    GetItemInfo = function(x)
      local id, bonus = x, nil
      -- Like the game client: a bare "item:<id>" string is not accepted.
      if type(x) == "string" and x:match("^item:%d+$") then return nil end
      if type(x) == "string" then id, bonus = LinkParts(x) end
      local it = ITEMS[id]
      if not it or not loaded[id] then return nil end
      local name = it.name .. (bonus and SUFFIX[bonus] and (" " .. SUFFIX[bonus].name) or "")
      local link = type(x) == "string" and x or ("item:" .. id)
      return name, link, it.quality, it.ilvl, it.req, "", "", it.stack or 1, it.equip, 0, it.sell, it.class, it.subclass, it.bind
    end,
    GetItemStats = function(link)
      local _, bonus = LinkParts(link)
      return bonus and SUFFIX[bonus] and SUFFIX[bonus].stats or {ITEM_MOD_STAMINA_SHORT = 1}
    end,
    RequestLoadItemDataByID = function(id)
      requested[id] = (requested[id] or 0) + 1
      out[id] = true
      local n = 0
      for _ in pairs(out) do n = n + 1 end
      if n > maxOut then maxOut = n end
      if not neverLoads[id] then table.insert(answers, id) end
    end,
    DoesItemExistByID = function(id) return ITEMS[id] ~= nil end,
  }
  C_TooltipInfo = {GetHyperlink = function(link)
    local id, bonus = LinkParts(link)
    return {lines = {
      {leftText = ITEMS[id].name .. (bonus and (" " .. SUFFIX[bonus].name) or "")},
      {leftText = "Legs", rightText = "Cloth"},
      {leftText = ""},
    }}
  end}
  C_AuctionHouse = {
    GetNumReplicateItems = function() return #replicate end,
    GetReplicateItemLink = function(i) return replicate[i + 1] end,
    GetNumItemSearchResults = function() return 0 end,
    GetReplicateItemInfo = function(i)
      local t = {}
      t[17] = replicateIDs[i + 1]
      return unpack(t, 1, 17)
    end,
  }
  timers, replicateIDs = {}, {}
  C_Timer = {After = function(sec, fn) table.insert(timers, {clock + sec, fn}) end}
  AUCTIONATOR_NEUTRAL_HOUSE_DATA = nil
  Auctionator = {Constants = {IsForever = true}, SavedState = {}, Utilities = {Message = function(m) table.insert(messages, m) end}}
end

local function Fire(event, ...)
  for _, f in ipairs(frames) do
    if f.events[event] and f.scripts.OnEvent then f.scripts.OnEvent(f, event, ...) end
  end
end

-- A full scan run by another addon: its rows arrive, the event fires.
local function Scan(rows)
  replicate = rows
  Fire("REPLICATE_ITEM_LIST_UPDATE")
end

-- Run every OnUpdate for n frames, advancing the clock by dt each.
local function Frames(n, dt)
  for _ = 1, n do
    clock = clock + (dt or 0.02)
    local now = answers
    answers = {}
    for _, id in ipairs(now) do
      out[id] = nil
      if rejects[id] then
        Fire("ITEM_DATA_LOAD_RESULT", id, false)
      else
        loaded[id] = true
        Fire("ITEM_DATA_LOAD_RESULT", id, true)
      end
    end
    local due = {}
    for i = #timers, 1, -1 do
      if timers[i][1] <= clock then
        table.insert(due, timers[i][2])
        table.remove(timers, i)
      end
    end
    for _, fn in ipairs(due) do fn() end
    for _, f in ipairs(frames) do
      if f.scripts.OnUpdate then f.scripts.OnUpdate(f, dt or 0.02) end
    end
  end
end

local function Idle()
  for _, f in ipairs(frames) do
    if f.scripts.OnUpdate then return false end
  end
  return true
end

local function Count(t) local n = 0 for _ in pairs(t or {}) do n = n + 1 end return n end
local function Last(pattern)
  for i = #messages, 1, -1 do
    if messages[i]:find(pattern, 1, true) then return messages[i] end
  end
end

-- 1. A full scan: gear with and without a suffix, a non-gear item, an item
-- the server never answers, and a duplicate row.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
dofile(path)
loaded[10331] = true -- already in the client's cache
Fire("PLAYER_LOGIN")
local rows1 = {Link(9756, 12719), Link(10331), Link(2589), Link(99999), Link(9756, 12719)}
Scan(rows1)
Frames(800, 0.05)
local store = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(Idle(), "the worker stops when the queue is empty")
check(store.build == "1.16.0.64000" and store.dataVersion == 3, "build and data version recorded")
local scarlet = store.items[10331]
check(scarlet and scarlet.sell == 3403 and scarlet.req == 33 and scarlet.class == 4, "cached item recorded with its sell price")
check(store.sells[10331] == 3403, "sell price kept in sells too")
local v = store.variants["10331:"]
check(v and v.name == "Scarlet Gauntlets" and v.stats.ITEM_MOD_STAMINA_SHORT == 1, "unsuffixed gear variant with stats")
local whale = store.variants["9756:12719"]
check(whale and whale.name == "Nomad Trousers of the Whale" and whale.stats.ITEM_MOD_SPIRIT_SHORT == 3,
  "suffixed variant keyed item:bonus, with name and stats")
check(whale and whale.lines[1] == "Nomad Trousers of the Whale" and whale.lines[2] == "Legs\tCloth" and #whale.lines == 2,
  "tooltip lines, left\\tright, blanks dropped")
check(store.items[9756] and store.items[9756].name == "Nomad Trousers", "plain item keeps the unsuffixed name")
check(store.items[2589] and store.items[2589].sell == 13 and store.variants["2589:"] == nil, "non-gear: item only, no variant")
check(store.items[2589].stack == 20 and store.items[10331].stack == 1, "stack sizes recorded")
check(store.failed["99999:"] == 30 and store.items[99999] == nil, "unanswered item given up after 30 s: " .. tostring(store.failed["99999:"]))
check(requested[99999] >= 60 and requested[99999] <= 80, "re-asked every 0.4 s meanwhile: " .. tostring(requested[99999]))
check(Last("scanned 5 auctions; 3 new items, 2 new gear variants, 1 failed") ~= nil, "scan summary: " .. tostring(messages[#messages]))
check(store.scannedBuild == "1.16.0.64000", "scan recorded for this build")
check(Auctionator.SavedState.TimeOfLastReplicateScan == nil, "Auctionator's scan clock left alone")

-- 2. After a /reload, known and failed items are not looked up again.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
dofile(path)
Fire("PLAYER_LOGIN")
Scan(rows1)
Frames(10)
check(next(requested) == nil and Idle(), "nothing requested again after a reload")

-- 3. An item the server says loaded but whose link never gets info is given
-- up after 30 s, not asked for without end.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
ITEMS[70001] = {name = "Ghost", quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 5, class = 4, subclass = 1, bind = 2}
dofile(path)
local getInfo = C_Item.GetItemInfo
C_Item.GetItemInfo = function(x) if x == 70001 then return nil end return getInfo(x) end
Fire("PLAYER_LOGIN")
Scan({"item:70001"})
Frames(400, 0.1)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.failed["70001:"] ~= nil and Idle(), "loaded-but-empty item given up, then idle")

-- 4. Unknown ids fail without a request; a failed answer ends an item at once.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
ITEMS[70002] = {name = "Rejected", quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 5, class = 4, subclass = 1, bind = 2}
rejects[70002] = true
dofile(path)
Fire("PLAYER_LOGIN")
Scan({Link(209690), Link(70002)})
Frames(5)
local d = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(requested[209690] == nil and d.failed["209690:"] ~= nil, "unknown id: no request, failed")
check(requested[70002] == 1 and d.failed["70002:"] ~= nil, "server-rejected id: one request, failed")

-- 5. Server side: one request per id however many suffixes wait on it, at
-- most 100 out, and cached items are not held up behind uncached ones.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
local rows = {}
for b = 12718, 12722 do SUFFIX[b] = SUFFIX[b] or {name = "of S" .. b, stats = {ITEM_MOD_STAMINA_SHORT = b - 12717}} end
for i = 1, 150 do
  ITEMS[60000 + i] = {name = "Gear " .. i, quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 100 + i, class = 4, subclass = 1, bind = 2}
  neverLoads[60000 + i] = i > 120 -- slow ones keep their slot a while
  for b = 12718, 12722 do rows[#rows + 1] = Link(60000 + i, b) end
end
rows[#rows + 1] = Link(2589)
dofile(path)
loaded[2589] = true
Fire("PLAYER_LOGIN")
Scan(rows)
Frames(6)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[2589] ~= nil, "a cached item behind 750 uncached links is recorded early")
Frames(1000, 0.05)
local once = true
for i = 1, 120 do if requested[60000 + i] ~= 1 then once = false end end
check(once, "each answered item id requested exactly once, whatever its suffix count")
check(maxOut <= 100, "at most 100 ids out at once: " .. maxOut)
check(Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants) == 600, "all 600 answered suffix variants recorded: "
  .. Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants))
check(Idle(), "idle when done")

-- 6. The rows of a full scan are read once despite the game's repeated
-- events, and the missing report follows the summary.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
dofile(path)
Fire("PLAYER_LOGIN")
loaded[9756], loaded[10331], loaded[2589] = true, true, true
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {[110] = {items = {[9756] = {1, 1}, [2589] = {1, 1}, [4242] = {1, 1}}},
  [116] = {items = {[10331] = {1, 1}}}}}
local readCalls = 0
local getLink = C_AuctionHouse.GetReplicateItemLink
C_AuctionHouse.GetReplicateItemLink = function(i) readCalls = readCalls + 1 return getLink(i) end
Scan({Link(9756, 12719), Link(9756, 12719), Link(10331), Link(2589)})
for _ = 1, 50 do Fire("REPLICATE_ITEM_LIST_UPDATE") end
Frames(10)
for _ = 1, 50 do Fire("REPLICATE_ITEM_LIST_UPDATE") end
Frames(2)
check(readCalls == 4, "rows read once despite 100 repeated events: " .. readCalls)
local sd = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(sd.variants["9756:12719"] ~= nil and sd.variants["10331:"] ~= nil and sd.items[2589] ~= nil, "scan rows recorded")
check(Last("scanned 4 auctions; 3 new items, 2 new gear variants, 0 failed") ~= nil, "scan summary: " .. tostring(Last("scanned")))
check(Last("1 of 4 items listed on Alliance and Booty Bay have no data yet") ~= nil
  and Last("Homelab tab") ~= nil, "missing report after the scan: " .. tostring(Last("listed on")))
check(sd.missing and sd.missing.count == 1 and sd.missing.total == 4 and sd.missing.ids == nil, "missing counts saved")
check(sd.scannedBuild == "1.16.0.64000", "scan recorded for this build")

-- 7. Next login on the same build: the missing report is shown.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = sd
dofile(path)
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {[110] = {items = {[9756] = {1, 1}, [2589] = {1, 1}}}}}
Fire("PLAYER_LOGIN")
check(Last("all 2 items listed on Alliance and Booty Bay have data") ~= nil, "missing report at login")

-- 8. A new game build starts over.
Reset()
build = "1.16.1.65000"
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = sd
dofile(path)
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {[110] = {items = {[9756] = {1, 1}}}}}
Fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[9756] == nil and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.scannedBuild == nil
  and Last("1 of 1 items listed") ~= nil, "new build: data started over")
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.sells[9756] == 54 and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.sells[2589] == 13,
  "new build: sell prices kept")

-- 8b. Data saved without sells (on this build) has them filled from its items.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {build = build, items = {[2589] = {name = "Linen Cloth", sell = 13}},
  variants = {}, failed = {}, dataVersion = 3}
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {[110] = {items = {[2589] = {1, 1}}}}}
dofile(path)
Fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[2589] ~= nil and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.sells[2589] == 13,
  "data without sells: filled from its items")

-- 9. A replicate row with no link yet: its item is loaded by id, and the
-- row's link is read again later, so its suffix variant is recorded.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
dofile(path)
Fire("PLAYER_LOGIN")
local lateLink = Link(9756, 12720)
replicateIDs = {9756, 2589}
C_AuctionHouse.GetNumReplicateItems = function() return 2 end
loaded[2589] = true
Scan({nil, Link(2589)})
Frames(5)
local ll = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(ll.items[9756] ~= nil and ll.variants["9756:12720"] == nil, "link-less row: item loaded by id first")
replicate[1] = lateLink
Frames(60, 0.1)
check(ll.variants["9756:12720"] ~= nil, "its link read again later and the suffix variant recorded")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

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

local frames, messages, clock, build
local loaded, requested, neverLoads, replicate, answers, maxOut, out, rejects

-- item id -> GetItemInfo values; class 4 = armor, 7 = trade goods.
local ITEMS = {
  [9756] = {name = "Nomad Trousers", quality = 2, ilvl = 14, req = 9, equip = "INVTYPE_LEGS", sell = 54, class = 4, subclass = 1, bind = 2},
  [10331] = {name = "Scarlet Gauntlets", quality = 3, ilvl = 38, req = 33, equip = "INVTYPE_HAND", sell = 3403, class = 4, subclass = 3, bind = 2},
  [2589] = {name = "Linen Cloth", quality = 1, ilvl = 5, req = 0, equip = "", sell = 13, class = 7, subclass = 5, bind = 0},
  [99999] = {name = "Never Loads", quality = 1, ilvl = 1, req = 0, equip = "", sell = 1, class = 4, subclass = 1, bind = 0},
}
local SUFFIX = {[12719] = {name = "of the Whale", stats = {ITEM_MOD_STAMINA_SHORT = 3, ITEM_MOD_SPIRIT_SHORT = 3}}}

local function LinkParts(link)
  local id = tonumber(link:match("item:(%d+)"))
  local bonus = tonumber(link:match("item:%d+::::::::%d*:%d*:[^:]*:[^:]*:1:(%d+)"))
  return id, bonus
end

local function Reset()
  frames, messages, clock, build = {}, {}, 100, "1.16.0.64000"
  loaded, requested, neverLoads, replicate, answers, maxOut, out, rejects = {}, {}, {[99999] = true}, {}, {}, 0, {}, {}
  function CreateFrame()
    local f = {events = {}, scripts = {}}
    function f:RegisterEvent(e) self.events[e] = true end
    function f:SetScript(name, fn) self.scripts[name] = fn end
    table.insert(frames, f)
    return f
  end
  function GetTime() return clock end
  time = os.time
  function GetBuildInfo() return build:match("^(%d+%.%d+%.%d+)%.(%d+)$") end
  function UnitLevel() return 30 end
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
      return name, link, it.quality, it.ilvl, it.req, "", "", 1, it.equip, 0, it.sell, it.class, it.subclass, it.bind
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
  }
  Auctionator = {Constants = {IsForever = true}, Utilities = {Message = function(m) table.insert(messages, m) end}}
end

local function Fire(event, ...)
  for _, f in ipairs(frames) do
    if f.events[event] and f.scripts.OnEvent then f.scripts.OnEvent(f, event, ...) end
  end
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

-- 1. A request list: gear with and without a suffix, a non-gear item, and an
-- item the server never loads.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 1, items = {{9756, 12719}, {10331, 0}, {2589, 0}, {99999, 0}, {9756, 12719}}}
dofile(path)
loaded[10331] = true -- already in the client's cache
Fire("PLAYER_LOGIN")
check(messages[1] and messages[1]:find("looking up 4 requested items", 1, true) ~= nil,
  "login: 4 distinct requests queued: " .. tostring(messages[1]))
Frames(600, 0.05)
local store = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(Idle(), "the worker stops when the queue is empty")
check(store.build == "1.16.0.64000", "build recorded")
local scarlet = store.items[10331]
check(scarlet and scarlet.sell == 3403 and scarlet.req == 33 and scarlet.class == 4, "cached item recorded with its sell price")
local v = store.variants["10331:"]
check(v and v.name == "Scarlet Gauntlets" and v.stats.ITEM_MOD_STAMINA_SHORT == 1, "unsuffixed gear variant with stats")
local whale = store.variants["9756:12719"]
check(whale and whale.name == "Nomad Trousers of the Whale", "suffixed variant keyed item:bonus, with the suffixed name")
check(whale and whale.stats.ITEM_MOD_SPIRIT_SHORT == 3, "suffix stats from GetItemStats")
check(whale and whale.lines[1] == "Nomad Trousers of the Whale" and whale.lines[2] == "Legs\tCloth" and #whale.lines == 2,
  "tooltip lines, left\\tright, blanks dropped")
check(store.items[9756] and store.items[9756].name == "Nomad Trousers", "plain item keeps the unsuffixed name")
check(requested[9756] and requested[9756] >= 1, "an uncached item was requested from the server")
check(store.items[2589] and store.items[2589].sell == 13 and store.variants["2589:"] == nil, "non-gear: item only, no variant")
check(store.failed["99999:"] == 5 and store.items[99999] == nil, "never-loading item marked failed after its tries")
check(requested[99999] == 5, "it was requested 5 times: " .. tostring(requested[99999]))
check(messages[#messages]:find("request list done; 3 items, 2 gear variants recorded, 1 failed", 1, true) ~= nil,
  "done message: " .. tostring(messages[#messages]))
local progress = 0
for _, m in ipairs(messages) do
  if m:find("requested items done;", 1, true) then progress = progress + 1 end
end
check(progress >= 2 and progress <= 3, "a progress line every 10 s while it ran (" .. progress .. ")")
local last
for _, m in ipairs(messages) do if m:find("requested items done;", 1, true) then last = m end end
check(last and last:find("failed: 0 unknown id, 0 by the server, 0 out of tries", 1, true) ~= nil
  or last and last:find("failed: 0 unknown id, 0 by the server, 1 out of tries", 1, true) ~= nil,
  "progress line carries failures by reason: " .. tostring(last))
local run = store.runs and store.runs[#store.runs]
check(run ~= nil and run.requested == 4 and run.recorded == 3, "run: 4 requested, 3 recorded")
check(run and run.requests == 7 and run.rerequests == 4 and run.timeouts == 5,
  "run: 7 requests (4 repeats of the silent item), 5 timeouts: " .. tostring(run and run.requests) .. "/"
  .. tostring(run and run.rerequests) .. "/" .. tostring(run and run.timeouts))
check(run and run.answersOk == 2 and run.failed.tries == 1, "run: 2 answers, 1 failed on tries")
local answered = 0
for _, n in ipairs(run and run.latency or {}) do answered = answered + n end
check(answered == 2 and run.latency[1] == 2, "answer times in the histogram (next frame: under 0.1 s)")
check(run and #run.timeline >= 3 and run.finished ~= nil and run.seconds ~= nil,
  "timeline rows every 10 s, and the run's end: " .. tostring(run and #run.timeline))

-- 2. After a /reload, known and failed items are not looked up again.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
dofile(path)
Fire("PLAYER_LOGIN")
check(#messages == 0 and Idle(), "nothing requested again after a reload")

-- 3. A full scan: each distinct link once; a new suffix of a known item is new.
replicate = {
  "|cnIQ2:|Hitem:9756::::::::24:1490:::1:12719::::::|h[Nomad Trousers of the Whale]|h|r",
  "|cnIQ2:|Hitem:9756::::::::24:1490:::1:12719::::::|h[Nomad Trousers of the Whale]|h|r",
  "|cnIQ2:|Hitem:9756::::::::24:1490:::1:12720::::::|h[Nomad Trousers of the Owl]|h|r",
  "|cnIQ3:|Hitem:10331::::::::1:1491::1::1:28:5247:::::|h[Scarlet Gauntlets]|h|r",
}
SUFFIX[12720] = {name = "of the Owl", stats = {ITEM_MOD_INTELLECT_SHORT = 3}}
loaded[9756] = true
Fire("REPLICATE_ITEM_LIST_UPDATE")
Frames(20)
check(store.variants["9756:12720"] and store.variants["9756:12720"].stats.ITEM_MOD_INTELLECT_SHORT == 3,
  "full scan: new suffix recorded")
check(store.variants["10331:"] ~= nil and store.variants["10331:1"] == nil,
  "modifiers after the bonus count are not read as bonus ids")
check(Idle(), "idle after the scan")

-- 4. A new game build starts over.
Reset()
build = "1.16.1.65000"
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 2, items = {{2589, 0}}}
dofile(path)
loaded[2589] = true
Fire("PLAYER_LOGIN")
Frames(5)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.build == "1.16.1.65000" and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[9756] == nil
  and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[2589] ~= nil, "new build: data started over")

-- 5. Local lookups: 200 a frame for cached items.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
local many = {}
for i = 1, 300 do
  ITEMS[50000 + i] = {name = "Thing " .. i, quality = 1, ilvl = 1, req = 0, equip = "", sell = i, class = 7, subclass = 0, bind = 0}
  many[i] = {50000 + i, 0}
end
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 3, items = many}
dofile(path)
for i = 1, 300 do loaded[50000 + i] = true end
Fire("PLAYER_LOGIN")
Frames(1)
local function Count(t) local n = 0 for _ in pairs(t) do n = n + 1 end return n end
check(Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items) == 200, "200 lookups in the first frame")
Frames(1)
check(Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items) == 300 and Idle(), "all 300 after 2 frames, then idle")

-- 6. Server side: one request per item id, many out at once, and
-- cached items are not held up behind uncached ones.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
local reqs = {}
for i = 1, 60 do
  ITEMS[60000 + i] = {name = "Gear " .. i, quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 100 + i, class = 4, subclass = 1, bind = 2}
  for b = 12718, 12722 do reqs[#reqs + 1] = {60000 + i, b} end
end
for b = 12718, 12722 do SUFFIX[b] = SUFFIX[b] or {name = "of S" .. b, stats = {ITEM_MOD_STAMINA_SHORT = b - 12717}} end
reqs[#reqs + 1] = {2589, 0}
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 4, items = reqs}
dofile(path)
loaded[2589] = true
Fire("PLAYER_LOGIN")
Frames(2)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[2589] ~= nil and Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants) < 300,
  "a cached item behind 300 uncached links is recorded while they wait")
Frames(30)
local once = true
for i = 1, 60 do if requested[60000 + i] ~= 1 then once = false end end
check(once, "each uncached item id requested exactly once, whatever its suffix count")
check(maxOut > 20 and maxOut <= 60, "more than the old cap of 20 out at once: " .. maxOut)
check(Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants) == 300, "all 300 suffix variants recorded: "
  .. Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants))
check(Idle(), "idle when done")

-- 7. The server says an item loaded, but its link never gets info: it is
-- asked for at most 5 times in all, then marked failed.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
ITEMS[70001] = {name = "Ghost", quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 5, class = 4, subclass = 1, bind = 2}
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 5, items = {{70001, 0}}}
dofile(path)
local getInfo = C_Item.GetItemInfo
C_Item.GetItemInfo = function(x) if x == "item:70001" or x == 70001 then return nil end return getInfo(x) end
Fire("PLAYER_LOGIN")
Frames(200, 0.1)
check(requested[70001] == 5, "loaded-but-empty item asked for 5 times in all, got " .. tostring(requested[70001]))
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.failed["70001:"] == 5 and Idle(), "then marked failed, and idle")

-- 8. An id the client does not know is failed without a request; one the
-- server reports failed is failed after its one request.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
ITEMS[70002] = {name = "Rejected", quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 5, class = 4, subclass = 1, bind = 2}
rejects[70002] = true
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 6, items = {{209690, 0}, {70002, 0}}}
dofile(path)
Fire("PLAYER_LOGIN")
Frames(5)
local d = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(requested[209690] == nil and d.failed["209690:"] == 0, "unknown id: no request, failed")
check(requested[70002] == 1 and d.failed["70002:"] == 1, "server-rejected id: one request, failed")
check(Idle(), "idle within 5 frames")
local r8 = d.runs[#d.runs]
check(r8.failed.unknown == 1 and r8.failed.server == 1 and r8.answersFailed == 1, "run: failures by reason")

-- 9. The cap: 600 items the server is slow to answer, at most 500 out.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
local slow = {}
for i = 1, 600 do
  ITEMS[80000 + i] = {name = "Slow " .. i, quality = 1, ilvl = 1, req = 0, equip = "", sell = 1, class = 7, subclass = 0, bind = 0}
  neverLoads[80000 + i] = true
  slow[i] = {80000 + i, 0}
end
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 7, items = slow}
dofile(path)
Fire("PLAYER_LOGIN")
Frames(5)
check(maxOut == 500, "at most 500 requests out at once: " .. maxOut)

-- 10. Failures saved under an older data version are cleared once, so they
-- are tried again.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = {build = "1.16.0.64000", items = {}, variants = {}, failed = {["2589:"] = 5}}
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 8, items = {{2589, 0}}}
dofile(path)
loaded[2589] = true
Fire("PLAYER_LOGIN")
Frames(3)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[2589] ~= nil and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.failed["2589:"] == nil
  and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.dataVersion == 2, "old failures cleared and retried")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

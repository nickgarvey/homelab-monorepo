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

local frames, messages, clock, build, wall, popups, replicateCalls, timers, replicateIDs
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
  frames, messages, clock, build, wall, popups, replicateCalls = {}, {}, 100, "1.16.0.64000", 1800000000, {}, 0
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
    ReplicateItems = function() replicateCalls = replicateCalls + 1 end,
    GetReplicateItemInfo = function(i)
      local t = {}
      t[17] = replicateIDs[i + 1]
      return unpack(t, 1, 17)
    end,
  }
  timers, replicateIDs = {}, {}
  C_Timer = {After = function(sec, fn) table.insert(timers, {clock + sec, fn}) end}
  StaticPopupDialogs = {}
  StaticPopup_Show = function(name) table.insert(popups, name) end
  SlashCmdList = {}
  AUCTIONATOR_NEUTRAL_HOUSE_DATA = nil
  Auctionator = {Constants = {IsForever = true}, SavedState = {}, Utilities = {Message = function(m) table.insert(messages, m) end}}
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
local function Slash(msg) SlashCmdList.AUCTIONATORNEUTRALHOUSE(msg) end

-- 1. A request list: gear with and without a suffix, a non-gear item, and an
-- item the server never answers.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 1, items = {{9756, 12719}, {10331, 0}, {2589, 0}, {99999, 0}, {9756, 12719}}}
dofile(path)
loaded[10331] = true -- already in the client's cache
Fire("PLAYER_LOGIN")
check(Last("looking up 4 requested items") ~= nil, "login: 4 distinct requests queued")
Frames(800, 0.05)
local store = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(Idle(), "the worker stops when the queue is empty")
check(store.build == "1.16.0.64000" and store.dataVersion == 3, "build and data version recorded")
local scarlet = store.items[10331]
check(scarlet and scarlet.sell == 3403 and scarlet.req == 33 and scarlet.class == 4, "cached item recorded with its sell price")
local v = store.variants["10331:"]
check(v and v.name == "Scarlet Gauntlets" and v.stats.ITEM_MOD_STAMINA_SHORT == 1, "unsuffixed gear variant with stats")
local whale = store.variants["9756:12719"]
check(whale and whale.name == "Nomad Trousers of the Whale" and whale.stats.ITEM_MOD_SPIRIT_SHORT == 3,
  "suffixed variant keyed item:bonus, with name and stats")
check(whale and whale.lines[1] == "Nomad Trousers of the Whale" and whale.lines[2] == "Legs\tCloth" and #whale.lines == 2,
  "tooltip lines, left\\tright, blanks dropped")
check(store.items[9756] and store.items[9756].name == "Nomad Trousers", "plain item keeps the unsuffixed name")
check(store.items[2589] and store.items[2589].sell == 13 and store.variants["2589:"] == nil, "non-gear: item only, no variant")
check(store.failed["99999:"] == 30 and store.items[99999] == nil, "unanswered item given up after 30 s: " .. tostring(store.failed["99999:"]))
check(requested[99999] >= 60 and requested[99999] <= 80, "re-asked every 0.4 s meanwhile: " .. tostring(requested[99999]))
check(Last("request list done; 3 new items, 2 new gear variants, 1 failed") ~= nil, "done message: " .. tostring(messages[#messages]))
local progress = 0
for _, m in ipairs(messages) do if m:find("requested items done;", 1, true) then progress = progress + 1 end end
check(progress >= 2 and progress <= 4, "a progress line every 10 s (" .. progress .. ")")
check(Last("failed: 0 unknown id, 0 by the server, 0 timed out") ~= nil, "progress line carries failures by reason")
local run = store.runs[#store.runs]
check(run.requested == 4 and run.recorded == 3 and run.failed.timeout == 1 and run.answersOk == 2, "run counters")
check(run.latency[1] == 2 and #run.timeline >= 3 and run.finished ~= nil, "answer histogram, timeline, end")

-- 2. After a /reload, known and failed items are not looked up again.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
dofile(path)
Fire("PLAYER_LOGIN")
check(Last("looking up") == nil and Idle(), "nothing requested again after a reload")

-- 3. An item the server says loaded but whose link never gets info is given
-- up after 30 s, not asked for without end.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
ITEMS[70001] = {name = "Ghost", quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 5, class = 4, subclass = 1, bind = 2}
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 5, items = {{70001, 0}}}
dofile(path)
local getInfo = C_Item.GetItemInfo
C_Item.GetItemInfo = function(x) if x == 70001 then return nil end return getInfo(x) end
Fire("PLAYER_LOGIN")
Frames(400, 0.1)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.failed["70001:"] ~= nil and Idle(), "loaded-but-empty item given up, then idle")

-- 4. Unknown ids fail without a request; a failed answer ends an item at once.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
ITEMS[70002] = {name = "Rejected", quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 5, class = 4, subclass = 1, bind = 2}
rejects[70002] = true
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 6, items = {{209690, 0}, {70002, 0}}}
dofile(path)
Fire("PLAYER_LOGIN")
Frames(5)
local d = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(requested[209690] == nil and d.failed["209690:"] ~= nil, "unknown id: no request, failed")
check(requested[70002] == 1 and d.failed["70002:"] ~= nil, "server-rejected id: one request, failed")
check(d.runs[#d.runs].failed.unknown == 1 and d.runs[#d.runs].failed.server == 1, "run: failures by reason")

-- 5. Server side: one request per id however many suffixes wait on it, at
-- most 100 out, and cached items are not held up behind uncached ones.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
local reqs = {}
for b = 12718, 12722 do SUFFIX[b] = SUFFIX[b] or {name = "of S" .. b, stats = {ITEM_MOD_STAMINA_SHORT = b - 12717}} end
for i = 1, 150 do
  ITEMS[60000 + i] = {name = "Gear " .. i, quality = 2, ilvl = 20, req = 15, equip = "INVTYPE_CHEST", sell = 100 + i, class = 4, subclass = 1, bind = 2}
  neverLoads[60000 + i] = i > 120 -- slow ones keep their slot a while
  for b = 12718, 12722 do reqs[#reqs + 1] = {60000 + i, b} end
end
reqs[#reqs + 1] = {2589, 0}
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = {generated = 7, items = reqs}
dofile(path)
loaded[2589] = true
Fire("PLAYER_LOGIN")
Frames(5)
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[2589] ~= nil, "a cached item behind 750 uncached links is recorded early")
Frames(1000, 0.05)
local once = true
for i = 1, 120 do if requested[60000 + i] ~= 1 then once = false end end
check(once, "each answered item id requested exactly once, whatever its suffix count")
check(maxOut <= 100, "at most 100 ids out at once: " .. maxOut)
check(Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants) == 600, "all 600 answered suffix variants recorded: "
  .. Count(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.variants))
check(Idle(), "idle when done")

-- 6. /nh itemscan: needs the auction house open, honours the 15-minute
-- window (ours and Auctionator's), records every listing, and reports.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = nil
dofile(path)
Fire("PLAYER_LOGIN")
check(popups[1] == "AUCTIONATOR_NEUTRAL_HOUSE_ITEMSCAN" and StaticPopupDialogs.AUCTIONATOR_NEUTRAL_HOUSE_ITEMSCAN ~= nil,
  "login with no scan for this build: pop-up")
Slash("itemscan")
check(replicateCalls == 0 and Last("open an auctioneer first") ~= nil, "no scan away from the auction house")
Fire("AUCTION_HOUSE_SHOW")
Auctionator.SavedState.TimeOfLastReplicateScan = time() - 60
Slash("itemscan")
check(replicateCalls == 0 and Last("try again in 14:00") ~= nil, "Auctionator's recent scan blocks ours: " .. tostring(messages[#messages]))
Auctionator.SavedState.TimeOfLastReplicateScan = time() - 16 * 60
loaded[9756], loaded[10331], loaded[2589] = true, true, true
Slash("itemscan")
check(replicateCalls == 1 and Last("full scan started") ~= nil, "scan started")
check(Auctionator.SavedState.TimeOfLastReplicateScan < time() - 60, "clocks not set before data arrives")
replicate = {
  "|cnIQ2:|Hitem:9756::::::::24:1490:::1:12719::::::|h[Nomad Trousers of the Whale]|h|r",
  "|cnIQ2:|Hitem:9756::::::::24:1490:::1:12719::::::|h[Nomad Trousers of the Whale]|h|r",
  "|cnIQ3:|Hitem:10331::::::::1:1491::1::1:28:5247:::::|h[Scarlet Gauntlets]|h|r",
  "|cnIQ1:|Hitem:2589::::::::1:1491:::::::::|h[Linen Cloth]|h|r",
}
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {[110] = {items = {[9756] = {1, 1}, [2589] = {1, 1}, [4242] = {1, 1}}},
  [116] = {items = {[10331] = {1, 1}}}}}
local readCalls = 0
local getLink = C_AuctionHouse.GetReplicateItemLink
C_AuctionHouse.GetReplicateItemLink = function(i) readCalls = readCalls + 1 return getLink(i) end
Fire("REPLICATE_ITEM_LIST_UPDATE")
check(Auctionator.SavedState.TimeOfLastReplicateScan == time() and AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.lastScan == time(),
  "both clocks set when the data arrives")
for _ = 1, 50 do Fire("REPLICATE_ITEM_LIST_UPDATE") end
Frames(10)
for _ = 1, 50 do Fire("REPLICATE_ITEM_LIST_UPDATE") end
Frames(2)
check(readCalls == 4, "rows read once despite 100 repeated events: " .. readCalls)
local sd = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(sd.variants["9756:12719"] ~= nil and sd.variants["10331:"] ~= nil and sd.items[2589] ~= nil, "scan rows recorded")
check(Last("scanned 4 auctions; 3 new items, 2 new gear variants, 0 failed") ~= nil, "scan summary: " .. tostring(Last("scanned")))
check(Last("1 of 4 items listed on Alliance and Booty Bay have no data yet") ~= nil, "missing report after the scan: "
  .. tostring(Last("listed on")))
check(sd.scannedBuild == "1.16.0.64000" and sd.runs[#sd.runs].scanned == 4, "scan recorded for this build")
local sl = sd.scans and sd.scans[#sd.scans]
check(sl and sl.ahOpen == true and sl.called == true and sl.rows == 4 and sl.dataAt ~= nil, "scan attempt logged with its data")
local sawReplicate = false
for _, e in ipairs(sl and sl.events or {}) do if e[2] == "REPLICATE_ITEM_LIST_UPDATE" then sawReplicate = true end end
check(sawReplicate, "the replicate event is in the attempt's event log")
check(sl.repeats == 100, "repeats counted: " .. tostring(sl.repeats))
local collapsed = 0
for _, e in ipairs(sl.events) do if e[2] == "REPLICATE_ITEM_LIST_UPDATE" then collapsed = collapsed + 1 end end
check(collapsed == 1 and sl.events[1][4] == 101, "repeated events collapsed into one entry with a count: " .. tostring(sl.events[1][4]))
check(sl.read and sl.read.rows == 4 and sl.read.new == 3 and sl.read.known == 1 and sl.read.seconds ~= nil,
  "read stats: 4 rows, 3 new, 1 duplicate")
check(sl.newItems == 3 and sl.newVariants == 2 and sl.failed == 0 and sl.finishedAt ~= nil, "scan result in its log")
check(sd.missing and sd.missing.count == 1 and sd.missing.ids[1] == 4242 and sd.missing.total == 4, "missing list saved")
Slash("itemscan")
check(replicateCalls == 1 and (Last("try again in 15:00") ~= nil or Last("try again in 14:") ~= nil), "a second scan waits 15 minutes")
local refused = sd.scans[#sd.scans]
check(refused.refused == "15 minutes" and refused.wait ~= nil and refused.ourLast ~= nil, "refused attempt logged with reason and clocks")
Slash("itemscan force")
local forced = sd.scans[#sd.scans]
check(replicateCalls == 2 and forced.forced == true and forced.sinceLast ~= nil and forced.sinceLast < 60
  and Last("forcing a scan 0:") ~= nil, "itemscan force skips the 15-minute check and is logged: " .. tostring(forced.sinceLast))

-- 7. Next login on the same build: no pop-up; the missing report is shown.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = sd
AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS = nil
dofile(path)
AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {[110] = {items = {[9756] = {1, 1}, [2589] = {1, 1}}}}}
Fire("PLAYER_LOGIN")
check(#popups == 0, "scanned build: no pop-up")
check(Last("all 2 items listed on Alliance and Booty Bay have data") ~= nil, "missing report at login")

-- 8. A new game build starts over and shows the pop-up again.
Reset()
build = "1.16.1.65000"
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = sd
dofile(path)
Fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.items[9756] == nil and popups[1] == "AUCTIONATOR_NEUTRAL_HOUSE_ITEMSCAN",
  "new build: data started over, pop-up shown")

-- 10. No data from the server: logged, and said after 60 s.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
dofile(path)
Fire("PLAYER_LOGIN")
Fire("AUCTION_HOUSE_SHOW")
Slash("itemscan")
Fire("UI_ERROR_MESSAGE", 51, "You can't do that yet")
Frames(650, 0.1)
local nl = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA.scans[1]
check(Last("no scan data from the server after 60 s") ~= nil, "no-data message: " .. tostring(messages[#messages]))
check(nl.noData == true and nl.dataAt == nil and #nl.polls >= 12, "attempt logged as no data, with polls: " .. #nl.polls)
check(nl.events[1] and nl.events[1][2] == "UI_ERROR_MESSAGE" and nl.events[1][3] == "51 | You can't do that yet",
  "error events logged with their arguments")
Frames(700, 0.1)
check(nl.watched == 120 and Idle(), "watch ends after 120 s")
Slash("itemscan")
check(replicateCalls == 2 and Last("full scan started") ~= nil, "a scan that got no data does not block the next one")

-- 11. A replicate row with no link yet: its item is loaded by id, and the
-- row's link is read again later, so its suffix variant is recorded.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
dofile(path)
Fire("PLAYER_LOGIN")
Fire("AUCTION_HOUSE_SHOW")
Slash("itemscan")
local lateLink = "|cnIQ2:|Hitem:9756::::::::24:1490:::1:12720::::::|h[Nomad Trousers of the Owl]|h|r"
replicate = {nil, "|cnIQ1:|Hitem:2589::::::::1:1491:::::::::|h[Linen Cloth]|h|r"}
replicateIDs = {9756, 2589}
C_AuctionHouse.GetNumReplicateItems = function() return 2 end
loaded[2589] = true
Fire("REPLICATE_ITEM_LIST_UPDATE")
Frames(5)
local ll = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
check(ll.items[9756] ~= nil and ll.variants["9756:12720"] == nil, "link-less row: item loaded by id first")
replicate[1] = lateLink
Frames(60, 0.1)
check(ll.variants["9756:12720"] ~= nil and ll.scans[1].read.noLink == 1 and ll.scans[1].read.relinked == 1,
  "its link read again later and the suffix variant recorded")

-- 9. The auction house closing before the scan arrives.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = nil
dofile(path)
Fire("PLAYER_LOGIN")
Fire("AUCTION_HOUSE_SHOW")
Slash("itemscan")
Fire("AUCTION_HOUSE_CLOSED")
check(Last("closed before the scan arrived") ~= nil, "closed mid-scan: message")
Slash("")
check(Last("/nh itemscan:") ~= nil, "usage line")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

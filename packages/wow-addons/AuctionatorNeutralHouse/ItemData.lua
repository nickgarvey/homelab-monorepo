-- AuctionatorNeutralHouse item data: records what the game client knows about
-- items, for the homelab's analysis (packages/wow-ah/gear-model), in
-- AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA (account-wide):
--
--   items[itemID]   = {name, sell, ilvl, req, quality, class, subclass, equip,
--                      bind, seen}: C_Item.GetItemInfo of the plain item; sell
--                      is the vendor sell price that auction deposits are a
--                      share of.
--   variants[key]   = {link, name, stats, lines, seen} for gear (weapons and
--                      armor), key "<itemID>:<bonus ids, comma-separated>"
--                      ("<itemID>:" with none): the suffixed name,
--                      C_Item.GetItemStats of the link, and the tooltip's text
--                      lines ("left\tright") from C_TooltipInfo.GetHyperlink.
--   failed[key]     = requests made, for links the client never loaded.
--   runs            = the last RUNS_KEPT sessions' instrumentation, newest
--                     last: counters (requests, answers, timeouts, failures by
--                     reason), a histogram of server answer times, and a
--                     timeline row every REPORT_SECONDS (done, waiting,
--                     queued, frame rate), for tuning from outside the game.
--
-- Items come from three places:
--   * a full scan (REPLICATE_ITEM_LIST_UPDATE): every listing's link;
--   * search results (ITEM_SEARCH_RESULTS_UPDATED,
--     COMMODITY_SEARCH_RESULTS_UPDATED);
--   * a request list, AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS from the
--     AuctionatorNeutralHouse_ItemRequests addon (written by
--     `nix run .#wow-addons -- item-requests`): item ids and bonus ids the
--     homelab wants, worked through after login.
-- Each link is looked up once per game build; a new build starts the data
-- over. Local work is barely throttled (PER_FRAME links a frame); the server
-- is: an item the client has not loaded is asked for once per item id,
-- whatever the number of suffixes waiting on it, with at most MAX_LOADING ids
-- outstanding. Its links are looked up as soon as ITEM_DATA_LOAD_RESULT says
-- it arrived, so the pace follows the server's answers; an id with no answer
-- is asked again after TIMEOUT_SECONDS, up to MAX_TRIES requests in all; an
-- id the client does not know (C_Item.DoesItemExistByID) or the server
-- reports failed is marked failed at once. While a
-- request list runs, a progress line goes to chat every REPORT_SECONDS.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

-- Local work is not throttled much; only server requests are.
local PER_FRAME = 200         -- links looked up per frame
local SCAN_PER_FRAME = 5000   -- replicate rows read per frame
local MAX_LOADING = 500       -- item ids requested from the server and not yet answered (Auctionator's full scan has no cap)
local TIMEOUT_SECONDS = 5     -- ask again when the server has not answered by then
local REPORT_SECONDS = 10     -- progress line in chat, and a timeline row, while working
local RUNS_KEPT = 5
local TIMELINE_MAX = 1080     -- rows: 3 hours at REPORT_SECONDS
-- Answer-time histogram bucket upper bounds, in seconds.
local LATENCY_BUCKETS = {0.1, 0.25, 0.5, 1, 2, 5, 10, 30}
local MAX_TRIES = 5
-- Bumped when a fix means earlier failures should be tried again: the saved
-- failed list is cleared once when it differs.
local DATA_VERSION = 2
local GEAR_CLASS = {[2] = true, [4] = true}  -- Enum.ItemClass.Weapon, Armor

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

local buildString
local function Build()
  if buildString == nil then
    local version, build = GetBuildInfo()
    buildString = tostring(version) .. "." .. tostring(build)
  end
  return buildString
end

-- Saved variables load after this file runs, so read the global on each use.
local function Store()
  local store = AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA
  local build = Build()
  if type(store) ~= "table" or store.build ~= build or type(store.items) ~= "table"
      or type(store.variants) ~= "table" or type(store.failed) ~= "table" then
    store = {build = build, items = {}, variants = {}, failed = {}, dataVersion = DATA_VERSION}
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
  end
  if store.dataVersion ~= DATA_VERSION then
    store.failed = {}
    store.dataVersion = DATA_VERSION
  end
  return store
end

-- "|Hitem:9756::::::::1:1491:::1:12719::::::|h[...]" -> 9756, {12719}.
-- Fields after "item:": 1 id, 2-8 enchant/gems/suffix/unique, 9 level,
-- 10 spec, 11 modifier mask, 12 context, 13 number of bonus ids, then those.
local function ParseLink(link)
  local body = type(link) == "string" and link:match("item:([%-%d:]*)")
  if not body then
    return nil
  end
  local fields = {}
  for field in (body .. ":"):gmatch("([^:]*):") do
    fields[#fields + 1] = field
  end
  local id = tonumber(fields[1])
  if not id then
    return nil
  end
  local bonuses = {}
  local n = tonumber(fields[13]) or 0
  for i = 1, n do
    local b = tonumber(fields[13 + i])
    if b then
      bonuses[#bonuses + 1] = b
    end
  end
  return id, bonuses
end

local function Key(id, bonuses)
  return id .. ":" .. table.concat(bonuses, ",")
end

-- A link the client accepts for an item with (at most one) bonus id.
local function MakeLink(id, bonus)
  if bonus and bonus > 0 then
    return string.format("item:%d::::::::%d::::1:%d", id, UnitLevel("player") or 1, bonus)
  end
  return "item:" .. id
end

-- queue: links ready to look up. waiting[itemID]: links of an item asked of
-- the server, {entries, deadline}; one request per item id, however
-- many suffixes wait on it. deferred: links of uncached items held back
-- while MAX_LOADING requests are out.
local queue, head = {}, 1
local queued = {}
local waiting, loading = {}, 0
-- asked[itemID]: requests sent this session, capped at MAX_TRIES in total,
-- even when the server says an item loaded but its link still has no info.
local asked = {}
local deferred = {}
local requestTotal, requestPending = 0, 0
local nextReport = 0
local frame = CreateFrame("Frame")

-- Known: the plain item is recorded, and for gear its variant too.
local function Known(store, id, key)
  local item = store.items[id]
  if item == nil then
    return false
  end
  if GEAR_CLASS[item.class] then
    return store.variants[key] ~= nil
  end
  return true
end

local Work

local function Enqueue(link, fromRequest)
  local id, bonuses = ParseLink(link)
  if not id then
    return
  end
  local key = Key(id, bonuses)
  local store = Store()
  if queued[key] or store.failed[key] or Known(store, id, key) then
    return
  end
  queued[key] = true
  queue[#queue + 1] = {link = link, id = id, key = key, request = fromRequest}
  if fromRequest then
    requestPending = requestPending + 1
  end
  frame:SetScript("OnUpdate", Work)
end

local function TooltipLines(link)
  if not (C_TooltipInfo and C_TooltipInfo.GetHyperlink) then
    return nil
  end
  local ok, info = pcall(C_TooltipInfo.GetHyperlink, link)
  if not ok or type(info) ~= "table" or type(info.lines) ~= "table" then
    return nil
  end
  local lines = {}
  for _, line in ipairs(info.lines) do
    local left, right = line.leftText or "", line.rightText or ""
    if left ~= "" or right ~= "" then
      lines[#lines + 1] = right ~= "" and (left .. "\t" .. right) or left
    end
  end
  return lines
end

local function Finish(entry)
  queued[entry.key] = nil
  if entry.request then
    requestPending = requestPending - 1
    if requestPending == 0 and requestTotal > 0 then
      local store = Store()
      local items, variants, failed = 0, 0, 0
      for _ in pairs(store.items) do items = items + 1 end
      for _ in pairs(store.variants) do variants = variants + 1 end
      for _ in pairs(store.failed) do failed = failed + 1 end
      Message(string.format("item data: request list done; %d items, %d gear variants recorded, %d failed",
        items, variants, failed))
      requestTotal = 0
    end
  end
end

-- One lookup. Returns false when the item is not loaded yet.
local function Resolve(entry, now)
  local store = Store()
  -- The client takes a plain item as its id, not as an "item:<id>" string;
  -- a link with a bonus id has to be passed as a link.
  local query = entry.link
  if query:match("^item:%d+$") then
    query = entry.id
  end
  local name, link, quality, ilvl, req, _, _, _, equip, _, sell, class, subclass, bind =
    C_Item.GetItemInfo(query)
  if not name then
    return false
  end
  if store.items[entry.id] == nil then
    local plainName = C_Item.GetItemInfo(entry.id)
    store.items[entry.id] = {
      name = plainName or name, sell = sell, ilvl = ilvl, req = req, quality = quality,
      class = class, subclass = subclass, equip = equip, bind = bind, seen = now,
    }
  end
  if GEAR_CLASS[class] and store.variants[entry.key] == nil then
    local stats = C_Item.GetItemStats and C_Item.GetItemStats(link or entry.link) or nil
    store.variants[entry.key] = {
      link = link or entry.link, name = name, stats = stats,
      lines = TooltipLines(link or entry.link), seen = now,
    }
  end
  return true
end

local function Metadata(field)
  local get = (C_AddOns and C_AddOns.GetAddOnMetadata) or GetAddOnMetadata
  return get and get("AuctionatorNeutralHouse", field) or nil
end

-- This session's instrumentation, created on first use and kept in the
-- saved variables (store.runs) so a /reload brings it out of the game.
local run
local function Run()
  local store = Store()
  if run == nil or store.runs == nil or store.runs[#store.runs] ~= run then
    store.runs = type(store.runs) == "table" and store.runs or {}
    local latency = {}
    for i = 1, #LATENCY_BUCKETS + 1 do latency[i] = 0 end
    run = {
      started = time(), startedGT = GetTime(), version = Metadata("Version"),
      maxLoading = MAX_LOADING, perFrame = PER_FRAME,
      requested = 0, recorded = 0, requests = 0, rerequests = 0,
      answersOk = 0, answersFailed = 0, answersOther = 0, timeouts = 0,
      failed = {unknown = 0, server = 0, tries = 0}, peakWaiting = 0,
      latency = latency, latencyBuckets = LATENCY_BUCKETS, timeline = {},
    }
    table.insert(store.runs, run)
    while #store.runs > RUNS_KEPT do
      table.remove(store.runs, 1)
    end
  end
  return run
end

local function Sample(now)
  local r = Run()
  if #r.timeline >= TIMELINE_MAX then
    return
  end
  r.timeline[#r.timeline + 1] = {
    math.floor(now - r.startedGT + 0.5), requestTotal - requestPending, loading, #deferred,
    #queue - head + 1, r.requests, r.answersOk + r.answersFailed,
    GetFramerate and math.floor(GetFramerate() + 0.5) or nil,
  }
end

local function Request(id, w, now)
  asked[id] = (asked[id] or 0) + 1
  local r = Run()
  r.requests = r.requests + 1
  if w.sentAt then
    r.rerequests = r.rerequests + 1
  end
  w.sentAt = now
  w.deadline = now + TIMEOUT_SECONDS
  C_Item.RequestLoadItemDataByID(id)
end

-- reason: "unknown" (not in the game), "server" (failed answer), "tries".
local function Fail(entry, reason)
  Store().failed[entry.key] = asked[entry.id] or 0
  local f = Run().failed
  f[reason] = (f[reason] or 0) + 1
  Finish(entry)
end

-- A request finished (answered or given up): its slot frees, and the links
-- held back get another look.
local function Release(id)
  waiting[id] = nil
  loading = loading - 1
  for _, entry in ipairs(deferred) do
    queue[#queue + 1] = entry
  end
  deferred = {}
  frame:SetScript("OnUpdate", Work)
end

function Work()
  local now = GetTime()
  if now >= nextReport then
    nextReport = now + REPORT_SECONDS
    Sample(now)
    if requestTotal > 0 then
      local f = Run().failed
      Message(string.format("item data: %d of %d requested items done; %d waiting on the server, %d queued behind them;"
        .. " failed: %d unknown id, %d by the server, %d out of tries",
        requestTotal - requestPending, requestTotal, loading, #deferred, f.unknown or 0, f.server or 0, f.tries or 0))
    end
  end
  for id, w in pairs(waiting) do
    if w.deadline <= now then
      Run().timeouts = Run().timeouts + 1
      if (asked[id] or 0) >= MAX_TRIES then
        for _, entry in ipairs(w.entries) do
          Fail(entry, "tries")
        end
        Release(id)
      else
        Request(id, w, now)
      end
    end
  end
  local stamp = time()
  local stop = math.min(#queue, head + PER_FRAME - 1)
  while head <= stop do
    local entry = queue[head]
    head = head + 1
    if Resolve(entry, stamp) then
      Run().recorded = Run().recorded + 1
      Finish(entry)
    elseif C_Item.DoesItemExistByID and not C_Item.DoesItemExistByID(entry.id) then
      -- Not in this game's data (ids from other WoW versions): no request.
      Fail(entry, "unknown")
    elseif waiting[entry.id] then
      table.insert(waiting[entry.id].entries, entry)
    elseif (asked[entry.id] or 0) >= MAX_TRIES then
      Fail(entry, "tries")
    elseif loading < MAX_LOADING then
      local w = {entries = {entry}}
      waiting[entry.id] = w
      loading = loading + 1
      if loading > Run().peakWaiting then
        Run().peakWaiting = loading
      end
      Request(entry.id, w, now)
    else
      deferred[#deferred + 1] = entry
    end
  end
  if head > #queue then
    queue, head = {}, 1
    if next(waiting) == nil and #deferred == 0 then
      Sample(now)
      Run().finished = time()
      Run().seconds = math.floor(now - Run().startedGT + 0.5)
      frame:SetScript("OnUpdate", nil)
    end
  elseif head > 5000 then
    local rest = {}
    for i = head, #queue do
      rest[#rest + 1] = queue[i]
    end
    queue, head = rest, 1
  end
end

-- The server answered for an item: look its links up again now, or on a
-- failed answer mark them failed.
local function Loaded(id, success)
  local w = waiting[id]
  if w == nil then
    if run then
      run.answersOther = run.answersOther + 1
    end
    return
  end
  local r = Run()
  if success then
    r.answersOk = r.answersOk + 1
  else
    r.answersFailed = r.answersFailed + 1
  end
  local seconds = GetTime() - (w.sentAt or GetTime())
  local bucket = #LATENCY_BUCKETS + 1
  for i, limit in ipairs(LATENCY_BUCKETS) do
    if seconds <= limit then
      bucket = i
      break
    end
  end
  r.latency[bucket] = r.latency[bucket] + 1
  for _, entry in ipairs(w.entries) do
    if success then
      queue[#queue + 1] = entry
    else
      Fail(entry, "server")
    end
  end
  Release(id)
end

-- A full scan's rows, read a batch per frame.
local scanFrame = CreateFrame("Frame")
local function ReadReplicate()
  local total = C_AuctionHouse.GetNumReplicateItems() or 0
  local index = 0
  scanFrame:SetScript("OnUpdate", function()
    local stop = math.min(index + SCAN_PER_FRAME, total)
    for i = index, stop - 1 do
      local link = C_AuctionHouse.GetReplicateItemLink(i)
      if link then
        Enqueue(link, false)
      end
    end
    index = stop
    if index >= total then
      scanFrame:SetScript("OnUpdate", nil)
    end
  end)
end

local function LoadRequests()
  local list = AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS
  if type(list) ~= "table" or type(list.items) ~= "table" then
    return
  end
  local before = requestPending
  for _, item in ipairs(list.items) do
    if type(item) == "table" and tonumber(item[1]) then
      Enqueue(MakeLink(tonumber(item[1]), tonumber(item[2])), true)
    end
  end
  requestTotal = requestPending - before
  nextReport = GetTime() + REPORT_SECONDS
  Run().requested = Run().requested + requestTotal
  if requestTotal > 0 then
    Message(string.format("item data: looking up %d requested items in the background", requestTotal))
  end
end

frame:RegisterEvent("PLAYER_LOGIN")
frame:RegisterEvent("REPLICATE_ITEM_LIST_UPDATE")
frame:RegisterEvent("ITEM_SEARCH_RESULTS_UPDATED")
frame:RegisterEvent("COMMODITY_SEARCH_RESULTS_UPDATED")
frame:RegisterEvent("ITEM_DATA_LOAD_RESULT")
frame:SetScript("OnEvent", function(_, event, a1, ...)
  if event == "ITEM_DATA_LOAD_RESULT" then
    Loaded(a1, select(1, ...))
  elseif event == "PLAYER_LOGIN" then
    LoadRequests()
  elseif event == "REPLICATE_ITEM_LIST_UPDATE" then
    ReadReplicate()
  elseif event == "ITEM_SEARCH_RESULTS_UPDATED" and a1 then
    for i = 1, C_AuctionHouse.GetNumItemSearchResults(a1) or 0 do
      local info = C_AuctionHouse.GetItemSearchResultInfo(a1, i)
      if info and info.itemLink then
        Enqueue(info.itemLink, false)
      end
    end
  elseif event == "COMMODITY_SEARCH_RESULTS_UPDATED" and a1 then
    Enqueue("item:" .. a1, false)
  end
end)

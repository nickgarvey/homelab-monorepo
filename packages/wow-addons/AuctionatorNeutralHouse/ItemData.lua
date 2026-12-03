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
--   failed[key]     = seconds spent asking, for links the client never loaded.
--   lastScan, scannedBuild = when `/nh itemscan` last ran, and for which game
--                     build it completed.
--   scans           = the last SCANS_KEPT `/nh itemscan` attempts, newest last:
--                     when, whether the auction house was open, both 15-minute
--                     clocks, what ReplicateItems returned, the replicate row
--                     count polled every 5 s, every auction-house, error and
--                     system event in the WATCH_SECONDS after, and when (if)
--                     the data arrived (repeated events collapsed with a
--                     count), how the rows were read (passes, new, already
--                     known, seconds), the scan's result, and attempts the
--                     addon refused (with the reason and both clocks). With
--                     no data after NO_DATA_SECONDS, chat says so. The
--                     15-minute clocks are set only when scan data arrives.
--   missing         = {at, total, count, ids}: the items the collector last
--                     saw listed (AUCTIONATOR_NEUTRAL_HOUSE_DATA) that have no
--                     data, from the last missing report, for gap lists.
--   runs            = the last RUNS_KEPT sessions' instrumentation, newest
--                     last: counters (requests, answers, failures by reason),
--                     a histogram of server answer times, and a timeline row
--                     every REPORT_SECONDS, for tuning from outside the game.
--
-- The data is static within a game build, so it is gathered once per build:
--   * `/nh itemscan` at an auctioneer runs a full scan
--     (C_AuctionHouse.ReplicateItems, which works only with the auction house
--     open and at most once every 15 minutes). The scan brings the item info
--     of nearly every listing with it, so every listed item and suffix is
--     recorded at almost no extra cost to the server.
--   * A request list, AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS from the
--     AuctionatorNeutralHouse_ItemRequests addon (`nix run .#wow-addons --
--     item-requests`), fills gaps: item ids and bonus ids the homelab wants
--     that the scan did not see, looked up after login.
--   * Full scans run by other addons and search results are recorded too.
-- A new game build starts the data over, and login then shows a pop-up
-- asking for /nh itemscan. At login and after each scan or request list, a
-- chat line says how many items the collector last saw listed on either
-- house (AUCTIONATOR_NEUTRAL_HOUSE_DATA, from AuctionatorNeutralHouse_Data)
-- have no item data yet, so it is clear whether another scan is needed.
--
-- Items the client has not loaded are asked for one at a time
-- (C_Item.RequestLoadItemDataByID), once per item id however many suffixes
-- wait on it, with at most MAX_LOADING ids out. As Auctionator and Baganator
-- do, an unanswered id is asked again every REASK_SECONDS, and given up after
-- GIVE_UP_SECONDS; an id the client does not know (C_Item.DoesItemExistByID)
-- or the server reports failed is given up at once. Local work is barely
-- throttled. While a scan or request list runs, a progress line goes to chat
-- every REPORT_SECONDS.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

-- Local work is not throttled much; only server requests are.
local PER_FRAME = 200         -- links looked up per frame
local SCAN_PER_FRAME = 5000   -- replicate rows read per frame
local MAX_LOADING = 100       -- item ids asked of the server and not yet answered
local REASK_SECONDS = 0.4     -- ask an unanswered id again after this (as Auctionator does)
local GIVE_UP_SECONDS = 30    -- stop asking for an id after this long
local SCAN_COOLDOWN = 15 * 60 -- the game allows one full scan per 15 minutes
local WATCH_SECONDS = 120     -- how long a scan attempt's events are logged
local NO_DATA_SECONDS = 60    -- say so when no scan data has come by then
local SCANS_KEPT = 10
-- Events logged while a scan attempt is watched. Some may not exist in this
-- client; registering is wrapped in pcall.
local WATCH_EVENTS = {
  "REPLICATE_ITEM_LIST_UPDATE", "AUCTION_HOUSE_SHOW", "AUCTION_HOUSE_CLOSED",
  "AUCTION_HOUSE_THROTTLED_MESSAGE_SENT", "AUCTION_HOUSE_THROTTLED_MESSAGE_QUEUED",
  "AUCTION_HOUSE_THROTTLED_MESSAGE_RESPONSE_RECEIVED", "AUCTION_HOUSE_THROTTLED_MESSAGE_DROPPED",
  "AUCTION_HOUSE_THROTTLED_SYSTEM_READY", "AUCTION_HOUSE_SHOW_ERROR", "AUCTION_HOUSE_SHOW_NOTIFICATION",
  "AUCTION_HOUSE_SHOW_FORMATTED_NOTIFICATION", "UI_ERROR_MESSAGE", "UI_INFO_MESSAGE", "CHAT_MSG_SYSTEM",
}
local REPORT_SECONDS = 10     -- progress line in chat, and a timeline row, while working
local RUNS_KEPT = 5
local TIMELINE_MAX = 1080     -- rows: 3 hours at REPORT_SECONDS
-- Answer-time histogram bucket upper bounds, in seconds.
local LATENCY_BUCKETS = {0.1, 0.25, 0.5, 1, 2, 5, 10, 30}
-- Bumped when a fix means earlier failures should be tried again: the saved
-- failed list is cleared once when it differs.
local DATA_VERSION = 3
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
-- the server, {entries, lastAt}; one request per item id, however many
-- suffixes wait on it. deferred: links of uncached items held back while
-- MAX_LOADING ids are out.
local queue, head = {}, 1
local queued = {}
local waiting, loading = {}, 0
-- firstAsked[itemID]: when this session first asked for it. An id is given up
-- GIVE_UP_SECONDS after that, even when the server says it loaded but its
-- link still has no info, so nothing is asked for without end.
local firstAsked = {}
local deferred = {}
-- job: the scan or request list being worked through, for progress lines and
-- the summary at its end: {kind, total, pending, reading, auctions,
-- itemsBefore, variantsBefore, failedBefore}.
local job
local nextReport = 0
local ahOpen = false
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

local function Enqueue(link, forJob)
  local id, bonuses = ParseLink(link)
  if not id then
    return
  end
  local key = Key(id, bonuses)
  local store = Store()
  if queued[key] or store.failed[key] or Known(store, id, key) then
    return false
  end
  queued[key] = true
  queue[#queue + 1] = {link = link, id = id, key = key, job = forJob}
  if forJob then
    forJob.total = forJob.total + 1
    forJob.pending = forJob.pending + 1
  end
  frame:SetScript("OnUpdate", Work)
  return true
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

local function Count(t)
  local n = 0
  for _ in pairs(t) do n = n + 1 end
  return n
end

local function NewJob(kind)
  local store = Store()
  return {kind = kind, total = 0, pending = 0, reading = false, auctions = 0,
    itemsBefore = Count(store.items), variantsBefore = Count(store.variants), failedBefore = Count(store.failed)}
end

-- How many items the collector last saw listed on either house have no
-- item data yet; nil without the collector's data addon.
local function MissingReport()
  local data = AUCTIONATOR_NEUTRAL_HOUSE_DATA
  if type(data) ~= "table" or type(data.houses) ~= "table" then
    return
  end
  local store = Store()
  local listed, missing, failed = {}, 0, 0
  local ids = {}
  for _, house in pairs(data.houses) do
    for id in pairs(type(house) == "table" and house.items or {}) do
      listed[id] = true
    end
  end
  local total = 0
  for id in pairs(listed) do
    total = total + 1
    if store.items[id] == nil then
      missing = missing + 1
      if #ids < 5000 then
        ids[#ids + 1] = id
      end
      if store.failed[id .. ":"] then
        failed = failed + 1
      end
    end
  end
  if total == 0 then
    return
  end
  table.sort(ids)
  store.missing = {at = time(), total = total, count = missing, failed = failed, ids = ids}
  if missing == 0 then
    Message(string.format("item data: all %d items listed on Alliance and Booty Bay have data", total))
  else
    Message(string.format("item data: %d of %d items listed on Alliance and Booty Bay have no data yet"
      .. " (%d of them could not be loaded); /nh itemscan at an auctioneer to fill them", missing, total, failed))
  end
end

-- The job's summary, once its links are all looked up (and, for a scan, all
-- its rows read).
local function JobDone(j)
  if j ~= job or j.pending > 0 or j.reading then
    return
  end
  local store = Store()
  local items = Count(store.items) - j.itemsBefore
  local variants = Count(store.variants) - j.variantsBefore
  local failed = Count(store.failed) - j.failedBefore
  if j.log then
    j.log.newItems, j.log.newVariants, j.log.failed = items, variants, failed
    j.log.finishedAt = math.floor((GetTime() - j.log.startGT) * 10 + 0.5) / 10
  end
  if j.kind == "scan" then
    store.scannedBuild = Build()
    Message(string.format("item data: scanned %d auctions; %d new items, %d new gear variants, %d failed."
      .. " /reload to save.", j.auctions, items, variants, failed))
  else
    Message(string.format("item data: request list done; %d new items, %d new gear variants, %d failed."
      .. " /reload to save.", items, variants, failed))
  end
  job = nil
  MissingReport()
end

local function Finish(entry)
  queued[entry.key] = nil
  local j = entry.job
  if j then
    j.pending = j.pending - 1
    JobDone(j)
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
      maxLoading = MAX_LOADING, perFrame = PER_FRAME, reask = REASK_SECONDS, giveUp = GIVE_UP_SECONDS,
      requested = 0, scanned = 0, recorded = 0, requests = 0, rerequests = 0,
      answersOk = 0, answersFailed = 0, answersOther = 0,
      failed = {unknown = 0, server = 0, timeout = 0}, peakWaiting = 0,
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
  local second = math.floor(now - r.startedGT + 0.5)
  local last = r.timeline[#r.timeline]
  local row = #r.timeline + 1
  if last and last[1] == second then
    row = #r.timeline
  end
  r.timeline[row] = {
    second, job and (job.total - job.pending) or 0, loading, #deferred,
    #queue - head + 1, r.requests, r.answersOk + r.answersFailed,
    GetFramerate and math.floor(GetFramerate() + 0.5) or nil,
  }
end

local function Request(id, w, now)
  firstAsked[id] = firstAsked[id] or now
  local r = Run()
  r.requests = r.requests + 1
  if w.lastAt then
    r.rerequests = r.rerequests + 1
  else
    w.sentAt = now
  end
  w.lastAt = now
  C_Item.RequestLoadItemDataByID(id)
end

-- reason: "unknown" (not in the game), "server" (failed answer), "timeout".
local function Fail(entry, reason, now)
  local since = firstAsked[entry.id]
  Store().failed[entry.key] = since and math.floor((now or GetTime()) - since + 0.5) or 0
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
    if job then
      local f = Run().failed
      Message(string.format("item data: %d of %d %s done; %d waiting on the server, %d queued behind them;"
        .. " failed: %d unknown id, %d by the server, %d timed out",
        job.total - job.pending, job.total, job.kind == "scan" and "scanned items" or "requested items",
        loading, #deferred, f.unknown or 0, f.server or 0, f.timeout or 0))
    end
  end
  for id, w in pairs(waiting) do
    if now - firstAsked[id] >= GIVE_UP_SECONDS then
      for _, entry in ipairs(w.entries) do
        Fail(entry, "timeout", now)
      end
      Release(id)
    elseif now - w.lastAt >= REASK_SECONDS then
      Request(id, w, now)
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
      Fail(entry, "unknown", now)
    elseif waiting[entry.id] then
      table.insert(waiting[entry.id].entries, entry)
    elseif firstAsked[entry.id] and now - firstAsked[entry.id] >= GIVE_UP_SECONDS then
      Fail(entry, "timeout", now)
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
    if next(waiting) == nil and #deferred == 0 and not (job and job.reading) then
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
      Fail(entry, "server", GetTime())
    end
  end
  Release(id)
end

-- A full scan's rows, read a batch per frame. A scan started by /nh itemscan
-- belongs to that job; one another addon ran is recorded without a summary.
local scanFrame = CreateFrame("Frame")
local scanAwaited
local scanLog, watchStart

-- The game fires REPLICATE_ITEM_LIST_UPDATE again and again after a scan's
-- data arrives (about 200 times in a second on 2026-12-03); the rows are read
-- once, and repeats within REPEAT_SECONDS are only counted.
local REPEAT_SECONDS = 60
local reading, lastRead = false, nil
local function ReadReplicate()
  local now = GetTime()
  if reading or (lastRead and now - lastRead < REPEAT_SECONDS and not scanAwaited) then
    if scanLog then
      scanLog.repeats = (scanLog.repeats or 0) + 1
    end
    return
  end
  reading, lastRead = true, now
  local total = C_AuctionHouse.GetNumReplicateItems() or 0
  local j = scanAwaited and job and job.kind == "scan" and job or nil
  local log = j and j.log or nil
  scanAwaited = nil
  if log and log.dataAt == nil then
    log.dataAt = math.floor((now - log.startGT) * 10 + 0.5) / 10
    log.rows = total
    -- The 15-minute clocks count a scan only once its data has arrived.
    local stamp = time()
    Store().lastScan = stamp
    if Auctionator.SavedState then
      Auctionator.SavedState.TimeOfLastReplicateScan = stamp
    end
  end
  if j then
    j.reading, j.auctions = true, total
    Run().scanned = Run().scanned + total
  end
  local read = {rows = total, new = 0, known = 0, noLink = 0, relinked = 0}
  -- Rows whose item info had not loaded have no link yet. As Auctionator
  -- does, load the item by id, then read the row's link again.
  local noLink = {}
  if log then
    log.read = read
  end
  local index = 0
  scanFrame:SetScript("OnUpdate", function()
    local stop = math.min(index + SCAN_PER_FRAME, total)
    for i = index, stop - 1 do
      local link = C_AuctionHouse.GetReplicateItemLink(i)
      if link then
        if Enqueue(link, j) then
          read.new = read.new + 1
        else
          read.known = read.known + 1
        end
      else
        read.noLink = read.noLink + 1
        local itemID = select(17, C_AuctionHouse.GetReplicateItemInfo(i))
        if itemID then
          noLink[#noLink + 1] = i
          if Enqueue("item:" .. itemID, j) then
            read.new = read.new + 1
          end
        end
      end
    end
    index = stop
    if index >= total then
      scanFrame:SetScript("OnUpdate", nil)
      reading = false
      read.seconds = math.floor((GetTime() - now) * 10 + 0.5) / 10
      -- Read the link-less rows again once their items have had time to
      -- load, and again later for stragglers.
      if #noLink > 0 and C_Timer then
        local function Relink()
          local still = {}
          for _, i in ipairs(noLink) do
            local l = C_AuctionHouse.GetReplicateItemLink(i)
            if l then
              read.relinked = read.relinked + 1
              Enqueue(l, nil)
            else
              still[#still + 1] = i
            end
          end
          noLink = still
          read.stillNoLink = #still
        end
        C_Timer.After(5, Relink)
        C_Timer.After(30, Relink)
      end
      if j then
        j.reading = false
        JobDone(j)
        frame:SetScript("OnUpdate", Work)
      end
    end
  end)
end

local function LastScan()
  local ours = Store().lastScan or 0
  local theirs = Auctionator.SavedState and Auctionator.SavedState.TimeOfLastReplicateScan or 0
  return math.max(ours, theirs)
end

-- Scan attempts: every watched event, and the replicate row count every
-- 5 s, for WATCH_SECONDS after /nh itemscan.
local watchFrame = CreateFrame("Frame")
local function LogEvent(name, ...)
  if not scanLog or #scanLog.events >= 200 then
    return
  end
  local args = {}
  for i = 1, select("#", ...) do
    args[#args + 1] = tostring((select(i, ...)))
  end
  local t = math.floor((GetTime() - watchStart) * 10 + 0.5) / 10
  local text = table.concat(args, " | ")
  local last = scanLog.events[#scanLog.events]
  if last and last[2] == name and last[3] == text then
    last[4] = (last[4] or 1) + 1
    last[5] = t
    return
  end
  table.insert(scanLog.events, {t, name, text})
end
for _, event in ipairs(WATCH_EVENTS) do
  pcall(watchFrame.RegisterEvent, watchFrame, event)
end
watchFrame:SetScript("OnEvent", function(_, event, ...)
  LogEvent(event, ...)
end)

local nextPoll
local function Watch()
  local elapsed = GetTime() - watchStart
  if elapsed >= nextPoll then
    nextPoll = nextPoll + 5
    table.insert(scanLog.polls, {math.floor(elapsed + 0.5), C_AuctionHouse.GetNumReplicateItems() or 0})
  end
  if not scanLog.dataAt and not scanLog.noData and elapsed >= NO_DATA_SECONDS then
    scanLog.noData = true
    if job and job.kind == "scan" then
      job = nil
    end
    scanAwaited = nil
    Message(string.format("item data: no scan data from the server after %d s. The game allows one full scan"
      .. " per 15 minutes, counting ones from /run and other addons; try /nh itemscan again at %s",
      NO_DATA_SECONDS, date("%H:%M", scanLog.requested + SCAN_COOLDOWN)))
  end
  if elapsed >= WATCH_SECONDS then
    scanLog.watched = WATCH_SECONDS
    scanLog = nil
    watchFrame:SetScript("OnUpdate", nil)
  end
end

local function LogAttempt(entry)
  local store = Store()
  store.scans = type(store.scans) == "table" and store.scans or {}
  entry.ahOpen = ahOpen
  entry.ourLast = store.lastScan
  entry.auctionatorLast = Auctionator.SavedState and Auctionator.SavedState.TimeOfLastReplicateScan or nil
  table.insert(store.scans, entry)
  while #store.scans > SCANS_KEPT do
    table.remove(store.scans, 1)
  end
  return entry
end

local function Refuse(reason, text, wait)
  LogAttempt({requested = time(), refused = reason, wait = wait})
  Message(text)
end

-- force: skip the addon's 15-minute check, to measure the game's own limit;
-- the attempt is logged with the time since the last scan.
local function StartScan(force)
  if not ahOpen then
    Refuse("ah closed", "item data: open an auctioneer first; a full scan needs the auction house window")
    return
  end
  if scanLog and not scanLog.dataAt and not scanLog.noData then
    Refuse("waiting", "item data: the last scan request is still waiting for data")
    return
  end
  if job then
    Refuse("busy", "item data: still working through the last " .. job.kind .. "; try again when it is done")
    return
  end
  local sinceLast = time() - LastScan()
  local wait = SCAN_COOLDOWN - sinceLast
  if wait > 0 and not force then
    Refuse("15 minutes", string.format("item data: the game allows one full scan per 15 minutes; try again in %d:%02d",
      math.floor(wait / 60), wait % 60), wait)
    return
  end
  scanLog = LogAttempt({
    forced = force or nil, sinceLast = sinceLast,
    requested = time(),
    rowsBefore = C_AuctionHouse.GetNumReplicateItems and C_AuctionHouse.GetNumReplicateItems() or nil,
    events = {}, polls = {}, startGT = GetTime(),
  })
  watchStart, nextPoll = GetTime(), 5
  watchFrame:SetScript("OnUpdate", Watch)
  job = NewJob("scan")
  job.log = scanLog
  job.reading = true
  scanAwaited = true
  nextReport = GetTime() + REPORT_SECONDS
  local ok, result = pcall(C_AuctionHouse.ReplicateItems)
  scanLog.called = ok
  scanLog.result = tostring(result)
  if not ok then
    Message("item data: the scan request failed: " .. tostring(result))
    job, scanAwaited = nil, nil
    return
  end
  Message("item data: full scan started; the game may pause for a few seconds when it arrives")
end

local function LoadRequests()
  local list = AUCTIONATOR_NEUTRAL_HOUSE_ITEM_REQUESTS
  if type(list) ~= "table" or type(list.items) ~= "table" then
    return
  end
  local j = NewJob("request list")
  job = j
  for _, item in ipairs(list.items) do
    if type(item) == "table" and tonumber(item[1]) then
      Enqueue(MakeLink(tonumber(item[1]), tonumber(item[2])), j)
    end
  end
  nextReport = GetTime() + REPORT_SECONDS
  Run().requested = Run().requested + j.total
  if j.total > 0 then
    Message(string.format("item data: looking up %d requested items in the background", j.total))
  else
    job = nil
  end
end

if StaticPopupDialogs then
  StaticPopupDialogs.AUCTIONATOR_NEUTRAL_HOUSE_ITEMSCAN = {
    text = "Neutral House: this game build has no item scan yet.\n\n"
      .. "At an auctioneer, type /nh itemscan to record every listed item's"
      .. " vendor price and stats for the homelab. Once per patch.",
    button1 = OKAY or "OK",
    timeout = 0, whileDead = true, hideOnEscape = true, preferredIndex = 3,
  }
end

SLASH_AUCTIONATORNEUTRALHOUSE1 = "/nh"
SlashCmdList.AUCTIONATORNEUTRALHOUSE = function(msg)
  local cmd = (msg or ""):match("^%s*(%S*)")
  local arg = (msg or ""):match("^%s*%S+%s+(%S+)")
  if cmd == "itemscan" then
    if arg == "force" then
      Message(string.format("item data: forcing a scan %d:%02d after the last one, to test the game's limit",
        math.floor((time() - LastScan()) / 60), (time() - LastScan()) % 60))
    end
    StartScan(arg == "force")
  else
    Message("/nh itemscan: record every item listed here, at an auctioneer, once per game build;"
      .. " /nh itemscan force skips the addon's 15-minute check")
  end
end

frame:RegisterEvent("PLAYER_LOGIN")
frame:RegisterEvent("AUCTION_HOUSE_SHOW")
frame:RegisterEvent("AUCTION_HOUSE_CLOSED")
frame:RegisterEvent("REPLICATE_ITEM_LIST_UPDATE")
frame:RegisterEvent("ITEM_SEARCH_RESULTS_UPDATED")
frame:RegisterEvent("COMMODITY_SEARCH_RESULTS_UPDATED")
frame:RegisterEvent("ITEM_DATA_LOAD_RESULT")
frame:SetScript("OnEvent", function(_, event, a1, ...)
  if event == "ITEM_DATA_LOAD_RESULT" then
    Loaded(a1, select(1, ...))
  elseif event == "PLAYER_LOGIN" then
    if Store().scannedBuild ~= Build() and StaticPopup_Show then
      StaticPopup_Show("AUCTIONATOR_NEUTRAL_HOUSE_ITEMSCAN")
    end
    MissingReport()
    LoadRequests()
  elseif event == "AUCTION_HOUSE_SHOW" then
    ahOpen = true
  elseif event == "AUCTION_HOUSE_CLOSED" then
    ahOpen = false
    if scanAwaited then
      scanAwaited = nil
      if job and job.kind == "scan" then
        job = nil
      end
      Message("item data: the auction house closed before the scan arrived; /nh itemscan again in 15 minutes")
    end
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

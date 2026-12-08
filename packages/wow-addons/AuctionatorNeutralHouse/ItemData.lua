-- AuctionatorNeutralHouse item data: records what the game client knows about
-- items, for the homelab's analysis (packages/wow-ah/gear-model), in
-- AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA (account-wide):
--
--   items[itemID]   = {name, sell, ilvl, req, quality, class, subclass, equip,
--                      bind, stack, seen}: C_Item.GetItemInfo of the plain
--                      item; sell is the vendor sell price that auction
--                      deposits are a share of, stack how many fit in one bag
--                      slot (filled in for items recorded before it was).
--   variants[key]   = {link, name, stats, lines, seen} for gear (weapons and
--                      armor), key "<itemID>:<bonus ids, comma-separated>"
--                      ("<itemID>:" with none): the suffixed name,
--                      C_Item.GetItemStats of the link, and the tooltip's text
--                      lines ("left\tright") from C_TooltipInfo.GetHyperlink.
--   sells[itemID]   = the vendor sell price, kept across game builds: the
--                     last one recorded on any build. journalator works out
--                     a post's house from its deposit and this price, so a
--                     new build must not take it away before a full scan.
--   failed[key]     = seconds spent asking, for links the client never loaded.
--   scannedBuild    = the game build a full scan was last read on.
--   missing         = {at, total, count, failed}: of the items the collector
--                     last saw listed (AUCTIONATOR_NEUTRAL_HOUSE_DATA), how
--                     many have no data, from the last missing report.
--
-- The data is static within a game build, so it is gathered once per build:
--   * A full scan (C_AuctionHouse.ReplicateItems, which works only with the
--     auction house open and at most once every 15 minutes), run from
--     the Full scan button on our Homelab tab (ScanTab.lua), Auctionator's
--     Full Scan button with its replicate setting on, or any other addon, fires
--     REPLICATE_ITEM_LIST_UPDATE. Its rows bring the item info of nearly every
--     listing with them, so every listed item and suffix is recorded at almost
--     no extra cost to the server.
--   * Search results are recorded too.
-- A new game build starts the data over, except sells. At login and after each full scan,
-- a chat line says how many items the collector last saw listed on either
-- house (AUCTIONATOR_NEUTRAL_HOUSE_DATA, from AuctionatorNeutralHouse_Data)
-- have no item data yet, so it is clear whether another full scan is needed.
--
-- Items the client has not loaded are asked for one at a time
-- (C_Item.RequestLoadItemDataByID), once per item id however many suffixes
-- wait on it, with at most MAX_LOADING ids out. As Auctionator and Baganator
-- do, an unanswered id is asked again every REASK_SECONDS, and given up after
-- GIVE_UP_SECONDS; an id the client does not know (C_Item.DoesItemExistByID)
-- or the server reports failed is given up at once. Local work is barely
-- throttled.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

-- Local work is not throttled much; only server requests are.
local PER_FRAME = 200         -- links looked up per frame
local SCAN_PER_FRAME = 5000   -- replicate rows read per frame
local MAX_LOADING = 100       -- item ids asked of the server and not yet answered
local REASK_SECONDS = 0.4     -- ask an unanswered id again after this (as Auctionator does)
local GIVE_UP_SECONDS = 30    -- stop asking for an id after this long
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
    local sells = type(store) == "table" and type(store.sells) == "table" and store.sells or {}
    if type(store) == "table" and type(store.items) == "table" then
      for id, item in pairs(store.items) do
        if type(item) == "table" and item.sell then
          sells[id] = item.sell
        end
      end
    end
    store = {build = build, items = {}, variants = {}, failed = {}, sells = sells, dataVersion = DATA_VERSION}
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
  end
  if type(store.sells) ~= "table" then
    store.sells = {}
    for id, item in pairs(store.items) do
      if type(item) == "table" and item.sell then
        store.sells[id] = item.sell
      end
    end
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
-- job: the full scan being worked through, for the summary at its end:
-- {total, pending, reading, auctions, itemsBefore, variantsBefore,
-- failedBefore}.
local job
local frame = CreateFrame("Frame")

-- Known: the plain item is recorded, and for gear its variant too.
local function Known(store, id, key)
  local item = store.items[id]
  if item == nil or item.stack == nil then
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

local function NewJob()
  local store = Store()
  return {total = 0, pending = 0, reading = false, auctions = 0,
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
      if store.failed[id .. ":"] then
        failed = failed + 1
      end
    end
  end
  if total == 0 then
    return
  end
  store.missing = {at = time(), total = total, count = missing, failed = failed}
  if missing == 0 then
    Message(string.format("item data: all %d items listed on Alliance and Booty Bay have data", total))
  else
    Message(string.format("item data: %d of %d items listed on Alliance and Booty Bay have no data yet"
      .. " (%d of them could not be loaded); press Full scan on the auction house's Homelab tab to fill them",
      missing, total, failed))
  end
end

-- The scan's summary, once its rows are all read and its links all looked up.
local function JobDone(j)
  if j ~= job or j.pending > 0 or j.reading then
    return
  end
  local store = Store()
  local items = Count(store.items) - j.itemsBefore
  local variants = Count(store.variants) - j.variantsBefore
  local failed = Count(store.failed) - j.failedBefore
  store.scannedBuild = Build()
  Message(string.format("item data: scanned %d auctions; %d new items, %d new gear variants, %d failed."
    .. " /reload to save.", j.auctions, items, variants, failed))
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
  local name, link, quality, ilvl, req, _, _, stack, equip, _, sell, class, subclass, bind =
    C_Item.GetItemInfo(query)
  if not name then
    return false
  end
  if store.items[entry.id] == nil then
    local plainName = C_Item.GetItemInfo(entry.id)
    store.items[entry.id] = {
      name = plainName or name, sell = sell, ilvl = ilvl, req = req, quality = quality,
      class = class, subclass = subclass, equip = equip, bind = bind, stack = stack, seen = now,
    }
    if sell then
      store.sells[entry.id] = sell
    end
  elseif store.items[entry.id].stack == nil then
    store.items[entry.id].stack = stack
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

local function Request(id, w, now)
  firstAsked[id] = firstAsked[id] or now
  w.lastAt = now
  C_Item.RequestLoadItemDataByID(id)
end

local function Fail(entry, now)
  local since = firstAsked[entry.id]
  Store().failed[entry.key] = since and math.floor((now or GetTime()) - since + 0.5) or 0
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
  for id, w in pairs(waiting) do
    if now - firstAsked[id] >= GIVE_UP_SECONDS then
      for _, entry in ipairs(w.entries) do
        Fail(entry, now)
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
      Finish(entry)
    elseif C_Item.DoesItemExistByID and not C_Item.DoesItemExistByID(entry.id) then
      -- Not in this game's data (ids from other WoW versions): no request.
      Fail(entry, now)
    elseif waiting[entry.id] then
      table.insert(waiting[entry.id].entries, entry)
    elseif firstAsked[entry.id] and now - firstAsked[entry.id] >= GIVE_UP_SECONDS then
      Fail(entry, now)
    elseif loading < MAX_LOADING then
      local w = {entries = {entry}}
      waiting[entry.id] = w
      loading = loading + 1
      Request(entry.id, w, now)
    else
      deferred[#deferred + 1] = entry
    end
  end
  if head > #queue then
    queue, head = {}, 1
    if next(waiting) == nil and #deferred == 0 and not (job and job.reading) then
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
    return
  end
  for _, entry in ipairs(w.entries) do
    if success then
      queue[#queue + 1] = entry
    else
      Fail(entry, GetTime())
    end
  end
  Release(id)
end

-- A full scan's rows, read a batch per frame, whichever addon ran the scan.
local scanFrame = CreateFrame("Frame")

-- The game fires REPLICATE_ITEM_LIST_UPDATE again and again after a scan's
-- data arrives (about 200 times in a second on 2026-12-03); the rows are read
-- once, and repeats within REPEAT_SECONDS are ignored.
local REPEAT_SECONDS = 60
local reading, lastRead = false, nil
local function ReadReplicate()
  local now = GetTime()
  if reading or (lastRead and now - lastRead < REPEAT_SECONDS) then
    return
  end
  reading, lastRead = true, now
  local total = C_AuctionHouse.GetNumReplicateItems() or 0
  job = job or NewJob()
  local j = job
  j.reading, j.auctions = true, total
  -- Rows whose item info had not loaded have no link yet. As Auctionator
  -- does, load the item by id, then read the row's link again.
  local noLink = {}
  local index = 0
  scanFrame:SetScript("OnUpdate", function()
    local stop = math.min(index + SCAN_PER_FRAME, total)
    for i = index, stop - 1 do
      local link = C_AuctionHouse.GetReplicateItemLink(i)
      if link then
        Enqueue(link, j)
      else
        local itemID = select(17, C_AuctionHouse.GetReplicateItemInfo(i))
        if itemID then
          noLink[#noLink + 1] = i
          Enqueue("item:" .. itemID, j)
        end
      end
    end
    index = stop
    if index >= total then
      scanFrame:SetScript("OnUpdate", nil)
      reading = false
      -- Read the link-less rows again once their items have had time to
      -- load, and again later for stragglers.
      if #noLink > 0 and C_Timer then
        local function Relink()
          local still = {}
          for _, i in ipairs(noLink) do
            local l = C_AuctionHouse.GetReplicateItemLink(i)
            if l then
              Enqueue(l, nil)
            else
              still[#still + 1] = i
            end
          end
          noLink = still
        end
        C_Timer.After(5, Relink)
        C_Timer.After(30, Relink)
      end
      j.reading = false
      JobDone(j)
      frame:SetScript("OnUpdate", Work)
    end
  end)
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
    MissingReport()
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

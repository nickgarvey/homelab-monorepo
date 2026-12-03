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
--   failed[key]     = tries, for links the client never loaded.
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
-- over. Lookups run a few per frame, with a cap on items waiting for the
-- server, so a full scan or a long request list never stalls the client.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local PER_FRAME = 3           -- links looked up per frame
local SCAN_PER_FRAME = 500    -- replicate rows read per frame
local MAX_LOADING = 20        -- items requested from the server and not yet loaded
local RETRY_SECONDS = 2
local MAX_TRIES = 5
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
    store = {build = build, items = {}, variants = {}, failed = {}}
    AUCTIONATOR_NEUTRAL_HOUSE_ITEMDATA = store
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

local queue, head = {}, 1
local queued = {}
local loading = 0
local requestTotal, requestPending = 0, 0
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
  queue[#queue + 1] = {link = link, id = id, key = key, tries = 0, after = 0, request = fromRequest}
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
  local name, link, quality, ilvl, req, _, _, _, equip, _, sell, class, subclass, bind =
    C_Item.GetItemInfo(entry.link)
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

function Work()
  local now = GetTime()
  local done = 0
  local scanned = 0
  while head <= #queue and done < PER_FRAME and scanned < 50 do
    scanned = scanned + 1
    local entry = queue[head]
    if entry.after > now then
      break
    end
    head = head + 1
    if entry.loading then
      loading = loading - 1
      entry.loading = nil
    end
    if Resolve(entry, time()) then
      done = done + 1
      Finish(entry)
    elseif loading >= MAX_LOADING then
      -- Wait for the server before asking for more.
      head = head - 1
      queue[head] = entry
      break
    else
      entry.tries = entry.tries + 1
      if entry.tries > MAX_TRIES then
        Store().failed[entry.key] = entry.tries
        Finish(entry)
      else
        C_Item.RequestLoadItemDataByID(entry.id)
        loading = loading + 1
        entry.loading = true
        entry.after = now + RETRY_SECONDS
        queue[#queue + 1] = entry
      end
    end
  end
  if head > #queue then
    queue, head, loading = {}, 1, 0
    frame:SetScript("OnUpdate", nil)
  elseif head > 1000 then
    local rest = {}
    for i = head, #queue do
      rest[#rest + 1] = queue[i]
    end
    queue, head = rest, 1
  end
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
  if requestTotal > 0 then
    Message(string.format("item data: looking up %d requested items in the background", requestTotal))
  end
end

frame:RegisterEvent("PLAYER_LOGIN")
frame:RegisterEvent("REPLICATE_ITEM_LIST_UPDATE")
frame:RegisterEvent("ITEM_SEARCH_RESULTS_UPDATED")
frame:RegisterEvent("COMMODITY_SEARCH_RESULTS_UPDATED")
frame:SetScript("OnEvent", function(_, event, arg)
  if event == "PLAYER_LOGIN" then
    LoadRequests()
  elseif event == "REPLICATE_ITEM_LIST_UPDATE" then
    ReadReplicate()
  elseif event == "ITEM_SEARCH_RESULTS_UPDATED" and arg then
    for i = 1, C_AuctionHouse.GetNumItemSearchResults(arg) or 0 do
      local info = C_AuctionHouse.GetItemSearchResultInfo(arg, i)
      if info and info.itemLink then
        Enqueue(info.itemLink, false)
      end
    end
  elseif event == "COMMODITY_SEARCH_RESULTS_UPDATED" and arg then
    Enqueue("item:" .. arg, false)
  end
end)

-- AuctionatorNeutralHouse: in WoW Forever, keep the prices Auctionator scans
-- at a neutral auction house (Blackwater, Booty Bay) in their own table,
-- "<ruleset> Neutral", instead of the character's faction table.
--
-- Auctionator keys its price database by ruleset and the character's faction
-- ("PvP Alliance"), fixed at login. While a neutral auctioneer is open
-- (UnitFactionGroup("npc") is neither Alliance nor Horde), this points
-- Auctionator.Database at the neutral table, and points it back at the
-- faction table once the auctioneer has closed and every scan started there
-- has finished writing. Every auctioneer visit prints which table is in use.
-- Item tooltips show Auctionator's price from both tables, one indented line
-- each, and above each the collector's price, labelled garvey.sh, when
-- AuctionatorNeutralHouse_Data is installed.
-- Deposits.lua, in the same addon, adds a Deposit column to the Cancelling tab,
-- and BuyList.lua loads buy lists (AuctionatorNeutralHouse_BuyList) as
-- Auctionator shopping lists.
--
-- packages/wow-addons/compat-test.lua runs this file against a given
-- Auctionator version's own scan and tooltip code; run it before updating
-- Auctionator.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local LibCBOR = LibStub("LibCBOR-1.0")

-- Give up waiting for scans after this many seconds, and restore anyway.
local RESTORE_TIMEOUT = 60

-- The faction table InitializeDatabase loaded, kept here while the neutral
-- table is in use.
local factionDB
-- Bumped on every auctioneer show, so a pending restore from an earlier visit
-- gives up.
local generation = 0
-- Scan work received from the server that has not reached ProcessScan yet,
-- each with the time it started: summary-scan result batches waiting on item
-- data, and a full scan between its replicate data arriving and its
-- ProcessScan call. Work older than RESTORE_TIMEOUT no longer counts, so a
-- batch whose callback never fires can't hold up later visits.
local pendingBatches = {}
local fullScanStarted
-- Depth of summary-scan batch callbacks running now; ProcessScan called
-- inside one belongs to that summary scan, not to a full scan.
local inBatchCallback = 0
-- False when this Auctionator version lacks a function we wrap; the swap is
-- then disabled rather than risk writing to the wrong table.
local hooked = false

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

local function NeutralKey()
  local root = Auctionator.State.CurrentRealm
  local faction = UnitFactionGroup("player")
  if faction and root:sub(-(#faction + 1)) == " " .. faction then
    root = root:sub(1, -(#faction + 2))
  end
  return root .. " Neutral"
end

local function DecodeCBOR(s)
  local success, decoded
  if C_EncodingUtil then
    success, decoded = pcall(C_EncodingUtil.DeserializeCBOR, s)
  else
    success, decoded = pcall(LibCBOR.Deserialize, LibCBOR, s)
  end
  return success and decoded or nil
end

-- Auctionator saves the tables of realms other than the character's as
-- parts, {cbor, cbor, ..., serialized = true}, each part up to 10,000 items
-- (PartsSerialize); a part may itself be a parts table. As DeserializeParts
-- does, parts merge in order into one table.
local function DecodeParts(raw)
  local result = {}
  local index = 1
  while raw[index] ~= nil do
    local part = raw[index]
    if type(part) == "string" then
      part = DecodeCBOR(part)
    end
    if type(part) == "table" and (part.serialized or type(part[1]) == "string") then
      part = DecodeParts(part)
    end
    if type(part) == "table" then
      for k, v in pairs(part) do
        result[k] = v
      end
    end
    index = index + 1
  end
  return result
end

-- One item's prices from two copies: the daily highs, lows and quantities of
-- both, and the newer copy's last minimum.
local function MergeItem(older, newer)
  if type(older) ~= "table" or type(newer) ~= "table" then
    return newer
  end
  local pick = {h = math.max, l = math.min, a = math.max}
  for field, choose in pairs(pick) do
    if type(older[field]) == "table" then
      newer[field] = newer[field] or {}
      for day, value in pairs(older[field]) do
        local current = newer[field][day]
        newer[field][day] = current == nil and value or choose(current, value)
      end
    end
  end
  return newer
end

-- The realm table at key, decoded and stored back in place so Auctionator's
-- database writes to it. Prices an earlier version of this addon wrote
-- beside a parts table's parts, which neither Auctionator nor journalator
-- read there, are merged in.
local function LoadRealmTable(key)
  local data = AUCTIONATOR_PRICE_DATABASE[key]
  if type(data) == "string" then
    data = DecodeCBOR(data)
  elseif type(data) == "table" and (data.serialized or type(data[1]) == "string") then
    local merged = DecodeParts(data)
    for k, v in pairs(data) do
      if type(k) == "string" and k ~= "serialized" then
        merged[k] = MergeItem(merged[k], v)
      end
    end
    data = merged
  end
  if type(data) ~= "table" then
    data = {version = 2}
  end
  AUCTIONATOR_PRICE_DATABASE[key] = data
  return data
end

local function NpcID()
  local guid = UnitGUID("npc")
  if not guid then
    return "?"
  end
  local _, _, _, _, _, id = strsplit("-", guid)
  return id or "?"
end

-- ProcessScan writes from a ticker over several frames, and starts only
-- after the scan's earlier stages (item data loads, the full scan's batches
-- and merge) finish, which can be after the auctioneer closes. Each call's
-- prices and house are kept in ns.lastScan for Bargains.lua, which reads them
-- when the scan-complete event fires from ProcessScan's callback; the house
-- is the neutral one while its table is in use, else the faction's (110 for
-- Alliance, nil otherwise).
local function WrapProcessScan(target)
  local processScan = target.ProcessScan
  target.ProcessScan = function(self, itemIndexes, ...)
    if inBatchCallback == 0 then
      fullScanStarted = nil
    end
    local house = factionDB ~= nil and 116 or (UnitFactionGroup("player") == "Alliance" and 110 or nil)
    ns.lastScan = {items = itemIndexes, house = house}
    return processScan(self, itemIndexes, ...)
  end
end

local function Hook()
  local database = Auctionator.DatabaseMixin
  local incremental = AuctionatorIncrementalScanFrameMixin
  local full = AuctionatorFullScanFrameMixin
  if not (database and database.ProcessScan and incremental and incremental.AddPrices
      and full and full.CacheScanData and Auctionator.Variables
      and Auctionator.Variables.InitializeDatabase) then
    Message("Auctionator's scan functions not found; doing nothing")
    return
  end

  -- The mixin for databases built from now on, and the one already built
  -- (CreateAndInitFromMixin copied the mixin's methods into it).
  WrapProcessScan(database)
  if Auctionator.Database then
    WrapProcessScan(Auctionator.Database)
  end
  hooksecurefunc(Auctionator.Variables, "InitializeDatabase", function()
    factionDB = nil
    if Auctionator.Database and Auctionator.Database.ProcessScan == database.ProcessScan then
      return -- built from the wrapped mixin
    end
    if Auctionator.Database then
      WrapProcessScan(Auctionator.Database)
    end
  end)

  -- The scan frames are created from these mixins when the AH first opens.
  local addPrices = incremental.AddPrices
  function incremental:AddPrices(results, callback)
    local token = {}
    pendingBatches[token] = GetTime()
    return addPrices(self, results, function(...)
      inBatchCallback = inBatchCallback + 1
      local ok, err = pcall(callback, ...)
      inBatchCallback = inBatchCallback - 1
      pendingBatches[token] = nil
      if not ok then
        error(err, 0)
      end
    end)
  end

  local cacheScanData = full.CacheScanData
  function full:CacheScanData(...)
    fullScanStarted = GetTime()
    return cacheScanData(self, ...)
  end

  hooked = true
end

local function Recent(started)
  return started ~= nil and GetTime() - started < RESTORE_TIMEOUT
end

local function Busy()
  if Recent(fullScanStarted) then
    return true
  end
  for token, started in pairs(pendingBatches) do
    if Recent(started) then
      return true
    end
    pendingBatches[token] = nil
  end
  local ticker = Auctionator.Database.ticker
  return ticker ~= nil and ticker.IsCancelled ~= nil and not ticker:IsCancelled()
end

local function Restore()
  Auctionator.Database.db = factionDB
  factionDB = nil
end

local function RestoreWhenIdle(gen, deadline)
  if gen ~= generation or factionDB == nil then
    return
  end
  if Busy() then
    if GetTime() < deadline then
      C_Timer.After(0.2, function() RestoreWhenIdle(gen, deadline) end)
      return
    end
    Message("a scan was still writing after " .. RESTORE_TIMEOUT
      .. "s; switching back to the faction table anyway")
  end
  Restore()
end

local function OnAuctioneerShow()
  generation = generation + 1
  if not hooked or Auctionator.Database == nil
      or Auctionator.Config.Get(Auctionator.Config.Options.NO_PRICE_DATABASE) then
    return
  end
  local npcFaction = UnitFactionGroup("npc")
  local neutral = npcFaction ~= "Alliance" and npcFaction ~= "Horde"
  local key = Auctionator.State.CurrentRealm
  if neutral then
    key = NeutralKey()
    if factionDB == nil then
      factionDB = Auctionator.Database.db
    end
    Auctionator.Database.db = LoadRealmTable(key)
  elseif factionDB ~= nil then
    Restore()
  end
  Message(string.format("prices go to \"%s\" (auctioneer %s, faction %s)",
    key, NpcID(), tostring(npcFaction)))
end

local function OnAuctioneerHide()
  if factionDB ~= nil and Auctionator.Database ~= nil then
    RestoreWhenIdle(generation, GetTime() + RESTORE_TIMEOUT)
  end
end

Hook()

-- Tooltips: Auctionator's "Auction" line shows the active table only. While
-- ShowTipWithPricingDBKey builds a tooltip, AddAuctionTip instead adds one
-- line per house, each with its price's age, and AddAuctionAgeTip adds
-- nothing.
local NEUTRAL_LABEL = "Booty Bay"
-- The collector's house ids (AuctionatorNeutralHouse_Data, written hourly by
-- `nix run .#wow-addons -- collector-data`), for the "garvey.sh" line above
-- each house's line.
local FACTION_HOUSE = {Alliance = 110}
local NEUTRAL_HOUSE = 116

local tipContext -- {dbKeys, itemCount, itemLink} while ShowTipWithPricingDBKey runs
local readers = setmetatable({}, {__mode = "k"}) -- price table -> DatabaseMixin reader

local function Reader(tbl)
  local reader = readers[tbl]
  if reader == nil then
    reader = CreateAndInitFromMixin(Auctionator.DatabaseMixin, tbl)
    readers[tbl] = reader
  end
  return reader
end

local function AgeText(days)
  if days == nil then
    return ""
  elseif days == 0 then
    return "  today"
  elseif days == 1 then
    return "  1 day"
  end
  return "  " .. days .. " days"
end

local function MinutesText(seconds)
  local minutes = math.max(0, math.floor(seconds / 60))
  if minutes < 120 then
    return minutes .. " min"
  elseif minutes < 48 * 60 then
    return math.floor(minutes / 60) .. " h"
  end
  return math.floor(minutes / 1440) .. " days"
end

-- The collector's key for an item link: the item id, or "<id>:<bonus ids>"
-- (comma-separated) when the link has bonus ids, such as gear with a random
-- suffix, whose price depends on the suffix. Fields after "item:": 1 id,
-- 2-12 enchant, gems, level, spec, modifiers and context, 13 the number of
-- bonus ids, then those. Also returns the plain item id.
local function CollectorKey(link)
  local id = C_Item.GetItemInfoInstant(link)
  local body = link:match("item:([%-%d:]*)")
  if not (id and body) then
    return id, id
  end
  local fields = {}
  for field in (body .. ":"):gmatch("([^:]*):") do
    fields[#fields + 1] = field
  end
  local bonuses = {}
  for i = 1, tonumber(fields[13]) or 0 do
    local bonus = tonumber(fields[13 + i])
    if bonus then
      bonuses[#bonuses + 1] = bonus
    end
  end
  if #bonuses > 0 then
    return id .. ":" .. table.concat(bonuses, ","), id
  end
  return id, id
end
ns.CollectorKey = CollectorKey

local function AddCollectorLine(tooltipFrame, houseID, multiplier)
  local data = AUCTIONATOR_NEUTRAL_HOUSE_DATA
  local house = houseID and data and data.houses and data.houses[houseID]
  if house == nil or tipContext.itemLink == nil then
    return
  end
  -- A suffix with no listing shows "none listed", not another suffix's
  -- price: the plain id has an entry only for items listed without bonus ids.
  local key, itemID = CollectorKey(tipContext.itemLink)
  local entry = key and (house.items[key] or house.items[itemID])
  local value
  if entry then
    value = Auctionator.Utilities.CreatePaddedMoneyString(entry[1] * multiplier)
  else
    value = "none listed"
  end
  tooltipFrame:AddDoubleLine("garvey.sh",
    WHITE_FONT_COLOR:WrapTextInColorCode(value .. "  " .. MinutesText(time() - house.time)))
end

local function AddHouseLine(tooltipFrame, label, tbl, countString, multiplier, houseID)
  AddCollectorLine(tooltipFrame, houseID, multiplier)
  local reader = Reader(tbl)
  local dbKeys = tipContext.dbKeys
  local price = reader:GetFirstPrice(dbKeys)
  local value
  if price ~= nil then
    value = Auctionator.Utilities.CreatePaddedMoneyString(price * multiplier)
      .. AgeText(reader:GetPriceAge(dbKeys[1]))
  else
    value = Auctionator.Locales.Apply("UNKNOWN") .. "  "
  end
  tooltipFrame:AddDoubleLine(
    "  " .. Auctionator.Locales.Apply("AUCTION") .. " (" .. label .. ")" .. countString,
    WHITE_FONT_COLOR:WrapTextInColorCode(value)
  )
end

local function HookTooltips()
  local tip = Auctionator.Tooltip
  if not (tip and tip.ShowTipWithPricingDBKey and tip.AddAuctionTip and tip.AddAuctionAgeTip
      and Auctionator.Locales and Auctionator.Locales.Apply) then
    Message("Auctionator's tooltip functions not found; tooltips show one house only")
    return
  end

  local showTip = tip.ShowTipWithPricingDBKey
  tip.ShowTipWithPricingDBKey = function(tooltipFrame, dbKeys, itemLink, itemCount, ...)
    tipContext = {dbKeys = dbKeys, itemCount = itemCount, itemLink = itemLink}
    local ok, err = pcall(showTip, tooltipFrame, dbKeys, itemLink, itemCount, ...)
    tipContext = nil
    if not ok then
      error(err, 0)
    end
  end

  local addAuctionTip = tip.AddAuctionTip
  tip.AddAuctionTip = function(tooltipFrame, auctionPrice, countString, cannotAuction, ...)
    if tipContext == nil or cannotAuction or Auctionator.Database == nil
        or not Auctionator.Config.Get(Auctionator.Config.Options.AUCTION_TOOLTIPS) then
      return addAuctionTip(tooltipFrame, auctionPrice, countString, cannotAuction, ...)
    end
    countString = countString or ""
    local multiplier = (countString ~= "" and tipContext.itemCount) or 1
    local factionTable = factionDB or Auctionator.Database.db
    local playerFaction = UnitFactionGroup("player")
    AddHouseLine(tooltipFrame, playerFaction or "faction", factionTable, countString, multiplier,
      FACTION_HOUSE[playerFaction])
    if AUCTIONATOR_PRICE_DATABASE[NeutralKey()] ~= nil then
      AddHouseLine(tooltipFrame, NEUTRAL_LABEL, LoadRealmTable(NeutralKey()), countString, multiplier,
        NEUTRAL_HOUSE)
    end
  end

  local addAuctionAgeTip = tip.AddAuctionAgeTip
  tip.AddAuctionAgeTip = function(...)
    if tipContext ~= nil then
      return
    end
    return addAuctionAgeTip(...)
  end
end

if hooked then
  HookTooltips()
end

local frame = CreateFrame("Frame")
frame:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
frame:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_HIDE")
frame:SetScript("OnEvent", function(_, eventName, paneType)
  if paneType ~= Enum.PlayerInteractionType.Auctioneer then
    return
  end
  if eventName == "PLAYER_INTERACTION_MANAGER_FRAME_SHOW" then
    OnAuctioneerShow()
  else
    OnAuctioneerHide()
  end
end)

-- Bargains: when an Auctionator scan of a whole house finishes (its Scan
-- button or the replicate full scan), compares every scanned key's lowest
-- price with the homelab's bargain table (AuctionatorNeutralHouse_Values,
-- written by `wow-trade values --write`) and makes the shopping list
-- "Bargains: <Mon D>, <HH:MM>" of the copies at or under their cap, best
-- score first, while their prices total within the bank alt's deployable gold.
-- The score is profit / sqrt(price), between ranking by profit alone and by
-- profit per gold spent; the profit is the table's expected profit at the cap
-- plus what the copy costs under the cap. Each line is an exact-name search with the cap
-- as its maximum price, as BuyList.lua makes them. A new list replaces the
-- earlier bargain lists.
--
-- The cap is the most worth paying for a copy: at most half of what similar
-- gear sells for, within the gear rules' buy limit (doc: "Bargain method").
-- The table is keyed by item id, and suffixed gear by "<id>:<suffix name>":
-- Auctionator keys a suffixed copy "gr:<id>:<index into SuffixLabels>".
--
-- Each list is saved in AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS (account-wide),
-- which `wow-addons bargains` reads and wow-trade turns into plan records, so
-- the ledger tags the buys and the advice knows where to list them. Items on
-- the newest list get a "Bargain" tooltip line.
--
-- Every whole-house scan, with or without bargains, is also recorded in
-- AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS.scans ({time, house, character}, the
-- last KEEP_SCANS): `wow-addons scans` reads them, and on talos a new scan at
-- 110 by the bank alt starts `wow-trade autoplan` at the next save.
--
-- NeutralHouse.lua's ProcessScan wrapper keeps each scan's prices and house
-- in ns.lastScan; the scan-complete events fire from ProcessScan's callback.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local CALLER = "AuctionatorNeutralHouse"
local KEEP_LISTS = 30 -- saved lists kept for the homelab
local KEEP_SCANS = 30 -- scan records kept for the homelab
local HOUSE_NAME = {[110] = "Stormwind", [116] = "Booty Bay"}

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

local function Money(copper)
  return GetMoneyString(math.floor(copper + 0.5), true)
end

-- The table's key for an Auctionator dbKey: "<id>" or "<id>:<suffix name>";
-- nil for keys the table can't hold (battle pets).
local function MatchKey(dbKey)
  local id = dbKey:match("^(%d+)$")
  if id then
    return id
  end
  local gid, suffix = dbKey:match("^gr:(%d+):(.+)$")
  if gid then
    local index = tonumber(suffix)
    local labels = Auctionator.Utilities and Auctionator.Utilities.SuffixLabels
    if index then
      suffix = labels and labels[index]
    end
    return suffix and (gid .. ":" .. suffix) or nil
  end
  return dbKey:match("^g:(%d+):")
end
ns.BargainMatchKey = MatchKey

-- The bargains in a scan: lines {entry, price, copies, discount, profit,
-- score}, best score first, then the gold limit. A plain id is skipped when the scan
-- has suffixed copies of it (Auctionator also counts those under the plain id).
local function Find(items, house, values)
  local tbl = values and values.items and values.items[house]
  if type(tbl) ~= "table" then
    return {}, 0
  end
  local suffixed = {}
  for dbKey in pairs(items) do
    local id = type(dbKey) == "string" and dbKey:match("^gr:(%d+):")
    if id then
      suffixed[id] = true
    end
  end
  local found = {}
  for dbKey, info in pairs(items) do
    local key = type(dbKey) == "string" and MatchKey(dbKey)
    local entry = key and tbl[key]
    if entry and not (key:match("^%d+$") and suffixed[key]) and type(info) == "table" then
      local low, copies = nil, 0
      for _, e in ipairs(info) do
        if e.price and e.price > 0 then
          low = (low == nil or e.price < low) and e.price or low
          if e.price <= entry.cap then
            copies = copies + 1
          end
        end
      end
      if low and low <= entry.cap then
        local profit = (entry.expected or 0) + entry.cap - low
        table.insert(found, {entry = entry, key = key, price = low, copies = copies, discount = 1 - low / entry.list,
          profit = profit, score = profit / math.sqrt(low)})
      end
    end
  end
  table.sort(found, function(a, b)
    if a.score ~= b.score then
      return a.score > b.score
    end
    return a.key < b.key
  end)
  local budget = values.deployable or math.huge
  local out, spent, over = {}, 0, 0
  for _, line in ipairs(found) do
    if spent + line.price <= budget then
      spent = spent + line.price
      table.insert(out, line)
    else
      over = over + 1
    end
  end
  return out, over
end
ns.FindBargains = Find

-- "Bargains: Dec 6, 15:04": BuyList.lua's dated name, which its old-list
-- clean-up understands.
local function ListName(t)
  return string.format("Bargains: %s %d, %s", date("%b", t), tonumber(date("%d", t)), date("%H:%M", t))
end

-- Deletes the earlier bargain lists (by name), keeping keep.
local function DeleteOtherBargainLists(keep)
  local manager = Auctionator.Shopping and Auctionator.Shopping.ListManager
  if not (manager and manager.GetCount and manager.GetByIndex and manager.Delete) then
    return
  end
  local old = {}
  for i = 1, manager:GetCount() do
    local name = manager:GetByIndex(i):GetName()
    if type(name) == "string" and name:match("^Bargains: ") and name ~= keep then
      table.insert(old, name)
    end
  end
  for _, name in ipairs(old) do
    manager:Delete(name)
  end
end

local newest -- match key → line of the newest list, for the tooltip

local function Save(name, t, house, lines)
  local store = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS
  if type(store) ~= "table" or type(store.lists) ~= "table" then
    store = {lists = {}}
    AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = store
  end
  local saved = {name = name, created = t, house = house, items = {}}
  for _, line in ipairs(lines) do
    local e = line.entry
    table.insert(saved.items, {id = e.id, key = e.key, name = e.name, cap = e.cap, list = e.list, sell = e.sell,
      price = line.price})
  end
  table.insert(store.lists, saved)
  while #store.lists > KEEP_LISTS do
    table.remove(store.lists, 1)
  end
end

local function RecordScan(house)
  local store = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS
  if type(store) ~= "table" or type(store.lists) ~= "table" then
    store = {lists = {}}
    AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = store
  end
  if type(store.scans) ~= "table" then
    store.scans = {}
  end
  table.insert(store.scans, {time = time(), house = house, character = GetUnitName and GetUnitName("player") or nil})
  while #store.scans > KEEP_SCANS do
    table.remove(store.scans, 1)
  end
end

local function OnScan(items, house)
  local values = AUCTIONATOR_NEUTRAL_HOUSE_VALUES
  if type(values) ~= "table" then
    Message("no bargain table (wow-trade values --write, then /reload); no bargain list made")
    return
  end
  local api = Auctionator.API and Auctionator.API.v1
  if not (api and api.ConvertToSearchString and api.CreateShoppingList) then
    Message("Auctionator's shopping list API not found; no bargain list made")
    return
  end
  local lines, over = Find(items, house, values)
  if #lines == 0 then
    Message(string.format("no bargains in this scan of %s", HOUSE_NAME[house] or house))
    return
  end
  local t = time()
  local name = ListName(t)
  local terms = {}
  newest = {}
  for _, line in ipairs(lines) do
    -- half a copper over the cap, as BuyList.lua: the search string holds the
    -- price in gold as a decimal
    table.insert(terms, api.ConvertToSearchString(CALLER, {
      searchString = line.entry.name, isExact = true, maxPrice = line.entry.cap + 0.5, quantity = 1,
    }))
    newest[line.key] = line
  end
  DeleteOtherBargainLists(name)
  api.CreateShoppingList(CALLER, name, terms)
  Save(name, t, house, lines)
  local best = lines[1]
  local text = string.format("%d bargain%s in %s (best: %s at %s, sells for %s, %d%% off, %s expected profit); shopping list \"%s\"",
    #lines, #lines == 1 and "" or "s", HOUSE_NAME[house] or house, best.entry.name, Money(best.price),
    Money(best.entry.list), math.floor(best.discount * 100 + 0.5), Money(best.profit), name)
  if over > 0 then
    text = text .. string.format("; %d more past the deployable gold", over)
  end
  Message(text)
end
ns.OnBargainScan = OnScan

local function HookTooltip()
  local tip = Auctionator.Tooltip
  if not (tip and tip.ShowTipWithPricingDBKey) then
    return
  end
  local showTip = tip.ShowTipWithPricingDBKey
  tip.ShowTipWithPricingDBKey = function(tooltipFrame, dbKeys, ...)
    showTip(tooltipFrame, dbKeys, ...)
    local line = newest and type(dbKeys) == "table" and dbKeys[1] and newest[MatchKey(dbKeys[1]) or ""]
    if line then
      local e = line.entry
      tooltipFrame:AddDoubleLine("Bargain", WHITE_FONT_COLOR:WrapTextInColorCode(
        "buy ≤ " .. Money(e.cap) .. ", sell on " .. (HOUSE_NAME[e.sell] or e.sell) .. " at " .. Money(e.list)
        .. ", " .. Money(line.profit) .. " expected profit"))
    end
  end
end

local events = {}
for _, scan in ipairs({Auctionator.IncrementalScan, Auctionator.FullScan}) do
  if scan and scan.Events and scan.Events.ScanComplete then
    table.insert(events, scan.Events.ScanComplete)
  end
end
if Auctionator.EventBus and Auctionator.EventBus.Register and #events > 0 then
  Auctionator.EventBus:Register({
    ReceiveEvent = function()
      local scan = ns.lastScan
      if scan and scan.items and scan.house then
        pcall(RecordScan, scan.house)
        local ok, err = pcall(OnScan, scan.items, scan.house)
        if not ok then
          Message("bargain list failed: " .. tostring(err))
        end
      end
    end,
  }, events)
  HookTooltip()
end

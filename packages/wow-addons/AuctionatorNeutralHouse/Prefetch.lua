-- Prefetch: searches the Selling tab's next item while the current one is
-- shown, so that when Post or Skip brings it up its listings and price are
-- there at once instead of after a search.
--
-- With Auctionator's "auto select next item" on, each item the Selling tab
-- shows has a next item (Skip, and Post's next). Once the current item's
-- search results are in, the next item's search is queued on Auctionator's
-- own AH queue (so it waits for the request throttle like Auctionator's
-- searches do) with the same search Auctionator sends for it. The client
-- keeps a commodity's results after another item is searched (checked in
-- game 2026-12-11), so when the Selling tab searches that item within
-- FRESH seconds and the client still holds its results, the search is not
-- sent: the listings panel and the price are fed from those results on the
-- next frame, as Auctionator's own search would feed them. Anything else
-- (results gone or partial, too old, an item just posted, the refresh
-- button, the Shopping or Cancelling tabs) searches as before. The plan bar
-- (PlanBar.lua) uses the same prefetch for the buy list: ns.PrefetchCommodity
-- searches its next item, and the commodity buy view it opens is fed from
-- those results while ns.prefetchBuying is set.
--
-- Each item shown is timed: from its selection, and after a post from the
-- post and from the server's answer to it, to its results; whether they came
-- from a prefetch. The last LOG_MAX are saved in
-- AUCTIONATOR_NEUTRAL_HOUSE_PREFETCH.log; `/prefetch` prints a summary,
-- `/prefetch off` and `/prefetch on` turn the prefetch off and on.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local FRESH = 60    -- seconds a prefetched result may be used
local TIMEOUT = 5   -- seconds before an unanswered prefetch is given up
local LOG_MAX = 300
local POST_WINDOW = 30 -- a selection this soon after a post is timed from it

local SEARCH_EVENTS = {"COMMODITY_SEARCH_RESULTS_UPDATED", "ITEM_SEARCH_RESULTS_UPDATED"}

local cache = {}     -- item key string -> {at, commodity, itemID, itemKey}
local pending = nil  -- {ks, at, commodity, itemID}: the prefetch in flight
local selling = nil  -- the SaleItem frame while it runs DoSearch
local refreshing = false
local timing = nil   -- the item shown now: {id, sel, hit, postAt, ackAt}
local lastPost = nil -- {at, ackAt}
local events

local function Now()
  return GetTime()
end

local function Saved()
  AUCTIONATOR_NEUTRAL_HOUSE_PREFETCH = AUCTIONATOR_NEUTRAL_HOUSE_PREFETCH or {}
  local s = AUCTIONATOR_NEUTRAL_HOUSE_PREFETCH
  s.log = s.log or {}
  return s
end

local function Enabled()
  return not Saved().off
end

local function KeyString(itemKey)
  return Auctionator.Utilities.ItemKeyString(itemKey)
end

local function IsEquipment(classID)
  if Auctionator.Utilities.IsEquipment then
    return Auctionator.Utilities.IsEquipment(classID)
  end
  return classID == 2 or classID == 4
end

-- The search the Selling tab sends for an item (as its DoSearch does): the
-- item key, whether it is a sell search, whether a commodity; nil when the
-- item key info isn't in the client yet (then the AH ignores the search) or
-- for a battle pet.
local function SearchFor(itemID, classID, link)
  if itemID == nil or (link and link:match("battlepet:")) then
    return nil
  end
  local info = C_AuctionHouse.GetItemKeyInfo(C_AuctionHouse.MakeItemKey(itemID))
  if info == nil then
    return nil
  end
  if not info.isCommodity and IsEquipment(classID) then
    return {itemID = itemID, itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0}, true, false
  end
  return C_AuctionHouse.MakeItemKey(itemID), false, info.isCommodity
end

-- Whether the client holds usable results for a key, as Auctionator's search
-- scan judges them (any results, unless partial with none loaded).
local function HasResults(itemKey, commodity)
  if not C_AuctionHouse.HasSearchResults(itemKey) then
    return false
  end
  if commodity then
    return C_AuctionHouse.HasFullCommoditySearchResults(itemKey.itemID)
      or C_AuctionHouse.GetCommoditySearchResultsQuantity(itemKey.itemID) > 0
  end
  return C_AuctionHouse.HasFullItemSearchResults(itemKey)
    or C_AuctionHouse.GetItemSearchResultsQuantity(itemKey) > 0
end

local function Log(entry)
  local log = Saved().log
  table.insert(log, entry)
  while #log > LOG_MAX do
    table.remove(log, 1)
  end
end

-- The next item's bag info, from the bag view Auctionator walks.
local function NextInfo(frame)
  local nxt = frame.nextItem
  local tab = frame.GetParent and frame:GetParent()
  local view = tab and tab.BagListing and tab.BagListing.View
  local map = nxt and view and view.itemMap and view.itemMap[nxt.keyName]
  local button = map and map[nxt.sortKey]
  return button and button.itemInfo
end

local function SendPrefetch(itemKey, sell, commodity)
  local ks = KeyString(itemKey)
  local queued
  queued = function()
    if pending == nil or pending.fn ~= queued then
      return
    end
    pending.sent = Now()
    local sorts = {commodity and Auctionator.Constants.CommodityResultsSorts or Auctionator.Constants.ItemResultsSorts}
    if sell then
      C_AuctionHouse.SendSellSearchQuery(itemKey, sorts, true)
    else
      C_AuctionHouse.SendSearchQuery(itemKey, sorts, true)
    end
  end
  pending = {ks = ks, itemKey = itemKey, commodity = commodity, at = Now(), fn = queued}
  Auctionator.AH.Queue:Enqueue(queued)
end

-- Queues the search of the frame's next item, unless it is cached already
-- or a prefetch is in flight.
-- Whether a prefetch may be sent now: none in flight, or the one in flight
-- timed out (then it is dropped).
local function Free()
  if pending then
    if Now() - pending.at < TIMEOUT then
      return
    end
    if Auctionator.AH.Queue and Auctionator.AH.Queue.Remove then
      Auctionator.AH.Queue:Remove(pending.fn)
    end
    pending = nil
  end
  return true
end

local function Prefetch(frame)
  if not Enabled() or not Auctionator.Config.Get(Auctionator.Config.Options.SELLING_AUTO_SELECT_NEXT) then
    return
  end
  if not Free() then
    return
  end
  local info = NextInfo(frame)
  if info == nil then
    return
  end
  local itemKey, sell, commodity = SearchFor(info.itemID, info.classID, info.itemLink)
  if itemKey == nil then
    return
  end
  local hit = cache[KeyString(itemKey)]
  if hit and Now() - hit.at < FRESH then
    return
  end
  SendPrefetch(itemKey, sell, commodity)
end

local function OnSearchEvent(event, ref)
  if pending == nil or pending.sent == nil then
    return
  end
  local itemKey = pending.itemKey
  if event == "COMMODITY_SEARCH_RESULTS_UPDATED" then
    if not pending.commodity or ref ~= itemKey.itemID then
      return
    end
  elseif pending.commodity or type(ref) ~= "table" or KeyString(ref) ~= pending.ks then
    return
  end
  if HasResults(itemKey, pending.commodity) then
    cache[pending.ks] = {at = Now(), commodity = pending.commodity, itemKey = itemKey}
    pending = nil
  end
end

-- Feeds the Selling tab from the client's results for itemKey, as
-- Auctionator's search scan would on their arrival.
local function Deliver(frame, itemKey, commodity)
  local scan = Auctionator.AH.Internals and Auctionator.AH.Internals.searchScan
  local provider = frame:GetParent() and frame:GetParent().CurrentPricesProvider
  if scan == nil or provider == nil then
    return false
  end
  C_Timer.After(0, function()
    -- A search Auctionator still had queued for an earlier item is dropped,
    -- as its own SetSearch would.
    if scan.searchFunc ~= nil then
      Auctionator.AH.Queue:Remove(scan.searchFunc)
      scan.searchFunc = nil
    end
    if FrameUtil and FrameUtil.UnregisterFrameForEvents then
      FrameUtil.UnregisterFrameForEvents(scan, SEARCH_EVENTS)
    end
    scan.itemKey = itemKey
    if commodity then
      provider:OnEvent("COMMODITY_SEARCH_RESULTS_UPDATED", itemKey.itemID)
      Auctionator.EventBus:Fire(scan, Auctionator.AH.Events.CommoditySearchResultsReady, itemKey.itemID)
    else
      provider:OnEvent("ITEM_SEARCH_RESULTS_UPDATED", itemKey)
      Auctionator.EventBus:Fire(scan, Auctionator.AH.Events.ItemSearchResultsReady, itemKey)
    end
  end)
  return true
end

-- Whether the Selling tab's search for itemKey was answered from a prefetch.
-- Feeds Auctionator's commodity buy frame from the client's results, as the
-- COMMODITY_SEARCH_RESULTS_UPDATED it waits for would.
local function DeliverBuy(frame, itemKey)
  C_Timer.After(0, function()
    frame:OnEvent("COMMODITY_SEARCH_RESULTS_UPDATED", itemKey.itemID)
  end)
  return true
end

-- Whether a search for itemKey was answered from a prefetch: the Selling
-- tab's (while its DoSearch runs) or the buy frame's opened by the plan bar
-- (while ns.prefetchBuying is that frame).
local function FromCache(itemKey)
  local buying = ns.prefetchBuying
  if (selling == nil and buying == nil) or refreshing or not Enabled() then
    return false
  end
  local ks = KeyString(itemKey)
  -- A prefetch of this item still waiting in the queue is the same search.
  if pending and pending.ks == ks and pending.sent == nil then
    Auctionator.AH.Queue:Remove(pending.fn)
    pending = nil
  end
  local hit = cache[ks]
  cache[ks] = nil
  if hit == nil or Now() - hit.at >= FRESH or not HasResults(itemKey, hit.commodity) then
    return false
  end
  if selling == nil then
    return hit.commodity and DeliverBuy(buying, itemKey)
  end
  if not Deliver(selling, itemKey, hit.commodity) then
    return false
  end
  if timing then
    timing.hit = true
  end
  return true
end

local function WrapSearch(name)
  local original = Auctionator.AH[name]
  if type(original) ~= "function" then
    return false
  end
  Auctionator.AH[name] = function(itemKey, ...)
    local ok, used = pcall(FromCache, itemKey)
    if ok and used then
      return
    end
    return original(itemKey, ...)
  end
  return true
end

local function Round(x)
  return x and math.floor(x * 100 + 0.5) / 100
end

local function OnNewItem(frame)
  local info = frame.itemInfo
  timing = info and {id = info.itemID, sel = Now(), hit = false} or nil
  if timing and lastPost and timing.sel - lastPost.at < POST_WINDOW then
    timing.postAt, timing.ackAt = lastPost.at, lastPost.ackAt
    lastPost = nil
  end
end

local function OnResults(frame)
  if timing and not timing.done then
    timing.done = true
    local t = Now()
    Log({
      id = timing.id, hit = timing.hit,
      select = Round(t - timing.sel),
      post = timing.postAt and Round(t - timing.postAt) or nil,
      ack = timing.postAt and timing.ackAt and Round(timing.ackAt - timing.postAt) or nil,
      at = time and time() or nil,
    })
  end
  Prefetch(frame)
end

local function OnPost(location)
  local id = location and C_Item.GetItemID and C_Item.GetItemID(location)
  if id then
    for ks, e in pairs(cache) do
      if e.itemKey.itemID == id then
        cache[ks] = nil
      end
    end
  end
  lastPost = {at = Now()}
end

local function Median(xs)
  if #xs == 0 then
    return nil
  end
  table.sort(xs)
  return xs[math.floor((#xs + 1) / 2)]
end

local function Summary()
  local log = Saved().log
  local hits, misses = {}, {}
  for _, e in ipairs(log) do
    if e.post then
      table.insert(e.hit and hits or misses, e.post)
    end
  end
  local function Fmt(xs)
    local m = Median(xs)
    return #xs .. (m and (" (median " .. m .. "s after the post)") or "")
  end
  print(("Prefetch %s. %d items logged; after a post, prefetched: %s; searched: %s.")
    :format(Enabled() and "on" or "off", #log, Fmt(hits), Fmt(misses)))
end

local function HookCommand()
  SLASH_AUCTIONATORNEUTRALHOUSEPREFETCH1 = "/prefetch"
  SlashCmdList.AUCTIONATORNEUTRALHOUSEPREFETCH = function(arg)
    arg = (arg or ""):lower():match("^%s*(.-)%s*$")
    if arg == "off" then
      Saved().off = true
      cache, pending = {}, nil
    elseif arg == "on" then
      Saved().off = nil
    end
    Summary()
  end
end

local SALE_METHODS = {"DoSearch", "UpdateForNewItem", "ProcessCommodityResults", "ProcessItemResults", "RefreshButtonClicked"}

local function Hook()
  local mixin = AuctionatorSaleItemMixin
  if type(mixin) ~= "table" or type(Auctionator.AH) ~= "table" then
    return false
  end
  for _, m in ipairs(SALE_METHODS) do
    if type(mixin[m]) ~= "function" then
      return false
    end
  end
  if type(Auctionator.AH.SendSearchQueryByItemKey) ~= "function"
      or type(Auctionator.AH.SendSellSearchQueryByItemKey) ~= "function" then
    return false
  end
  WrapSearch("SendSearchQueryByItemKey")
  WrapSearch("SendSellSearchQueryByItemKey")

  local doSearch = mixin.DoSearch
  mixin.DoSearch = function(self, ...)
    selling = self
    local ok, err = pcall(doSearch, self, ...)
    selling = nil
    if not ok then
      error(err, 0)
    end
  end
  local refresh = mixin.RefreshButtonClicked
  mixin.RefreshButtonClicked = function(self, ...)
    refreshing = true
    local ok, err = pcall(refresh, self, ...)
    refreshing = false
    if not ok then
      error(err, 0)
    end
  end
  local newItem = mixin.UpdateForNewItem
  mixin.UpdateForNewItem = function(self, ...)
    pcall(OnNewItem, self)
    return newItem(self, ...)
  end
  for _, m in ipairs({"ProcessCommodityResults", "ProcessItemResults"}) do
    local original = mixin[m]
    mixin[m] = function(self, ...)
      original(self, ...)
      pcall(OnResults, self)
    end
  end

  hooksecurefunc(C_AuctionHouse, "PostItem", function(location) pcall(OnPost, location) end)
  hooksecurefunc(C_AuctionHouse, "PostCommodity", function(location) pcall(OnPost, location) end)

  events = CreateFrame("Frame")
  events:RegisterEvent("COMMODITY_SEARCH_RESULTS_UPDATED")
  events:RegisterEvent("ITEM_SEARCH_RESULTS_UPDATED")
  events:RegisterEvent("AUCTION_HOUSE_THROTTLED_SYSTEM_READY")
  events:RegisterEvent("AUCTION_HOUSE_CLOSED")
  events:SetScript("OnEvent", function(_, event, ref)
    if event == "AUCTION_HOUSE_THROTTLED_SYSTEM_READY" then
      if lastPost and lastPost.ackAt == nil then
        lastPost.ackAt = Now()
      end
      if timing and timing.postAt and timing.ackAt == nil then
        timing.ackAt = Now()
      end
    elseif event == "AUCTION_HOUSE_CLOSED" then
      cache, pending, timing, lastPost = {}, nil, nil, nil
    else
      pcall(OnSearchEvent, event, ref)
    end
  end)
  HookCommand()
  return true
end

ns.prefetchHooked = Hook()

-- Prefetches a commodity for the plan bar's next item (PlanBar.lua); no-op
-- while off, while another prefetch is in flight, or when one is fresh.
function ns.PrefetchCommodity(itemID)
  if not ns.prefetchHooked or not Enabled() or not Free() then
    return
  end
  local itemKey = C_AuctionHouse.MakeItemKey(itemID)
  local hit = cache[KeyString(itemKey)]
  if hit and Now() - hit.at < FRESH then
    return
  end
  SendPrefetch(itemKey, false, true)
end

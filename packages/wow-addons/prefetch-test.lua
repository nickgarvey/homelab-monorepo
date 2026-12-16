-- Unit test of AuctionatorNeutralHouse's Prefetch.lua against a fake
-- Auctionator Selling tab, AH queue and C_AuctionHouse, for the flake check.
--
--   lua prefetch-test.lua <AuctionatorNeutralHouse/Prefetch.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  io.write((cond and "ok    " or "FAIL  ") .. what .. "\n")
  if not cond then failures = failures + 1 end
end

local now, timers, handler, sent, auctionatorSent, fired, providerEvents, results, keyInfo, autoNext, printed

local function Tick()
  local t = timers
  timers = {}
  for _, fn in ipairs(t) do fn() end
end

local function KS(k)
  return k.itemID .. " " .. k.itemSuffix .. " " .. k.itemLevel .. " " .. k.battlePetSpeciesID
end

local function Reset()
  now, timers, sent, auctionatorSent, fired, providerEvents, results, printed = 100, {}, {}, {}, {}, {}, {}, {}
  keyInfo = {[1] = {isCommodity = true}, [2] = {isCommodity = true}, [3] = {isCommodity = false}, [4] = {isCommodity = true}}
  autoNext = true
  AUCTIONATOR_NEUTRAL_HOUSE_PREFETCH = nil
  function GetTime() return now end
  function time() return 1765500000 end
  function print(s) table.insert(printed, s) end
  C_Timer = {After = function(_, fn) table.insert(timers, fn) end}
  SlashCmdList = {}
  FrameUtil = {UnregisterFrameForEvents = function() end}
  function CreateFrame()
    local f = {}
    function f:RegisterEvent() end
    function f:SetScript(_, fn) handler = fn end
    return f
  end
  function hooksecurefunc(t, name, fn)
    local orig = t[name]
    t[name] = function(...) orig(...) fn(...) end
  end
  C_Item = {GetItemID = function(loc) return loc.id end}
  C_AuctionHouse = {
    MakeItemKey = function(id) return {itemID = id, itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0} end,
    GetItemKeyInfo = function(k) return keyInfo[k.itemID] end,
    SendSearchQuery = function(k) table.insert(sent, {ks = KS(k), sell = false}) end,
    SendSellSearchQuery = function(k) table.insert(sent, {ks = KS(k), sell = true}) end,
    HasSearchResults = function(k) return results[KS(k)] ~= nil end,
    HasFullCommoditySearchResults = function(id) return results[id .. " 0 0 0"] ~= nil end,
    GetCommoditySearchResultsQuantity = function(id) return results[id .. " 0 0 0"] or 0 end,
    HasFullItemSearchResults = function(k) return results[KS(k)] ~= nil end,
    GetItemSearchResultsQuantity = function(k) return results[KS(k)] or 0 end,
    PostItem = function() end,
    PostCommodity = function() end,
  }
  local queue = {queue = {}}
  function queue:Enqueue(fn) fn() end -- the throttle is always ready here
  function queue:Remove() end
  local scan = {}
  Auctionator = {
    Constants = {IsForever = true, CommodityResultsSorts = {sortOrder = 0}, ItemResultsSorts = {sortOrder = 4}},
    Utilities = {ItemKeyString = KS, IsEquipment = function(c) return c == 4 end},
    Config = {Options = {SELLING_AUTO_SELECT_NEXT = "next"}, Get = function() return autoNext end},
    EventBus = {Fire = function(_, source, event, ref) table.insert(fired, {source = source, event = event, ref = ref}) end},
    AH = {
      Queue = queue,
      Internals = {searchScan = scan},
      Events = {CommoditySearchResultsReady = "commodity ready", ItemSearchResultsReady = "item ready"},
      SendSearchQueryByItemKey = function(k) table.insert(auctionatorSent, KS(k)) end,
      SendSellSearchQueryByItemKey = function(k) table.insert(auctionatorSent, "sell " .. KS(k)) end,
    },
  }
  -- The Selling tab's item frame, roughly as Auctionator's: DoSearch sends
  -- a sell search for gear and a plain search otherwise.
  AuctionatorSaleItemMixin = {
    DoSearch = function(self, info)
      if not info.isCommodity and info.classId == 4 then
        Auctionator.AH.SendSellSearchQueryByItemKey({itemID = info.itemID, itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0})
      else
        Auctionator.AH.SendSearchQueryByItemKey(C_AuctionHouse.MakeItemKey(info.itemID))
      end
    end,
    UpdateForNewItem = function(self) self:DoSearch(self.itemInfo) end,
    ProcessCommodityResults = function(self) self.processed = (self.processed or 0) + 1 end,
    ProcessItemResults = function(self) self.processed = (self.processed or 0) + 1 end,
    RefreshButtonClicked = function(self) self:DoSearch(self.itemInfo) end,
  }
end

local provider, frame

-- Loads the addon and builds the Selling tab with bag items 1 → 2 → 3 → 4
-- (3 is gear).
local function Load()
  pns = {}
  assert(loadfile(path))("AuctionatorNeutralHouse", pns)
  provider = {OnEvent = function(_, e, ref) table.insert(providerEvents, {event = e, ref = ref}) end}
  local map = {g = {}}
  local classes = {[1] = 7, [2] = 7, [3] = 4, [4] = 7}
  for id = 1, 4 do
    map.g["k" .. id] = {itemInfo = {itemID = id, classID = classes[id], itemLink = "|Hitem:" .. id .. "::|h"}}
  end
  local tab = {BagListing = {View = {itemMap = map}}, CurrentPricesProvider = provider}
  frame = {}
  for k, v in pairs(AuctionatorSaleItemMixin) do frame[k] = v end
  function frame:GetParent() return tab end
end

-- Selects bag item id, as a click or Auctionator's next does.
local function Select(id)
  frame.itemInfo = {itemID = id, isCommodity = keyInfo[id].isCommodity, classId = id == 3 and 4 or 7, itemLink = "|Hitem:" .. id .. "::|h"}
  frame.nextItem = id < 4 and {keyName = "g", sortKey = "k" .. (id + 1)} or nil
  frame:UpdateForNewItem()
end

-- The server answers the last search sent for id with n units.
local function Answer(id, n, gear)
  local k = id .. " 0 0 0"
  results[k] = n
  if gear then
    handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(id))
  else
    handler(nil, "COMMODITY_SEARCH_RESULTS_UPDATED", id)
  end
end

-- 1. Item 1's results prefetch item 2; selecting 2 is answered from them.
Reset()
Load()
Select(1)
check(#auctionatorSent == 1 and auctionatorSent[1] == "1 0 0 0", "item 1: Auctionator's own search is sent")
Answer(1, 50)
frame:ProcessCommodityResults(1)
check(#sent == 1 and sent[1].ks == "2 0 0 0" and not sent[1].sell, "item 1's results queue the search of item 2: " .. tostring(sent[1] and sent[1].ks))
Answer(2, 20)
now = now + 3
Select(2)
check(#auctionatorSent == 1, "item 2: Auctionator's search is not sent (" .. #auctionatorSent .. " sent)")
check(#fired == 0 and #providerEvents == 0, "the results are fed on the next frame, not inside DoSearch")
Tick()
check(#providerEvents == 1 and providerEvents[1].event == "COMMODITY_SEARCH_RESULTS_UPDATED" and providerEvents[1].ref == 2, "the listings panel gets item 2's results")
check(#fired == 1 and fired[1].event == "commodity ready" and fired[1].ref == 2 and fired[1].source == Auctionator.AH.Internals.searchScan, "the ready event fires from the search scan, for item 2")
frame:ProcessCommodityResults(2)
local log = AUCTIONATOR_NEUTRAL_HOUSE_PREFETCH.log
check(#log == 2 and log[2].id == 2 and log[2].hit == true and log[1].hit == false, "the log has item 1 searched and item 2 prefetched")

-- 2. Item 2's results prefetch gear item 3 with a sell search; selecting it
-- feeds the item event.
check(#sent == 2 and sent[2].ks == "3 0 0 0" and sent[2].sell, "gear is prefetched with a sell search on the level-0 key")
Answer(3, 2, true)
Select(3)
Tick()
check(#auctionatorSent == 1 and providerEvents[2].event == "ITEM_SEARCH_RESULTS_UPDATED" and fired[2].event == "item ready", "gear: answered from the prefetch with the item events")

-- 3. A post: the timing runs from it, and the posted item's prefetch is dropped.
frame:ProcessItemResults()
check(#sent == 3 and sent[3].ks == "4 0 0 0", "item 3's results prefetch item 4")
Answer(4, 9)
C_AuctionHouse.PostItem({id = 4})
now = now + 1
handler(nil, "AUCTION_HOUSE_THROTTLED_SYSTEM_READY")
Select(4)
check(#auctionatorSent == 2 and auctionatorSent[2] == "4 0 0 0", "an item just posted is searched again, not taken from its prefetch")
now = now + 0.5
frame:ProcessCommodityResults(4)
local e = log[#log]
check(e.id == 4 and e.hit == false and e.post == 1.5 and e.ack == 1, "the post's timing: results 1.5s and the server's answer 1s after it: " .. tostring(e.post) .. ", " .. tostring(e.ack))

-- 4. Too old, results gone, refresh: Auctionator searches.
Reset()
Load()
Select(1)
Answer(1, 5)
frame:ProcessCommodityResults(1)
Answer(2, 5)
now = now + 61
Select(2)
check(#auctionatorSent == 2, "a prefetch over 60s old is not used")
Reset()
Load()
Select(1)
Answer(1, 5)
frame:ProcessCommodityResults(1)
Answer(2, 5)
results["2 0 0 0"] = nil
Select(2)
check(#auctionatorSent == 2, "results the client no longer holds are searched again")
Reset()
Load()
Select(1)
Answer(1, 5)
frame:ProcessCommodityResults(1)
Answer(2, 5)
frame.itemInfo = {itemID = 2, isCommodity = true, classId = 7}
frame:RefreshButtonClicked()
check(#auctionatorSent == 2, "the refresh button always searches")

-- 5. No prefetch without auto select next, with the item key info missing,
-- or with /prefetch off; /prefetch prints a summary.
Reset()
autoNext = false
Load()
Select(1)
Answer(1, 5)
frame:ProcessCommodityResults(1)
check(#sent == 0, "no prefetch without Auctionator's auto select next")
Reset()
keyInfo[2] = nil
Load()
frame.itemInfo = {itemID = 1, isCommodity = true, classId = 7}
frame.nextItem = {keyName = "g", sortKey = "k2"}
frame:UpdateForNewItem()
frame:ProcessCommodityResults(1)
check(#sent == 0, "no prefetch while the next item's key info isn't loaded")
Reset()
Load()
SlashCmdList.AUCTIONATORNEUTRALHOUSEPREFETCH("off")
Select(1)
Answer(1, 5)
frame:ProcessCommodityResults(1)
check(#sent == 0, "/prefetch off stops the prefetch")
check(printed[1] and printed[1]:match("^Prefetch off%."), "/prefetch prints the summary: " .. tostring(printed[1]))

-- 6. The search scan's pending search and a queued prefetch of the same
-- item are dropped when the prefetch answers.
Reset()
Load()
local removed = {}
function Auctionator.AH.Queue:Remove(fn) table.insert(removed, fn) end
local stale = function() end
Auctionator.AH.Internals.searchScan.searchFunc = stale
Select(1)
Answer(1, 5)
frame:ProcessCommodityResults(1)
Answer(2, 5)
Select(2)
Tick()
check(removed[1] == stale and Auctionator.AH.Internals.searchScan.searchFunc == nil, "a search the scan still had queued is dropped")

-- 7. The plan bar: PrefetchSearch searches an item, and a buy view's search
-- while ns.prefetchBuying is set is fed from it.
Reset()
Load()
pns.PrefetchSearch(C_AuctionHouse.MakeItemKey(5), false, true)
check(#sent == 1 and sent[1].ks == "5 0 0 0" and not sent[1].sell, "PrefetchSearch sends a plain search for a commodity")
Answer(5, 40)
local delivered = {}
pns.prefetchBuying = function(k, commodity) table.insert(delivered, {id = k.itemID, commodity = commodity}) end
Auctionator.AH.SendSearchQueryByItemKey(C_AuctionHouse.MakeItemKey(5))
pns.prefetchBuying = nil
check(#auctionatorSent == 0, "the buy view's search is not sent")
check(#delivered == 0, "the results are fed on the next frame")
Tick()
check(#delivered == 1 and delivered[1].id == 5 and delivered[1].commodity, "the buy view is fed item 5's commodity results")
pns.PrefetchSearch(C_AuctionHouse.MakeItemKey(3), true, false)
check(#sent == 2 and sent[2].ks == "3 0 0 0" and sent[2].sell, "PrefetchSearch sends gear's sell search")
Answer(3, 2, true)
pns.prefetchBuying = function(k, commodity) table.insert(delivered, {id = k.itemID, commodity = commodity}) end
Auctionator.AH.SendSellSearchQueryByItemKey(C_AuctionHouse.MakeItemKey(3))
pns.prefetchBuying = nil
Tick()
check(#auctionatorSent == 0 and #delivered == 2 and delivered[2].id == 3 and delivered[2].commodity == false, "gear's sell search is fed from its prefetch")
Auctionator.AH.SendSearchQueryByItemKey(C_AuctionHouse.MakeItemKey(5))
check(#auctionatorSent == 1, "outside the plan bar's open (a refresh after buying) the search is sent")

if failures > 0 then
  io.stderr:write(failures .. " failure(s)\n")
  os.exit(1)
end

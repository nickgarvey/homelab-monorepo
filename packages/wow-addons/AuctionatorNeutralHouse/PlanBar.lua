-- Plan bar: buys the newest bargain list's gear and every item on the buy
-- list one after another from a bar under the auction house in
-- Auctionator's Shopping tab, one key (Space) per step, instead of searching
-- each list item and opening its buy view.
--
-- The bar walks, at the open house (110 at an Alliance auctioneer, 116 at
-- Booty Bay), first the newest bargain list made there in the last 3 hours
-- (AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS, Bargains.lua; those copies sell
-- within the hour), then the buy list's items bought there, commodities and
-- gear (BuyList.lua's ns.buyListInfo), in their lists' order.
--
-- A bargain is one copy of a key ("<id>" or "<id>:<suffix bonus id>") at or
-- under its cap; buy-list gear is its quantity of copies of its key, each at
-- or under its cap (a list line without a key, as when the plan holds two
-- suffixes of one item, buys copies whose name is the line's exact name). The
-- bar opens Auctionator's item buy view on the item (with the sell search on
-- its level-0 key, as the Selling tab searches gear, so every copy is
-- listed), picks the cheapest copy of that exact suffix (or name) at or under
-- the cap, not ours, and opens
-- Auctionator's confirmation for it; Space accepts (C_AuctionHouse.PlaceBid at
-- the buyout) and the bar picks the next copy or moves on.
--
-- A bargain whose copy costs over 35% of its list price is skipped when any
-- other copy of its exact suffix is listed under that list price: ours would
-- sell only after those, and in the replay of 12-01 to 12-10 such buys lost
-- money (docs/wow-forever-auction-house.md, "Bargain method", Copies ahead).
--
-- A commodity opens in Auctionator's commodity buy view; once its listings
-- are in, the quantity is set to the units left to buy that are listed at or
-- under the buy limit, so every unit bought is under the limit. Space then
-- steps through Auctionator's own purchase: Buy now (the server quotes the
-- price), Continue on the wide-price warning, Accept on the confirmation. The
-- bar never accepts a quote whose price per unit is over the limit: it turns
-- red and Accept is left to a click.
--
-- The bar doesn't go from the bargains (or from opening) to a buy list written
-- over 15 minutes ago: it stops and says how old the list is, and "Buy list"
-- opens it anyway. Once on the list it walks on to the end.
--
-- "Buy list" (Ctrl-Space) skips every bargain left and opens the first
-- buy-list item with units left; on a buy-list item the same button is
-- "Bargain", which goes back to the first bargain left, skipped ones
-- included. Skip (Shift-Space) moves on; skipped lines come round again once the rest
-- are done. Every purchase of a line (from the bar or not) counts against it,
-- saved per list in AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR, and the bar moves on
-- when a line is bought. While a line is open the next one's listings are
-- prefetched (Prefetch.lua), so they show at once.
--
-- The commodity view keeps its last listings while it searches, the last
-- item's included, so the bar drops them whenever a search starts: the button
-- offers to buy or skip only on listings of this item, asked for since it
-- opened or was last bought, and waits ("Buying...") between Accept and the
-- server's answer.
--
-- No answer: the server sometimes never answers a request, and nothing in
-- Auctionator gives up on it. After ANSWER_SECONDS without one the bar says so
-- in chat, with the error the client showed since, and goes on: a search can
-- be sent again ("Search again"); a quote is given up as Auctionator does when
-- the price is unavailable, so Buy works again; a bid on a copy no longer
-- counts as bought, so its line comes round again. The next search of that
-- line settles the bid: the copy still listed is picked again, a copy gone
-- counts as bought, so a bid that did go through is not made twice. A
-- commodity purchase with no answer is not counted unless the answer comes
-- late, and chat says to check the mail.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local BUY_KEY, SKIP_KEY, JUMP_KEY = "SPACE", "SHIFT-SPACE", "CTRL-SPACE"
local RED, GREEN = "ff3333", "33ff66"
local BARGAIN_MAX_AGE = 3 * 3600
local PLAN_MAX_AGE = 15 * 60 -- an older buy list is opened only by the "Buy list" button
local CROWDED_MAX_SHARE = 0.35 -- a bargain over this share of its list price needs no copy ahead
local ANSWER_SECONDS = 5
local LOADING, QUOTING, BUYING = "Loading...", "Quoting...", "Buying..."
local WAITS = {[LOADING] = true, [QUOTING] = true, [BUYING] = true}
local HOUSE_NAME = {[110] = "Stormwind", [116] = "Booty Bay"}

local house -- 110 or 116 while an auctioneer is open
local queue = {} -- the lines the bar walks at this house
local index = 1
local bar, text, buyButton, skipButton, jumpButton
local lastResults, overLimit, confirming
local picked -- the copy chosen for the open bargain: result info, or false for none
local ahead -- other copies of the open bargain's suffix under its list price, when they make it a skip
local bids = {} -- auction id -> bargain or gear line, for PlaceBid
local bidOn = {} -- auction ids bid on, not picked again
local unanswered = {} -- auction id -> its line, while its bid waits for the server's answer
local unsure = {} -- auction id -> its line, once that bid got no answer
local buying = false -- a confirmed commodity purchase waits for the server's answer
local stalled = false -- the open line's search got no answer
local waitKey, waitCount = nil, 0 -- the search or quote waited for now, and a count of the waits
local lastError -- {at = GetTime(), text = ...}: the last error the client showed
local Bought

local function Money(copper)
  return GetMoneyString(math.floor(copper + 0.5), true)
end

local function Age(seconds)
  local m = math.floor(seconds / 60)
  return m < 60 and m .. " min" or string.format("%dh %dm", math.floor(m / 60), m % 60)
end

local function Colour(hex, s)
  return "|cff" .. hex .. s .. "|r"
end

local function LevelZeroKey(itemID)
  return {itemID = itemID, itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0}
end

local function KeyString(itemKey)
  return Auctionator.Utilities.ItemKeyString(itemKey)
end

-- The newest bargain list made at this house in the last 3 hours, or nil.
local function BargainList()
  local store = AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS
  local best
  if type(store) == "table" and type(store.lists) == "table" then
    for _, l in ipairs(store.lists) do
      if l.house == house and type(l.created) == "number" and time() - l.created < BARGAIN_MAX_AGE
          and (best == nil or l.created > best.created) then
        best = l
      end
    end
  end
  return best
end

-- Purchases and skips, per list: the buy list by its generated time, the
-- bargain list by its name.
local function Saved()
  local s = AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR
  if type(s) ~= "table" then
    s = {}
    AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = s
  end
  local plan = ns.buyListInfo
  if plan and (type(s.plan) ~= "table" or s.plan.generated ~= plan.generated) then
    s.plan = {generated = plan.generated, bought = {}, skipped = {}}
  end
  return s
end

local function Record(line)
  local s = Saved()
  if line.kind == "bargain" then
    if type(s.bargain) ~= "table" or s.bargain.name ~= line.source then
      s.bargain = {name = line.source, bought = {}, skipped = {}}
    end
    return s.bargain
  end
  return s.plan
end

local function Left(line)
  return line.qty - (Record(line).bought[line.sid] or 0)
end

local function Skipped(line)
  return Record(line).skipped[line.sid]
end

-- Bargains and buy-list gear are bought a copy at a time in the item buy view.
local function ByCopy(line)
  return line.kind ~= "commodity"
end

local function IsCommodity(itemID)
  local info = C_AuctionHouse.GetItemKeyInfo(C_AuctionHouse.MakeItemKey(itemID))
  if info == nil then
    return nil
  end
  return info.isCommodity
end

-- The lines at this house: the bargains, then the buy list's items, gear
-- (its key's suffix, or its exact name with no key) or commodity (nil isCommodity, key info not loaded yet,
-- counts as a commodity until known).
local function BuildQueue()
  queue = {}
  local bargains = BargainList()
  if bargains then
    for _, b in ipairs(bargains.items or {}) do
      local suffix = tonumber(tostring(b.key or ""):match(":(%d+)$")) or 0
      table.insert(queue, {kind = "bargain", sid = tostring(b.key), id = b.id, name = b.name, max = b.cap,
        list = b.list, qty = 1, suffix = suffix, source = bargains.name})
    end
  end
  local plan = ns.buyListInfo
  if plan then
    for _, item in ipairs(plan.items) do
      local buy = item.buy == 116 and 116 or 110
      if buy == house then
        local suffix, byName
        if type(item.key) == "string" then
          suffix = tonumber(item.key:match(":(%d+)$")) or 0
        else
          byName = item.name
        end
        table.insert(queue, {kind = IsCommodity(item.id) == false and "gear" or "commodity", sid = item.id,
          id = item.id, name = item.name, max = item.max, qty = item.qty, source = plan.name,
          suffix = suffix, byName = byName})
      end
    end
  end
end

-- Whether a buy-list item with units left is in the queue.
local function HasBuyList()
  for _, line in ipairs(queue) do
    if line.kind ~= "bargain" and Left(line) > 0 then
      return true
    end
  end
  return false
end

-- The buy list's age in seconds when it is too old to open unasked, or nil.
local function OldPlanAge()
  local plan = ns.buyListInfo
  local age = plan and type(plan.generated) == "number" and time() - plan.generated
  return age and age > PLAN_MAX_AGE and age or nil
end

-- The first line from position `from` with units left and not skipped; when
-- only skipped ones are left, their skips are cleared and they come round.
-- Unless planOK (the bar is on the buy list already, or was asked to open it),
-- an old buy list's items are passed over, and with no bargain left to walk
-- the bar stops there (nil).
local function Find(from, planOK)
  local held = not planOK and OldPlanAge() ~= nil and HasBuyList()
  for pass = 1, 2 do
    for n = 0, #queue - 1 do
      local i = (from - 1 + n) % #queue + 1
      local line = queue[i]
      if Left(line) > 0 and not Skipped(line) and not (held and line.kind ~= "bargain") then
        return i
      end
    end
    if held then
      return nil
    end
    if pass == 1 then
      local any = false
      for _, line in ipairs(queue) do
        if Left(line) > 0 and Skipped(line) then
          Record(line).skipped[line.sid] = nil
          any = true
        end
      end
      if not any then
        return nil
      end
    end
  end
  return nil
end

local function Current()
  return queue[index]
end

local function OnPlan(line)
  return line ~= nil and line.kind ~= "bargain"
end

local function After(i)
  return #queue > 0 and (i % #queue + 1) or 1
end

local function ViewFor(line)
  if ByCopy(line) then
    return AuctionatorBuyItemFrame
  end
  return AuctionatorBuyCommodityFrame
end

local function IsOpen(line)
  local frame = ViewFor(line)
  if not (frame and frame:IsShown()) then
    return false
  end
  if ByCopy(line) then
    return frame.expectedItemKey ~= nil and KeyString(frame.expectedItemKey) == KeyString(LevelZeroKey(line.id))
  end
  return frame.expectedItemID == line.id
end

-- Units listed at or under the limit, from the commodity buy view's results.
local function UnderLimit(frame, line)
  local n = 0
  for _, r in ipairs(frame.results or {}) do
    if r.price > line.max then
      break
    end
    n = n + r.quantity
  end
  return n
end

-- The first bargain with units left, skipped or not, or nil.
local function FirstBargain()
  for i, line in ipairs(queue) do
    if line.kind == "bargain" and Left(line) > 0 then
      return i
    end
  end
  return nil
end

local function Remaining()
  local n = 0
  for _, line in ipairs(queue) do
    if Left(line) > 0 then
      n = n + 1
    end
  end
  return n
end

-- What the button does now, and its label.
local function Step()
  local line = Current()
  if line == nil then
    return nil, "Done"
  end
  local frame = ViewFor(line)
  if frame == nil then
    return nil, "Done"
  end
  if ByCopy(line) then
    if not IsOpen(line) then
      return "open", "Open"
    end
    if picked == nil then
      if stalled then
        return "open", "Search again"
      end
      return nil, LOADING
    end
    if picked == false then
      return "skip", "None ≤ cap: skip"
    end
    if ahead then
      return "skip", ahead .. " under list: skip"
    end
    local dialog = frame.BuyDialog
    if dialog and dialog:IsShown() then
      if dialog.auctionID ~= picked.auctionID or (dialog.price or math.huge) > line.max then
        return nil, "Over cap"
      end
      return "accept", "Accept " .. Money(dialog.price)
    end
    return "confirm", "Buy " .. Money(picked.buyoutAmount)
  end
  if frame.FinalConfirmationDialog and frame.FinalConfirmationDialog:IsShown() then
    if overLimit then
      return nil, "Over limit"
    end
    return "accept", "Accept"
  end
  if frame.WidePriceRangeWarningDialog and frame.WidePriceRangeWarningDialog:IsShown() then
    return "continue", "Continue"
  end
  if frame.waitingForPurchase then
    return nil, QUOTING
  end
  if not IsOpen(line) then
    return "open", "Open"
  end
  if buying then
    return nil, BUYING
  end
  if frame.results == nil then
    if stalled then
      return "open", "Search again"
    end
    return nil, LOADING
  end
  if UnderLimit(frame, line) == 0 then
    return "skip", "None ≤ limit: skip"
  end
  return "buy", "Buy " .. (frame.selectedQuantity or 0)
end

local function NoAnswerMessage(what, at)
  local why = lastError and lastError.at >= at and (" (" .. lastError.text .. ")") or ""
  Auctionator.Utilities.Message("Neutral House plan bar: " .. what .. why)
end

local Refresh, Open

-- Drops the commodity view's listings, which a new search will replace.
local function ForgetListing()
  local frame = AuctionatorBuyCommodityFrame
  if frame and frame:IsShown() then
    frame.results, frame.maxQuantity = nil, nil
    frame:UpdateView()
  end
end

-- The search or quote the button waited for was not answered.
local function OnNoAnswer(line, label, at)
  if select(2, Step()) == label then
    if label == QUOTING then
      -- Cancels the purchase, stops waiting and searches the item again.
      AuctionatorBuyCommodityFrame:OnEvent("COMMODITY_PRICE_UNAVAILABLE")
      ForgetListing()
      NoAnswerMessage("no quote from the server; searching again", at)
    elseif label == BUYING then
      NoAnswerMessage("no answer to the purchase of " .. tostring(line.name)
        .. "; check the mail before buying more", at)
      Open()
    else
      stalled = true
      NoAnswerMessage("no listings from the server for " .. tostring(line.name) .. "; press Search again", at)
    end
  end
  Refresh()
end

-- Times the wait the button shows, from when it starts.
local function Watch(line, label)
  local key = WAITS[label] and (label .. line.kind .. tostring(line.sid)) or nil
  if key == waitKey then
    return
  end
  waitKey = key
  waitCount = waitCount + 1
  if key then
    local count, at = waitCount, GetTime()
    C_Timer.After(ANSWER_SECONDS, function()
      if waitCount == count then
        pcall(OnNoAnswer, line, label, at)
      end
    end)
  end
end

function Refresh()
  if bar == nil then
    return
  end
  local line = Current()
  local action, label = Step()
  Watch(line, label)
  buyButton:SetText(label)
  buyButton:SetEnabled(action ~= nil)
  skipButton:SetEnabled(line ~= nil)
  if line == nil or line.kind == "bargain" then
    jumpButton:SetText("Buy list")
    jumpButton:SetEnabled(HasBuyList())
  else
    jumpButton:SetText("Bargain")
    jumpButton:SetEnabled(FirstBargain() ~= nil)
  end
  local where = HOUSE_NAME[house] or "this house"
  if line == nil then
    if #queue == 0 then
      text:SetText("Nothing to buy at " .. where .. " (no recent bargain list, nothing on the buy list)")
    elseif HasBuyList() and OldPlanAge() then
      text:SetText(string.format("%s is %s old: %sBuy list opens it anyway", ns.buyListInfo.name,
        Colour(RED, Age(OldPlanAge())), house == 110 and "/reload for a newer one, or " or ""))
    else
      text:SetText(Colour(GREEN, "Everything bought or skipped at " .. where))
    end
    return
  end
  local s
  if ByCopy(line) then
    if line.kind == "bargain" then
      s = string.format("%s · %d left · %s at ≤ %s", line.source, Remaining(), line.name, Money(line.max))
    else
      s = string.format("%s · %d left · %s: %d to buy at ≤ %s", line.source, Remaining(), line.name, Left(line),
        Money(line.max))
    end
    if IsOpen(line) and picked and ahead then
      s = s .. " · copy at " .. Money(picked.buyoutAmount) .. " · " .. Colour(RED, string.format(
        "%d other %s of this suffix under its list price %s", ahead, ahead == 1 and "copy" or "copies", Money(line.list)))
    elseif IsOpen(line) and picked then
      s = s .. " · copy at " .. Money(picked.buyoutAmount)
    elseif IsOpen(line) and picked == false then
      s = s .. " · " .. Colour(RED, line.suffix and "no copy of this suffix at or under the cap"
        or "no copy of this exact name at or under the cap")
    end
  else
    s = string.format("%s · %d left · %s: %d to buy at ≤ %s", line.source, Remaining(), line.name, Left(line),
      Money(line.max))
    local frame = ViewFor(line)
    if IsOpen(line) and frame.results then
      s = s .. string.format(" · %d listed at or under", UnderLimit(frame, line))
    end
    if overLimit then
      s = s .. " · " .. Colour(RED, "quote over the limit: cancel it")
    end
  end
  text:SetText(s)
end

-- Whether a copy is the line's: its exact suffix, or with no suffix known
-- (a buy-list line without a key) its exact name.
local function Matches(line, itemLink)
  if type(itemLink) ~= "string" then
    return false
  end
  if line.suffix ~= nil then
    return ns.SuffixOf ~= nil and ns.SuffixOf(itemLink) == line.suffix
  end
  return line.byName ~= nil and itemLink:match("%[(.-)%]") == line.byName
end

-- How many of an item fit in one slot; nil when the client can't say yet.
local function MaxStack(itemID)
  if C_Item and C_Item.GetItemMaxStackSize then
    local ok, n = pcall(C_Item.GetItemMaxStackSize, itemID)
    if ok and type(n) == "number" and n > 0 then
      return n
    end
  end
  local info = (C_Item and C_Item.GetItemInfo) or GetItemInfo
  local n = info and select(8, info(itemID))
  if type(n) == "number" and n > 0 then
    return n
  end
  return nil
end

-- The cheapest copy of the line's exact suffix (or name) at or under its
-- cap, not ours, among the client's results for its level-0 key; false for
-- none. The client groups identical copies of an item that doesn't stack
-- into one result, its quantity the number of copies and its buyout the
-- price of one, so such a result is a copy; a result of a stacking item
-- with a quantity over 1 is a stack, priced for the whole stack, and isn't.
local function PickCopy(line)
  local itemKey = LevelZeroKey(line.id)
  local grouped = MaxStack(line.id) == 1
  local best
  for i = 1, C_AuctionHouse.GetNumItemSearchResults(itemKey) do
    local r = C_AuctionHouse.GetItemSearchResultInfo(itemKey, i)
    if r and r.buyoutAmount and r.buyoutAmount <= line.max and (grouped or (r.quantity or 1) == 1)
        and not bidOn[r.auctionID] and not r.containsOwnerItem and not r.containsAccountItem
        and Matches(line, r.itemLink) and (best == nil or r.buyoutAmount < best.buyoutAmount) then
      best = r
    end
  end
  return best or false
end

-- For a bargain whose copy costs over CROWDED_MAX_SHARE of its list price,
-- how many other copies of its suffix (ours too: they sell first as well)
-- are listed under that list price; nil when none, or when the copy is cheap
-- enough to buy regardless.
local function CopiesAhead(line, copy)
  if line.kind ~= "bargain" or type(line.list) ~= "number" or copy.buyoutAmount <= CROWDED_MAX_SHARE * line.list then
    return nil
  end
  local itemKey = LevelZeroKey(line.id)
  local n = 0
  for i = 1, C_AuctionHouse.GetNumItemSearchResults(itemKey) do
    local r = C_AuctionHouse.GetItemSearchResultInfo(itemKey, i)
    if r and r.auctionID ~= copy.auctionID and r.buyoutAmount and r.buyoutAmount < line.list
        and Matches(line, r.itemLink) then
      n = n + (r.quantity or 1)
    end
  end
  return n > 0 and n or nil
end

local function ConfirmCopy(line)
  bids[picked.auctionID] = line
  local rowData = Auctionator.Search.GetBuyItemResult(picked)
  Auctionator.EventBus:RegisterSource(bar, "AuctionatorNeutralHousePlanBar")
  Auctionator.EventBus:Fire(bar, Auctionator.Buying.Events.ShowItemConfirmation, rowData)
end

local function SameLine(a, b)
  return a ~= nil and b ~= nil and a.kind == b.kind and a.sid == b.sid and a.source == b.source
end

-- How many of the line's unanswered bids went through, by the results just in:
-- those whose copy is no longer listed.
local function SettleBids(line)
  local itemKey = LevelZeroKey(line.id)
  local listed = {}
  for i = 1, C_AuctionHouse.GetNumItemSearchResults(itemKey) do
    local r = C_AuctionHouse.GetItemSearchResultInfo(itemKey, i)
    if r then
      listed[r.auctionID] = true
    end
  end
  local gone = 0
  for id, l in pairs(unsure) do
    if SameLine(l, line) then
      unsure[id] = nil
      if not listed[id] then
        bidOn[id] = true
        gone = gone + 1
      end
    end
  end
  return gone
end

-- The open bargain's results are in (a search or the prefetch): pick its
-- copy and open the confirmation for it.
local function OnItemResults(itemKey)
  local line = Current()
  if line == nil or not ByCopy(line) or picked ~= nil or not IsOpen(line)
      or KeyString(itemKey) ~= KeyString(LevelZeroKey(line.id)) then
    return
  end
  if not C_AuctionHouse.HasFullItemSearchResults(itemKey) and C_AuctionHouse.GetItemSearchResultsQuantity(itemKey) == 0 then
    return
  end
  local gone = SettleBids(line)
  if gone > 0 then
    Bought(line, gone)
    return
  end
  picked = PickCopy(line)
  ahead = picked and CopiesAhead(line, picked) or nil
  if picked and not ahead then
    ConfirmCopy(line)
  end
  Refresh()
end

-- Feeds a buy view the plan bar opened from the prefetch's results.
local function Deliver(itemKey, commodity)
  if commodity then
    local frame = AuctionatorBuyCommodityFrame
    if frame then
      frame:OnEvent("COMMODITY_SEARCH_RESULTS_UPDATED", itemKey.itemID)
    end
  else
    local frame = AuctionatorBuyItemFrame
    if frame and frame.DataProvider then
      frame.DataProvider:OnEvent("ITEM_SEARCH_RESULTS_UPDATED", itemKey)
    end
    OnItemResults(itemKey)
  end
end

local function PrefetchNext()
  local i = #queue > 1 and Find(After(index), OnPlan(Current()))
  if not i or i == index or ns.PrefetchSearch == nil then
    return
  end
  local line = queue[i]
  if ByCopy(line) then
    ns.PrefetchSearch(LevelZeroKey(line.id), true, false)
  else
    ns.PrefetchSearch(C_AuctionHouse.MakeItemKey(line.id), false, true)
  end
end

-- Closes the other buy view before view opens. Auctionator opens one view
-- at a time from its results list, so neither view hides the other: from
-- the bar, a commodity after gear (or gear after a commodity) drew both, one
-- over the other. A view's OnHide shows the Shopping tab's results list
-- again, which view's OnShow hides only when it isn't open already, so an
-- open view hides it here.
local function ShowOnly(view)
  local closed = false
  for _, frame in ipairs({AuctionatorBuyItemFrame, AuctionatorBuyCommodityFrame}) do
    if frame ~= view and frame:IsShown() then
      frame:Hide()
      closed = true
    end
  end
  local parent = closed and view:IsShown() and view:GetParent()
  if parent then
    for _, part in ipairs({parent.ResultsListing, parent.ShoppingResultsInset, parent.ExportCSV}) do
      if part then
        part:Hide()
      end
    end
  end
end

-- Opens the current line in Auctionator's buy view, from the prefetch when
-- it has the listings, and prefetches the next line.
function Open()
  local line = Current()
  if line == nil or ViewFor(line) == nil then
    return
  end
  local itemKey = ByCopy(line) and LevelZeroKey(line.id) or C_AuctionHouse.MakeItemKey(line.id)
  local info = C_AuctionHouse.GetItemKeyInfo(C_AuctionHouse.MakeItemKey(line.id))
  if info == nil then
    -- Not in the client yet: asking loads it, and the next press opens it.
    Refresh()
    return
  end
  if line.kind == "commodity" and not info.isCommodity then
    BuildQueue()
    index = Find(1, true) or (#queue + 1)
    Refresh()
    return
  end
  overLimit, lastResults, picked, ahead = false, nil, nil, nil
  stalled, buying, waitKey = false, false, nil
  ShowOnly(ViewFor(line))
  if not ByCopy(line) then
    -- The last item's, until this one's come in.
    AuctionatorBuyCommodityFrame.results, AuctionatorBuyCommodityFrame.maxQuantity = nil, nil
  end
  ns.prefetchBuying = Deliver
  local ok, err = pcall(function()
    Auctionator.EventBus:RegisterSource(bar, "AuctionatorNeutralHousePlanBar")
    if ByCopy(line) then
      Auctionator.EventBus:Fire(bar, Auctionator.Buying.Events.ShowItemBuy, {itemKey = itemKey}, info)
    else
      Auctionator.EventBus:Fire(bar, Auctionator.Buying.Events.ShowCommodityBuy,
        {itemKey = itemKey, purchaseQuantity = Left(line)}, info)
    end
  end)
  ns.prefetchBuying = nil
  if not ok then
    error(err, 0)
  end
  PrefetchNext()
  Refresh()
end

-- Moves to the next line with units left (the queue rebuilt, as a scan may
-- have made a new bargain list) and opens it; toPlan opens an old buy list too.
local function Advance(toPlan)
  local cur = Current()
  BuildQueue()
  local from = 1
  for i, line in ipairs(queue) do
    if cur and line.kind == cur.kind and line.sid == cur.sid and line.source == cur.source then
      from = After(i)
    end
  end
  local i = Find(from, toPlan or OnPlan(cur))
  if i == nil then
    index = #queue + 1
    for _, frame in ipairs({AuctionatorBuyItemFrame, AuctionatorBuyCommodityFrame}) do
      if frame and frame:IsShown() then
        frame:Hide()
      end
    end
    Refresh()
    return
  end
  index = i
  Open()
end

local function Skip()
  local line = Current()
  if line == nil then
    return
  end
  Record(line).skipped[line.sid] = true
  Advance()
end

-- Skips every bargain left and opens the first buy-list item, however old the
-- list; also from the stop before an old list.
local function SkipBargains()
  local line = Current()
  if OnPlan(line) or not HasBuyList() then
    return
  end
  for _, l in ipairs(queue) do
    if l.kind == "bargain" and Left(l) > 0 then
      Record(l).skipped[l.sid] = true
    end
  end
  Advance(true)
end

-- Goes back from a buy-list item to the first bargain left, clearing the
-- bargains' skips so they are walked again.
local function ToBargains()
  local line = Current()
  local i = FirstBargain()
  if line == nil or line.kind == "bargain" or i == nil then
    return
  end
  for _, l in ipairs(queue) do
    if l.kind == "bargain" then
      Record(l).skipped[l.sid] = nil
    end
  end
  index = i
  Open()
end

-- The jump button: "Buy list" on a bargain, "Bargain" on a buy-list item.
local function Jump()
  local line = Current()
  if line ~= nil and line.kind ~= "bargain" then
    ToBargains()
  else
    SkipBargains()
  end
end

function Bought(line, quantity)
  local r = Record(line)
  r.bought[line.sid] = (r.bought[line.sid] or 0) + quantity
  local cur = Current()
  local same = cur and cur.kind == line.kind and cur.sid == line.sid and bar and bar:IsShown()
  if same and Left(cur) <= 0 then
    Advance()
  elseif same and ByCopy(cur) then
    -- Gear with copies left: search again and pick the next copy.
    Open()
  else
    Refresh()
  end
end

-- Whether a line's purchases are still kept: a newer bargain list replaces
-- the last one's.
local function Kept(line)
  local s = Saved()
  return line.kind ~= "bargain" or (type(s.bargain) == "table" and s.bargain.name == line.source)
end

-- A bid on a copy is sent: it counts as bought unless no answer comes.
local function OnBid(auctionID, line)
  local at = GetTime()
  bidOn[auctionID] = true
  unanswered[auctionID] = line
  C_Timer.After(ANSWER_SECONDS, function()
    if unanswered[auctionID] ~= line then
      return
    end
    unanswered[auctionID] = nil
    if not Kept(line) then
      return
    end
    bidOn[auctionID] = nil
    unsure[auctionID] = line
    local r = Record(line)
    r.bought[line.sid] = math.max(0, (r.bought[line.sid] or 0) - 1)
    NoAnswerMessage("no answer to the bid on " .. tostring(line.name) .. "; it comes round again", at)
    local cur = Current()
    if cur == nil then
      index = Find(1, OnPlan(line)) or (#queue + 1)
    elseif SameLine(cur, line) and picked == false and IsOpen(cur) then
      Open()
      return
    end
    Refresh()
  end)
  Bought(line, 1)
end

-- The server's answer to a bid, in time or late.
local function OnBidAnswer(auctionID)
  if auctionID == nil then
    return
  end
  unanswered[auctionID] = nil
  local line = unsure[auctionID]
  if line then
    unsure[auctionID] = nil
    bidOn[auctionID] = true
    if Kept(line) then
      Bought(line, 1)
    end
  end
end

local function Press()
  local action = Step()
  local line = Current()
  local frame = line and ViewFor(line)
  if action == "open" then
    Open()
  elseif action == "skip" then
    Skip()
  elseif action == "confirm" then
    ConfirmCopy(line)
  elseif action == "accept" and ByCopy(line) then
    frame.BuyDialog:BuyClicked()
  elseif action == "buy" then
    frame:BuyClicked()
  elseif action == "continue" then
    frame.WidePriceRangeWarningDialog:StartPurchase()
  elseif action == "accept" then
    frame.FinalConfirmationDialog:ConfirmPurchase()
  end
  Refresh()
end

-- After the commodity buy view's listings come in, the quantity is set once
-- to the units left that are listed at or under the limit.
local function OnUpdateView(frame)
  local line = Current()
  if line == nil or line.kind ~= "commodity" or frame.expectedItemID ~= line.id or frame.results == nil
      or frame.results == lastResults or frame.waitingForPurchase
      or (frame.FinalConfirmationDialog and frame.FinalConfirmationDialog:IsShown()) then
    -- (A quote is for the quantity asked, so that stays until it is settled.)
    Refresh()
    return
  end
  lastResults = frame.results
  local n = math.min(Left(line), UnderLimit(frame, line))
  if n > 0 and frame.selectedQuantity ~= n then
    frame.selectedQuantity = n
    frame:UpdateView()
  end
  Refresh()
end

-- The quote: a price per unit over the limit is never accepted by the bar.
local function OnQuote(details)
  local line = Current()
  overLimit = line ~= nil and line.kind == "commodity" and details.itemID == line.id and details.unitPrice > line.max
  Refresh()
end

-- A purchase or a quote ended: the view searches its item again.
local function OnPurchaseEnded()
  buying = false
  local line = Current()
  if line and line.kind == "commodity" and IsOpen(line) then
    ForgetListing()
  end
  Refresh()
end

local function OnPurchased()
  local c = confirming
  confirming = nil
  OnPurchaseEnded()
  if c == nil then
    return
  end
  for _, line in ipairs(queue) do
    if line.kind == "commodity" and line.id == c.id then
      Bought(line, c.quantity)
      return
    end
  end
  -- A buy-list item not walked at this house still counts.
  local plan = Saved().plan
  if plan then
    plan.bought[c.id] = (plan.bought[c.id] or 0) + c.quantity
  end
end

local function Bind()
  if bar and bar:IsShown() then
    SetOverrideBindingClick(bar, true, BUY_KEY, buyButton:GetName())
    SetOverrideBindingClick(bar, true, SKIP_KEY, skipButton:GetName())
    SetOverrideBindingClick(bar, true, JUMP_KEY, jumpButton:GetName())
  end
end

local function CreateBar()
  local parent = AuctionatorShoppingFrame
  if bar or parent == nil then
    return bar ~= nil
  end
  bar = CreateFrame("Frame", "AuctionatorNeutralHousePlanBar", parent, "BackdropTemplate")
  bar:SetSize(760, 34)
  bar:SetPoint("TOP", AuctionHouseFrame, "BOTTOM", 0, -34)
  if bar.SetBackdrop then
    bar:SetBackdrop({bgFile = "Interface/Tooltips/UI-Tooltip-Background",
      edgeFile = "Interface/Tooltips/UI-Tooltip-Border", edgeSize = 12,
      insets = {left = 3, right = 3, top = 3, bottom = 3}})
    bar:SetBackdropColor(0, 0, 0, 0.85)
  end
  skipButton = CreateFrame("Button", "AuctionatorNeutralHousePlanSkip", bar, "UIPanelButtonTemplate")
  skipButton:SetSize(70, 22)
  skipButton:SetPoint("RIGHT", bar, "RIGHT", -8, 0)
  skipButton:SetText("Skip")
  skipButton:SetScript("OnClick", function() pcall(Skip) end)
  buyButton = CreateFrame("Button", "AuctionatorNeutralHousePlanBuy", bar, "UIPanelButtonTemplate")
  buyButton:SetSize(130, 22)
  buyButton:SetPoint("RIGHT", skipButton, "LEFT", -6, 0)
  buyButton:SetScript("OnClick", function()
    local ok, err = pcall(Press)
    if not ok then
      Auctionator.Utilities.Message("Neutral House plan bar: " .. tostring(err))
    end
  end)
  text = bar:CreateFontString(nil, "ARTWORK", "GameFontHighlightSmall")
  text:SetPoint("LEFT", bar, "LEFT", 10, 0)
  jumpButton = CreateFrame("Button", "AuctionatorNeutralHousePlanJump", bar, "UIPanelButtonTemplate")
  jumpButton:SetSize(80, 22)
  jumpButton:SetPoint("RIGHT", buyButton, "LEFT", -6, 0)
  jumpButton:SetText("Buy list")
  jumpButton:SetScript("OnClick", function() pcall(Jump) end)
  text:SetPoint("RIGHT", jumpButton, "LEFT", -8, 0)
  text:SetJustifyH("LEFT")
  bar:SetScript("OnShow", function()
    Bind()
    -- A scan since the last show may have made a new bargain list.
    local cur = Current()
    BuildQueue()
    index = Find(1) or (#queue + 1)
    for i, line in ipairs(queue) do
      if cur and line.kind == cur.kind and line.sid == cur.sid and Left(line) > 0 and not Skipped(line) then
        index = i
      end
    end
    Refresh()
  end)
  bar:SetScript("OnHide", function() ClearOverrideBindings(bar) end)
  return true
end

local hooked = false
local function HookViews()
  if hooked or AuctionatorBuyCommodityFrame == nil or AuctionatorBuyItemFrame == nil then
    return
  end
  hooked = true
  local frame = AuctionatorBuyCommodityFrame
  hooksecurefunc(frame, "UpdateView", function(f) pcall(OnUpdateView, f) end)
  hooksecurefunc(frame, "Hide", function() pcall(Refresh) end)
  if frame.ForceStartPurchase then
    hooksecurefunc(frame, "ForceStartPurchase", function() pcall(Refresh) end)
  end
  if frame.FinalConfirmationDialog then
    hooksecurefunc(frame.FinalConfirmationDialog, "SetDetails", function(_, details) pcall(OnQuote, details) end)
    hooksecurefunc(frame.FinalConfirmationDialog, "Hide", function() overLimit = false; pcall(Refresh) end)
  end
  if frame.WidePriceRangeWarningDialog then
    hooksecurefunc(frame.WidePriceRangeWarningDialog, "SetDetails", function() pcall(Refresh) end)
  end
  local item = AuctionatorBuyItemFrame
  hooksecurefunc(item, "Hide", function() pcall(Refresh) end)
  if item.BuyDialog then
    hooksecurefunc(item.BuyDialog, "Show", function() pcall(Refresh) end)
    hooksecurefunc(item.BuyDialog, "Hide", function() pcall(Refresh) end)
  end
end

-- An auctioneer opened: the house, the queue, the bar. Auctionator builds
-- its Shopping frame when the auction house first shows, so the bar waits
-- for it (tries every half second, ten times).
local function OnAuctionHouse(tries)
  local faction = UnitFactionGroup("npc")
  if faction == "Alliance" then
    house = 110
  elseif faction == "Horde" then
    house = nil
  else
    house = 116
  end
  if house == nil then
    return
  end
  if not CreateBar() then
    tries = (tries or 0) + 1
    if tries <= 10 then
      C_Timer.After(0.5, function() pcall(OnAuctionHouse, tries) end)
    end
    return
  end
  HookViews()
  BuildQueue()
  index = Find(1) or (#queue + 1)
  overLimit, lastResults, picked, ahead = false, nil, nil, nil
  stalled, buying, waitKey = false, false, nil
  if AuctionatorShoppingFrame:IsShown() then
    bar:Show()
    Bind()
  end
  Refresh()
end

-- Searches for gear on its level-0 key while the item buy view shows it are
-- sent as the sell search, which lists every copy (as the Selling tab
-- searches gear); the bar opens bargains on that key.
local function RedirectGearSearch()
  local original = Auctionator.AH.SendSearchQueryByItemKey
  local sell = Auctionator.AH.SendSellSearchQueryByItemKey
  if type(original) ~= "function" or type(sell) ~= "function" then
    return
  end
  Auctionator.AH.SendSearchQueryByItemKey = function(itemKey, sorts, ...)
    local frame = AuctionatorBuyItemFrame
    if type(itemKey) == "table" and itemKey.itemLevel == 0 and frame and frame:IsShown()
        and frame.expectedItemKey and KeyString(frame.expectedItemKey) == KeyString(itemKey)
        and IsCommodity(itemKey.itemID) == false then
      return Auctionator.AH.SendSellSearchQueryByItemKey(itemKey, sorts, ...)
    end
    return original(itemKey, sorts, ...)
  end
end

if Auctionator.AH and Auctionator.Utilities and Auctionator.Utilities.ItemKeyString then
  RedirectGearSearch()
end

local events = CreateFrame("Frame")
events:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
events:RegisterEvent("COMMODITY_PURCHASE_SUCCEEDED")
events:RegisterEvent("COMMODITY_PURCHASE_FAILED")
events:RegisterEvent("COMMODITY_PRICE_UNAVAILABLE")
events:RegisterEvent("ITEM_SEARCH_RESULTS_UPDATED")
events:RegisterEvent("UI_ERROR_MESSAGE")
pcall(events.RegisterEvent, events, "AUCTION_HOUSE_PURCHASE_COMPLETED")
events:SetScript("OnEvent", function(_, event, arg, arg2)
  if event == "PLAYER_INTERACTION_MANAGER_FRAME_SHOW" then
    if arg == Enum.PlayerInteractionType.Auctioneer then
      -- After Auctionator has built its frames.
      C_Timer.After(0, function() pcall(OnAuctionHouse) end)
    end
  elseif event == "COMMODITY_PURCHASE_SUCCEEDED" then
    pcall(OnPurchased)
  elseif event == "COMMODITY_PURCHASE_FAILED" then
    confirming = nil
    pcall(OnPurchaseEnded)
  elseif event == "COMMODITY_PRICE_UNAVAILABLE" then
    pcall(OnPurchaseEnded)
  elseif event == "ITEM_SEARCH_RESULTS_UPDATED" and type(arg) == "table" then
    pcall(OnItemResults, arg)
  elseif event == "AUCTION_HOUSE_PURCHASE_COMPLETED" then
    pcall(OnBidAnswer, arg)
  elseif event == "UI_ERROR_MESSAGE" then
    lastError = {at = GetTime(), text = tostring(arg2 or arg)}
  end
end)

-- Every confirmed purchase of a buy-list commodity counts against its
-- quantity once the server says it succeeded; a bid on a copy (bargain or gear)
-- counts at once, until no answer comes (OnBid).
hooksecurefunc(C_AuctionHouse, "ConfirmCommoditiesPurchase", function(itemID, quantity)
  if ns.buyList and ns.buyList[itemID] then
    confirming = {id = itemID, quantity = quantity}
    local line = Current()
    buying = line ~= nil and line.kind == "commodity" and line.id == itemID
  end
end)
hooksecurefunc(C_AuctionHouse, "PlaceBid", function(auctionID)
  local line = bids[auctionID]
  if line then
    bids[auctionID] = nil
    pcall(OnBid, auctionID, line)
  end
end)

ns.planBar = {Press = Press, Skip = Skip, SkipBargains = SkipBargains, ToBargains = ToBargains,
  OnAuctionHouse = OnAuctionHouse}

-- Unit test of AuctionatorNeutralHouse's PlanBar.lua against a fake
-- Auctionator commodity buy frame and C_AuctionHouse, for the flake check.
--
--   lua planbar-test.lua <AuctionatorNeutralHouse/PlanBar.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  io.write((cond and "ok    " or "FAIL  ") .. what .. "\n")
  if not cond then failures = failures + 1 end
end

local ns, timers, handler, fired, prefetched, bindings, buyClicks, confirms, commodity, npcFaction, frames

local function Tick()
  local t = timers
  timers = {}
  for _, fn in ipairs(t) do fn() end
end

-- A fake frame: shown state, scripts, text.
local function Frame(name)
  local f = {name = name, shown = true, scripts = {}}
  function f:SetSize() end
  function f:SetPoint() end
  function f:SetBackdrop() end
  function f:SetBackdropColor() end
  function f:SetJustifyH() end
  function f:SetText(t) self.text = t end
  function f:SetEnabled(e) self.enabled = e end
  function f:GetName() return self.name end
  function f:IsShown() return self.shown end
  function f:Show() self.shown = true; if self.scripts.OnShow then self.scripts.OnShow(self) end end
  function f:Hide() self.shown = false; if self.scripts.OnHide then self.scripts.OnHide(self) end end
  function f:SetScript(k, fn) self.scripts[k] = fn end
  function f:RegisterEvent() end
  function f:CreateFontString() return Frame() end
  if name then _G[name] = f; frames[name] = f end
  return f
end

local function hooksecurefuncFake(t, name, fn)
  local orig = t[name]
  t[name] = function(...) local r = orig(...) fn(...) return r end
end

local LIST = {
  generated = 500, name = "Plan: Dec 11, 19:35",
  items = {
    {id = 1, name = "Kilt", qty = 1, max = 6000, buy = 110},          -- gear: not a commodity
    {id = 2, name = "Elixir", qty = 16, max = 3653, buy = 110},
    {id = 3, name = "Gloves", qty = 1, max = 4100, buy = 116},        -- bought at Booty Bay
    {id = 4, name = "Essence", qty = 3, max = 37775, buy = 110},
    {id = 5, name = "Tea", qty = 10, max = 1454, buy = 110},
  },
}

local buyFrame

local function Reset()
  ns, timers, fired, prefetched, bindings, buyClicks, confirms, frames = {}, {}, {}, {}, {}, 0, {}, {}
  commodity = {[1] = false, [2] = true, [3] = true, [4] = true, [5] = true}
  npcFaction = "Alliance"
  AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = nil
  ns.buyListInfo = LIST
  ns.buyList = {}
  for _, item in ipairs(LIST.items) do ns.buyList[item.id] = item end
  ns.PrefetchCommodity = function(id) table.insert(prefetched, id) end
  C_Timer = {After = function(_, fn) table.insert(timers, fn) end}
  function GetMoneyString(c) return c .. "c" end
  function UnitFactionGroup() return npcFaction end
  function CreateFrame(_, name)
    local f = Frame(name)
    if name == nil and handler == nil then end
    local set = f.SetScript
    function f:SetScript(k, fn)
      set(self, k, fn)
      if k == "OnEvent" then handler = fn end
    end
    return f
  end
  hooksecurefunc = hooksecurefuncFake
  function SetOverrideBindingClick(_, _, key, button) bindings[key] = button end
  function ClearOverrideBindings() bindings = {} end
  C_AuctionHouse = {
    MakeItemKey = function(id) return {itemID = id, itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0} end,
    GetItemKeyInfo = function(k) local c = commodity[k.itemID]; if c == nil then return nil end return {isCommodity = c} end,
    ConfirmCommoditiesPurchase = function(id, q) table.insert(confirms, {id = id, q = q}) end,
  }
  Auctionator = {
    Constants = {IsForever = true},
    Utilities = {Message = function() end},
    Buying = {Events = {ShowCommodityBuy = "show commodity buy"}},
    EventBus = {
      RegisterSource = function() end,
      Fire = function(_, _, event, rowData, info)
        table.insert(fired, {event = event, rowData = rowData, info = info})
        -- Auctionator's buy frame opens on the event and starts its search.
        buyFrame:Show()
        buyFrame.expectedItemID = rowData.itemKey.itemID
        buyFrame.selectedQuantity = rowData.purchaseQuantity
        buyFrame.results = nil
        buyFrame.searchedWhilePrefetchBuying = ns.prefetchBuying == buyFrame
      end,
    },
  }
  AuctionHouseFrame = Frame("AuctionHouseFrame")
  AuctionatorShoppingFrame = Frame("AuctionatorShoppingFrame")
  buyFrame = Frame("AuctionatorBuyCommodityFrame")
  buyFrame.shown = false
  function buyFrame:UpdateView() self.views = (self.views or 0) + 1 end
  function buyFrame:BuyClicked() buyClicks = buyClicks + 1 end
  buyFrame.FinalConfirmationDialog = Frame()
  buyFrame.FinalConfirmationDialog.shown = false
  function buyFrame.FinalConfirmationDialog:SetDetails(d) self.details = d; self.shown = true end
  function buyFrame.FinalConfirmationDialog:ConfirmPurchase()
    C_AuctionHouse.ConfirmCommoditiesPurchase(self.details.itemID, self.details.quantity)
    self:Hide()
  end
  buyFrame.WidePriceRangeWarningDialog = Frame()
  buyFrame.WidePriceRangeWarningDialog.shown = false
  function buyFrame.WidePriceRangeWarningDialog:SetDetails() self.shown = true end
end

local function Load()
  handler = nil
  assert(loadfile(path))("AuctionatorNeutralHouse", ns)
  handler(nil, "AUCTION_HOUSE_SHOW")
  Tick()
end

local function Results(rows)
  buyFrame.results = rows
  buyFrame:UpdateView()
end

local bar = function() return frames.AuctionatorNeutralHousePlanBar end
local buy = function() return frames.AuctionatorNeutralHousePlanBuy end
local function Press() buy().scripts.OnClick() end

-- 1. At 110 the bar walks the commodities bought there: 2, 4, 5.
Reset()
Load()
check(bar() ~= nil and bar():IsShown(), "the bar is made under the Shopping frame")
check(bindings.SPACE == "AuctionatorNeutralHousePlanBuy" and bindings["SHIFT-SPACE"] == "AuctionatorNeutralHousePlanSkip", "Space and Shift-Space are bound to Buy and Skip")
check(buy().text == "Open", "the button starts at Open: " .. tostring(buy().text))
Press()
check(#fired == 1 and fired[1].rowData.itemKey.itemID == 2 and fired[1].rowData.purchaseQuantity == 16, "Open shows item 2 (the gear item 1 and the Booty Bay item 3 are left out) for 16")
check(buyFrame.searchedWhilePrefetchBuying, "the buy frame's search runs while ns.prefetchBuying is set, so a prefetch can answer it")
check(ns.prefetchBuying == nil, "ns.prefetchBuying is cleared after")
check(prefetched[1] == 4, "the next item, 4, is prefetched")

-- 2. Listings in: the quantity is the units left at or under the limit.
Results({{price = 3000, quantity = 5}, {price = 3653, quantity = 4}, {price = 4000, quantity = 30}})
check(buyFrame.selectedQuantity == 9, "quantity set to the 9 units at or under 36s 53c: " .. tostring(buyFrame.selectedQuantity))
check(buy().text == "Buy 9", "the button says Buy 9: " .. tostring(buy().text))
local views = buyFrame.views
buyFrame:UpdateView()
check(buyFrame.views == views + 1 and buyFrame.selectedQuantity == 9, "the quantity is set once per listing, not on every update")
buyFrame.selectedQuantity = 4
buyFrame:UpdateView()
check(buyFrame.selectedQuantity == 4, "a quantity typed by hand stays")
buyFrame.selectedQuantity = 9

-- 3. Buy, quote, Accept; the purchase counts and the item stays (7 left).
Press()
check(buyClicks == 1, "Buy presses Auctionator's Buy now")
buyFrame.FinalConfirmationDialog:SetDetails({itemID = 2, quantity = 9, unitPrice = 3400, total = 30600})
check(buy().text == "Accept", "the quote turns the button to Accept: " .. tostring(buy().text))
Press()
check(#confirms == 1 and confirms[1].id == 2 and confirms[1].q == 9, "Accept confirms Auctionator's purchase of 9")
handler(nil, "COMMODITY_PURCHASE_SUCCEEDED")
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.bought[2] == 9, "the 9 count against item 2")
check(#fired == 1, "7 left: the bar stays on item 2")
Results({{price = 4000, quantity = 30}})
check(buy().text == "None ≤ limit: skip", "nothing left at the limit: the button skips: " .. tostring(buy().text))
Press()
check(#fired == 2 and fired[2].rowData.itemKey.itemID == 4, "skipping opens item 4")

-- 4. A quote over the limit is never accepted.
Results({{price = 37000, quantity = 3}})
Press()
buyFrame.FinalConfirmationDialog:SetDetails({itemID = 4, quantity = 3, unitPrice = 38000, total = 114000})
check(buy().text == "Over limit" and not buy().enabled, "a quote over the limit disables the button")
Press()
check(#confirms == 1, "and the bar does not accept it")
buyFrame.FinalConfirmationDialog:Hide()

-- 5. Buying an item's last units moves on; at the end skipped items come round.
buyFrame.FinalConfirmationDialog:SetDetails({itemID = 4, quantity = 3, unitPrice = 37000, total = 111000})
Press()
handler(nil, "COMMODITY_PURCHASE_SUCCEEDED")
check(#fired == 3 and fired[3].rowData.itemKey.itemID == 5, "item 4 bought out: item 5 opens")
frames.AuctionatorNeutralHousePlanSkip.scripts.OnClick()
check(#fired == 4 and fired[4].rowData.itemKey.itemID == 2 and fired[4].rowData.purchaseQuantity == 7, "after the last item, skipped item 2 comes round for its 7 left")

-- 6. The counts are kept per list across a reload; a new list starts over.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {generated = 500, bought = {[2] = 16}, skipped = {}}
Load()
Press()
check(fired[1].rowData.itemKey.itemID == 4, "item 2 bought out before the reload: the bar starts at item 4")
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {generated = 400, bought = {[2] = 16}, skipped = {}}
Load()
Press()
check(fired[1].rowData.itemKey.itemID == 2, "counts from another list are dropped")

-- 7. At Booty Bay only the items bought there; no bar for Horde.
Reset()
npcFaction = "Neutral"
Load()
Press()
check(fired[1].rowData.itemKey.itemID == 3, "at Booty Bay the bar walks the items bought at 116")
Reset()
npcFaction = "Neutral"
commodity[3] = false
Load()
check(bar():IsShown() and buy().text == "Done" and not buy().enabled, "nothing to buy at this house: the bar still shows, its button off")
Reset()
npcFaction = "Horde"
Load()
check(bar() == nil, "no bar at a Horde auctioneer")

-- 8. Purchases outside the bar count too; failures don't.
Reset()
Load()
C_AuctionHouse.ConfirmCommoditiesPurchase(5, 4)
handler(nil, "COMMODITY_PURCHASE_FAILED")
handler(nil, "COMMODITY_PURCHASE_SUCCEEDED")
check((AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.bought[5] or 0) == 0, "a failed purchase doesn't count")
C_AuctionHouse.ConfirmCommoditiesPurchase(5, 4)
handler(nil, "COMMODITY_PURCHASE_SUCCEEDED")
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.bought[5] == 4, "a purchase from the shopping list counts")

if failures > 0 then
  io.stderr:write(failures .. " failure(s)\n")
  os.exit(1)
end

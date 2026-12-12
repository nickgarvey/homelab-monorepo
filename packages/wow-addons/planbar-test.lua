-- Unit test of AuctionatorNeutralHouse's PlanBar.lua against fake
-- Auctionator buy views and C_AuctionHouse, for the flake check.
--
--   lua planbar-test.lua <AuctionatorNeutralHouse/PlanBar.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  io.write((cond and "ok    " or "FAIL  ") .. what .. "\n")
  if not cond then failures = failures + 1 end
end

local ns, timers, handler, fired, prefetched, bindings, buyClicks, confirms, bidsPlaced, commodity, npcFaction, frames
local itemResults, now

local function Tick()
  local t = timers
  timers = {}
  for _, fn in ipairs(t) do fn() end
end

local function KS(k)
  return k.itemID .. " " .. k.itemSuffix .. " " .. k.itemLevel .. " " .. k.battlePetSpeciesID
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
  function f:SetScript(k, fn)
    self.scripts[k] = fn
    if k == "OnEvent" then handler = fn end
  end
  function f:RegisterEvent() end
  function f:CreateFontString() local fs = Frame(); frames.text = fs; return fs end
  if name then _G[name] = f; frames[name] = f end
  return f
end

local LIST = {
  generated = 500, name = "Plan: Dec 11, 19:35",
  items = {
    {id = 2, name = "Elixir", qty = 16, max = 3653, buy = 110},
    {id = 3, name = "Gloves", qty = 1, max = 4100, buy = 116},        -- bought at Booty Bay
    {id = 4, name = "Essence", qty = 3, max = 37775, buy = 110},
    {id = 5, name = "Tea", qty = 10, max = 1454, buy = 110},
    {id = 1, name = "Kilt", qty = 2, max = 6000, buy = 110, key = "1:200"}, -- gear: not a commodity
  },
}
-- The list with only its 110 commodity: nothing on it is bought at Booty Bay.
local LIST110 = {generated = LIST.generated, name = LIST.name, items = {LIST.items[1]}}

local buyFrame, itemFrame

local function Reset()
  ns, timers, fired, prefetched, bindings, buyClicks, confirms, bidsPlaced, frames = {}, {}, {}, {}, {}, 0, {}, {}, {}
  itemResults, now = {}, 10000
  commodity = {[1] = false, [2] = true, [3] = true, [4] = true, [5] = true, [9917] = false, [7459] = false}
  npcFaction = "Alliance"
  AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = nil
  AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = nil
  ns.buyListInfo = LIST
  ns.buyList = {}
  for _, item in ipairs(LIST.items) do ns.buyList[item.id] = item end
  ns.PrefetchSearch = function(k, sell, c) table.insert(prefetched, {id = k.itemID, sell = sell, commodity = c}) end
  -- An item link's suffix bonus id, as Advice.lua's: "item:<id>:s<bonus>" here.
  ns.SuffixOf = function(link) return tonumber(link:match(":s(%d+)")) or 0 end
  Enum = {PlayerInteractionType = {Auctioneer = 21}}
  function time() return now end
  C_Timer = {After = function(_, fn) table.insert(timers, fn) end}
  function GetMoneyString(c) return c .. "c" end
  function UnitFactionGroup() return npcFaction end
  function CreateFrame(_, name) return Frame(name) end
  function hooksecurefunc(t, name, fn)
    local orig = t[name]
    t[name] = function(...) local r = orig(...) fn(...) return r end
  end
  function SetOverrideBindingClick(_, _, key, button) bindings[key] = button end
  function ClearOverrideBindings() bindings = {} end
  C_AuctionHouse = {
    MakeItemKey = function(id) return {itemID = id, itemLevel = 0, itemSuffix = 0, battlePetSpeciesID = 0} end,
    GetItemKeyInfo = function(k) local c = commodity[k.itemID]; if c == nil then return nil end return {isCommodity = c} end,
    ConfirmCommoditiesPurchase = function(id, q) table.insert(confirms, {id = id, q = q}) end,
    PlaceBid = function(id, price) table.insert(bidsPlaced, {id = id, price = price}) end,
    GetNumItemSearchResults = function(k) return #(itemResults[KS(k)] or {}) end,
    GetItemSearchResultInfo = function(k, i) return itemResults[KS(k)][i] end,
    HasFullItemSearchResults = function(k) return itemResults[KS(k)] ~= nil end,
    GetItemSearchResultsQuantity = function(k) return #(itemResults[KS(k)] or {}) end,
  }
  Auctionator = {
    Constants = {IsForever = true},
    Utilities = {Message = function() end, ItemKeyString = KS},
    Search = {GetBuyItemResult = function(r) return {auctionID = r.auctionID, price = r.buyoutAmount, itemLink = r.itemLink} end},
    Buying = {Events = {ShowCommodityBuy = "show commodity buy", ShowItemBuy = "show item buy", ShowItemConfirmation = "show item confirmation"}},
    AH = {
      SendSearchQueryByItemKey = function(k) table.insert(fired, {event = "plain search", ref = KS(k)}) end,
      SendSellSearchQueryByItemKey = function(k) table.insert(fired, {event = "sell search", ref = KS(k)}) end,
    },
    EventBus = {
      RegisterSource = function() end,
      Fire = function(_, _, event, rowData, info)
        table.insert(fired, {event = event, rowData = rowData, info = info})
        if event == "show commodity buy" then
          buyFrame:Show()
          buyFrame.expectedItemID = rowData.itemKey.itemID
          buyFrame.selectedQuantity = rowData.purchaseQuantity
          buyFrame.results = nil
          buyFrame.searchedWhilePrefetchBuying = type(ns.prefetchBuying) == "function"
        elseif event == "show item buy" then
          itemFrame:Show()
          itemFrame.expectedItemKey = rowData.itemKey
          itemFrame.searchedWhilePrefetchBuying = type(ns.prefetchBuying) == "function"
          Auctionator.AH.SendSearchQueryByItemKey(rowData.itemKey)
        elseif event == "show item confirmation" then
          itemFrame.BuyDialog.auctionID = rowData.auctionID
          itemFrame.BuyDialog.price = rowData.price
          itemFrame.BuyDialog:Show()
        end
      end,
    },
  }
  AuctionHouseFrame = Frame("AuctionHouseFrame")
  AuctionatorShoppingFrame = Frame("AuctionatorShoppingFrame")
  -- The Shopping tab's results list, which each buy view hides while it
  -- shows and shows again when it hides (Auctionator's OnShow and OnHide).
  AuctionatorShoppingFrame.ResultsListing = Frame()
  buyFrame = Frame("AuctionatorBuyCommodityFrame")
  buyFrame.shown = false
  function buyFrame:UpdateView() self.views = (self.views or 0) + 1 end
  function buyFrame:BuyClicked() buyClicks = buyClicks + 1 end
  function buyFrame:OnEvent(e, ref) self.fedEvent = {e, ref} end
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
  itemFrame = Frame("AuctionatorBuyItemFrame")
  itemFrame.shown = false
  for _, view in ipairs({buyFrame, itemFrame}) do
    function view:GetParent() return AuctionatorShoppingFrame end
    view.scripts.OnShow = function() AuctionatorShoppingFrame.ResultsListing:Hide() end
    view.scripts.OnHide = function() AuctionatorShoppingFrame.ResultsListing:Show() end
  end
  itemFrame.DataProvider = {OnEvent = function(_, e, ref) itemFrame.providerFed = {e, ref} end}
  itemFrame.BuyDialog = Frame()
  itemFrame.BuyDialog.shown = false
  function itemFrame.BuyDialog:BuyClicked()
    C_AuctionHouse.PlaceBid(self.auctionID, self.price)
    self:Hide()
  end
end

local function Load()
  handler = nil
  assert(loadfile(path))("AuctionatorNeutralHouse", ns)
  handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
  Tick()
end

local function Results(rows)
  buyFrame.results = rows
  buyFrame:UpdateView()
end

local bar = function() return frames.AuctionatorNeutralHousePlanBar end
local buy = function() return frames.AuctionatorNeutralHousePlanBuy end
local function Press() buy().scripts.OnClick() end
local function Shown(event)
  local out = {}
  for _, f in ipairs(fired) do
    if f.event == event then table.insert(out, f) end
  end
  return out
end

-- 1. At 110 the bar walks the commodities bought there: 2, 4, 5.
Reset()
Load()
check(bar() ~= nil and bar():IsShown(), "the bar is made under the Shopping frame")
check(bindings.SPACE == "AuctionatorNeutralHousePlanBuy" and bindings["SHIFT-SPACE"] == "AuctionatorNeutralHousePlanSkip", "Space and Shift-Space are bound to Buy and Skip")
check(buy().text == "Open", "the button starts at Open: " .. tostring(buy().text))
Press()
local shows = Shown("show commodity buy")
check(#shows == 1 and shows[1].rowData.itemKey.itemID == 2 and shows[1].rowData.purchaseQuantity == 16, "Open shows item 2 (Booty Bay item 3 left out) for 16")
check(buyFrame.searchedWhilePrefetchBuying, "the buy view opens while ns.prefetchBuying is set, so a prefetch can answer its search")
check(ns.prefetchBuying == nil, "ns.prefetchBuying is cleared after")
check(prefetched[1] and prefetched[1].id == 4 and prefetched[1].commodity and not prefetched[1].sell, "the next item, 4, is prefetched as a commodity")

-- 2. Listings in: the quantity is the units left at or under the limit.
Results({{price = 3000, quantity = 5}, {price = 3653, quantity = 4}, {price = 4000, quantity = 30}})
check(buyFrame.selectedQuantity == 9, "quantity set to the 9 units at or under the limit: " .. tostring(buyFrame.selectedQuantity))
check(buy().text == "Buy 9", "the button says Buy 9: " .. tostring(buy().text))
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
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.plan.bought[2] == 9, "the 9 count against item 2")
check(#Shown("show commodity buy") == 1, "7 left: the bar stays on item 2")
Results({{price = 4000, quantity = 30}})
check(buy().text == "None ≤ limit: skip", "nothing left at the limit: the button skips: " .. tostring(buy().text))
Press()
shows = Shown("show commodity buy")
check(#shows == 2 and shows[2].rowData.itemKey.itemID == 4, "skipping opens item 4")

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
shows = Shown("show commodity buy")
check(#shows == 3 and shows[3].rowData.itemKey.itemID == 5, "item 4 bought out: item 5 opens")
frames.AuctionatorNeutralHousePlanSkip.scripts.OnClick()
local items = Shown("show item buy")
check(#items == 1 and items[1].rowData.itemKey.itemID == 1, "after the commodities, the buy list's gear (item 1) opens in the item buy view")
check(itemFrame:IsShown() and not buyFrame:IsShown() and not AuctionatorShoppingFrame.ResultsListing:IsShown(),
  "gear after a commodity: the commodity view closes, and the results list stays hidden under the item view")
frames.AuctionatorNeutralHousePlanSkip.scripts.OnClick()
shows = Shown("show commodity buy")
check(#shows == 4 and shows[4].rowData.itemKey.itemID == 2 and shows[4].rowData.purchaseQuantity == 7, "after the last item, skipped item 2 comes round for its 7 left")
check(buyFrame:IsShown() and not itemFrame:IsShown() and not AuctionatorShoppingFrame.ResultsListing:IsShown(),
  "a commodity after gear: the item view closes, and the results list stays hidden under the commodity view")

-- 6. The counts are kept per list across a reload; a new list starts over.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {plan = {generated = 500, bought = {[2] = 16}, skipped = {}}}
Load()
Press()
check(Shown("show commodity buy")[1].rowData.itemKey.itemID == 4, "item 2 bought out before the reload: the bar starts at item 4")
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {plan = {generated = 400, bought = {[2] = 16}, skipped = {}}}
Load()
Press()
check(Shown("show commodity buy")[1].rowData.itemKey.itemID == 2, "counts from another list are dropped")

-- 7. Booty Bay: only the items bought there; with none the bar still shows.
Reset()
npcFaction = "Neutral"
Load()
Press()
check(Shown("show commodity buy")[1].rowData.itemKey.itemID == 3, "at Booty Bay the bar walks the items bought at 116")
Reset()
npcFaction = "Neutral"
ns.buyListInfo = LIST110
Load()
check(bar():IsShown() and buy().text == "Done" and not buy().enabled, "nothing to buy at this house: the bar still shows, its button off")
check(frames.text.text:match("^Nothing to buy at Booty Bay"), "and says so: " .. tostring(frames.text.text))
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
check((AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.plan.bought[5] or 0) == 0, "a failed purchase doesn't count")
C_AuctionHouse.ConfirmCommoditiesPurchase(5, 4)
handler(nil, "COMMODITY_PURCHASE_SUCCEEDED")
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.plan.bought[5] == 4, "a purchase from the shopping list counts")

-- 9. Bargains: the newest list at this house comes first; each copy is the
-- cheapest of its exact suffix at or under the cap, not ours.
Reset()
npcFaction = "Neutral"
ns.buyListInfo = LIST110
AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = {lists = {
  {name = "Bargains: Dec 11, 15:00", created = now - 4 * 3600, house = 116, items = {{id = 7459, key = "7459:12722", name = "Old", cap = 9999}}},
  {name = "Bargains: Dec 11, 19:34", created = now - 600, house = 110, items = {{id = 7459, key = "7459:12722", name = "Stormwind", cap = 9999}}},
  {name = "Bargains: Dec 11, 19:52", created = now - 60, house = 116, items = {
    {id = 9917, key = "9917:12727", name = "Tracker's Boots of the Tiger", cap = 12281},
    {id = 7459, key = "7459:12722", name = "Knight's Pauldrons of the Bear", cap = 5634},
  }},
}}
Load()
check(frames.text.text:match("^Bargains: Dec 11, 19:52 · 2 left · Tracker's Boots of the Tiger"), "the newest Booty Bay list, made in the last 3 hours, is walked: " .. tostring(frames.text.text))
itemResults["9917 0 0 0"] = {
  {auctionID = 1, buyoutAmount = 9000, quantity = 1, itemLink = "item:9917:s12727", containsOwnerItem = true},  -- ours
  {auctionID = 2, buyoutAmount = 7000, quantity = 1, itemLink = "item:9917:s12750"},                           -- other suffix
  {auctionID = 3, buyoutAmount = 11000, quantity = 1, itemLink = "item:9917:s12727"},
  {auctionID = 4, buyoutAmount = 10500, quantity = 1, itemLink = "item:9917:s12727"},
  {auctionID = 5, buyoutAmount = 13000, quantity = 1, itemLink = "item:9917:s12727"},                          -- over the cap
}
Press()
items = Shown("show item buy")
check(#items == 1 and KS(items[1].rowData.itemKey) == "9917 0 0 0", "Open shows the item's level-0 key in the item buy view")
check(#Shown("sell search") == 1 and #Shown("plain search") == 0, "its search is sent as the sell search, which lists every copy")
check(prefetched[1] and prefetched[1].id == 7459 and prefetched[1].sell and not prefetched[1].commodity, "the next bargain is prefetched with the sell search")
handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(9917))
local conf = Shown("show item confirmation")
check(#conf == 1 and conf[1].rowData.auctionID == 4, "the cheapest copy of that suffix under the cap, not ours, is opened for confirmation (auction 4)")
check(buy().text == "Accept 10500c", "the button accepts it: " .. tostring(buy().text))
Press()
check(#bidsPlaced == 1 and bidsPlaced[1].id == 4 and bidsPlaced[1].price == 10500, "Accept places the buyout bid")
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.bargain.bought["9917:12727"] == 1, "the bargain is bought")
items = Shown("show item buy")
check(#items == 2 and items[2].rowData.itemKey.itemID == 7459, "the bar moves to the next bargain")
itemResults["7459 0 0 0"] = {{auctionID = 9, buyoutAmount = 6000, quantity = 1, itemLink = "item:7459:s12722"}}
handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(7459))
check(#Shown("show item confirmation") == 1 and buy().text == "None ≤ cap: skip", "no copy under the cap: the button skips: " .. tostring(buy().text))
Press()
check(frames.text.text:match("^Bargains: Dec 11, 19:52 · 1 left · Knight's Pauldrons"), "the only line left was skipped, so it comes round again: " .. tostring(frames.text.text))

-- 10. A prefetched bargain is fed to the item view on the next frame.
Reset()
npcFaction = "Neutral"
ns.buyListInfo = LIST110
AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = {lists = {{name = "Bargains: Dec 11, 19:52", created = now - 60, house = 116, items = {
  {id = 9917, key = "9917:12727", name = "Tracker's Boots of the Tiger", cap = 12281}}}}}
Load()
local deliver
Auctionator.AH.SendSellSearchQueryByItemKey = function(k)
  deliver = ns.prefetchBuying
  table.insert(fired, {event = "sell search", ref = KS(k)})
end
Press()
check(type(deliver) == "function", "the item view's search runs while ns.prefetchBuying is set")
itemResults["9917 0 0 0"] = {{auctionID = 7, buyoutAmount = 9000, quantity = 1, itemLink = "item:9917:s12727"}}
deliver(C_AuctionHouse.MakeItemKey(9917), false)
check(itemFrame.providerFed and itemFrame.providerFed[1] == "ITEM_SEARCH_RESULTS_UPDATED", "the prefetch feeds the item view's listings")
check(#Shown("show item confirmation") == 1 and Shown("show item confirmation")[1].rowData.auctionID == 7, "and its copy is opened for confirmation")


-- 11. Buy-list gear: its quantity of copies of its key's exact suffix, each
-- the cheapest at or under the cap that isn't ours, one after another.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {plan = {generated = 500, bought = {[2] = 16, [4] = 3, [5] = 10}, skipped = {}}}
Load()
check(frames.text.text:match("Kilt: 2 to buy at ≤ 6000c"), "the bar starts at the gear left on the buy list: " .. tostring(frames.text.text))
itemResults["1 0 0 0"] = {
  {auctionID = 21, buyoutAmount = 5000, quantity = 1, itemLink = "item:1:s200[Kilt]", containsOwnerItem = true},  -- ours
  {auctionID = 22, buyoutAmount = 5500, quantity = 1, itemLink = "item:1:s200[Kilt]"},
  {auctionID = 23, buyoutAmount = 5200, quantity = 1, itemLink = "item:1:s300[Kilt of the Wolf]"},             -- other suffix
  {auctionID = 24, buyoutAmount = 7000, quantity = 1, itemLink = "item:1:s200[Kilt]"},                         -- over the cap
  {auctionID = 25, buyoutAmount = 5900, quantity = 1, itemLink = "item:1:s200[Kilt]"},
}
Press()
items = Shown("show item buy")
check(#items == 1 and KS(items[1].rowData.itemKey) == "1 0 0 0", "Open shows the gear's level-0 key in the item buy view")
check(#Shown("sell search") == 1, "with the sell search")
handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(1))
local conf = Shown("show item confirmation")
check(#conf == 1 and conf[1].rowData.auctionID == 22, "the cheapest copy of the key's suffix under the cap, not ours, is opened (auction 22, not the cheaper other suffix)")
Press()
check(#bidsPlaced == 1 and bidsPlaced[1].id == 22, "Accept places the buyout bid")
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.plan.bought[1] == 1, "the copy counts against the buy list")
check(#Shown("show item buy") == 2, "one copy left: the item is searched again")
handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(1))
conf = Shown("show item confirmation")
check(#conf == 2 and conf[2].rowData.auctionID == 25, "the next copy is picked, never the one already bid on (auction 25)")
Press()
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.plan.bought[1] == 2 and buy().text == "Done", "both copies bought: the bar is done: " .. tostring(buy().text))

-- 11b. A gear line without a key buys only copies of its exact name.
Reset()
LIST.items[5].key = nil
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {plan = {generated = 500, bought = {[2] = 16, [4] = 3, [5] = 10}, skipped = {}}}
Load()
itemResults["1 0 0 0"] = {
  {auctionID = 31, buyoutAmount = 5000, quantity = 1, itemLink = "item:1:s300[Kilt of the Wolf]"},
  {auctionID = 32, buyoutAmount = 5600, quantity = 1, itemLink = "item:1:s200[Kilt]"},
}
Press()
handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(1))
conf = Shown("show item confirmation")
check(#conf == 1 and conf[1].rowData.auctionID == 32, "no key: the copy named exactly Kilt is picked (auction 32)")
Reset()
LIST.items[5].key = nil
AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = {plan = {generated = 500, bought = {[2] = 16, [4] = 3, [5] = 10}, skipped = {}}}
Load()
itemResults["1 0 0 0"] = {{auctionID = 33, buyoutAmount = 5000, quantity = 1, itemLink = "item:1:s300[Kilt of the Wolf]"}}
Press()
handler(nil, "ITEM_SEARCH_RESULTS_UPDATED", C_AuctionHouse.MakeItemKey(1))
check(#Shown("show item confirmation") == 0 and buy().text == "None ≤ cap: skip", "no key and only another name listed: nothing is bought: " .. tostring(buy().text))
LIST.items[5].key = "1:200"

-- 12. "Buy list" skips the bargains left and opens the first buy-list item.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = {lists = {{name = "Bargains: Dec 11, 19:52", created = now - 60, house = 110, items = {
  {id = 9917, key = "9917:12727", name = "Tracker's Boots of the Tiger", cap = 12281},
  {id = 7459, key = "7459:12722", name = "Knight's Pauldrons of the Bear", cap = 5634}}}}}
Load()
local jump = frames.AuctionatorNeutralHousePlanJump
check(bindings["CTRL-SPACE"] == "AuctionatorNeutralHousePlanJump", "Ctrl-Space is bound to Buy list")
check(jump.enabled and frames.text.text:match("^Bargains"), "on a bargain with buy-list items left, Buy list is on")
jump.scripts.OnClick()
shows = Shown("show commodity buy")
check(#Shown("show item buy") == 0 and #shows == 1 and shows[1].rowData.itemKey.itemID == 2, "Buy list opens the first buy-list item, item 2")
check(not jump.enabled, "and turns off once off the bargains")
check(AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.bargain.skipped["9917:12727"] and AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR.bargain.skipped["7459:12722"], "both bargains are skipped, to come round after the buy list")
Reset()
npcFaction = "Neutral"
ns.buyListInfo = LIST110
AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = {lists = {{name = "Bargains: Dec 11, 19:52", created = now - 60, house = 116, items = {
  {id = 9917, key = "9917:12727", name = "Tracker's Boots of the Tiger", cap = 12281}}}}}
Load()
check(not frames.AuctionatorNeutralHousePlanJump.enabled, "nothing on the buy list at this house: Buy list is off")
if failures > 0 then
  io.stderr:write(failures .. " failure(s)\n")
  os.exit(1)
end

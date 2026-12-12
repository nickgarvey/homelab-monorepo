-- Plan bar: buys the buy list's commodities one after another from a bar
-- under the auction house in Auctionator's Shopping tab, one key (Space) per
-- step, instead of searching each list item and opening its buy view.
--
-- The bar walks the buy list (BuyList.lua's ns.buyListInfo) in order: the
-- commodities bought at the open house (110 at an Alliance auctioneer, 116 at
-- Booty Bay) that still have units to buy. For the current item it opens
-- Auctionator's commodity buy view (the frame the Shopping tab's result rows
-- open), and once its listings are in sets the quantity to the units left to
-- buy that are listed at or under the item's buy limit, so every unit bought
-- is under the limit. Its button (Space while the bar shows) then steps
-- through Auctionator's own purchase: Buy now (the server quotes the price),
-- Continue on the wide-price warning, Accept on the confirmation. It never
-- accepts a quote whose price per unit is over the limit: the bar turns red
-- and Accept is left to a click. Skip (Shift-Space) moves on; skipped items
-- come round again once the rest are done.
--
-- Every commodity purchase of a list item (from the bar or not) counts
-- against its quantity, saved per list in AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR,
-- and the bar moves to the next item when an item's units are bought. While
-- an item is open the next item's listings are prefetched (Prefetch.lua), so
-- they show at once. Gear (not commodities) stays on the shopping list.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local list = ns.buyListInfo
if list == nil then
  return
end

local BUY_KEY, SKIP_KEY = "SPACE", "SHIFT-SPACE"
local RED, GREEN = "ff3333", "33ff66"

local house -- 110 or 116 while an auctioneer is open
local queue = {} -- the list items bought at this house that are commodities
local index = 1
local bar, text, buyButton, skipButton
local lastResults, overLimit, confirming

local function Money(copper)
  return GetMoneyString(math.floor(copper + 0.5), true)
end

local function Colour(hex, s)
  return "|cff" .. hex .. s .. "|r"
end

local function Saved()
  local s = AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR
  if type(s) ~= "table" or s.generated ~= list.generated then
    s = {generated = list.generated, bought = {}, skipped = {}}
    AUCTIONATOR_NEUTRAL_HOUSE_PLANBAR = s
  end
  return s
end

local function BuyHouse(item)
  return item.buy == 116 and 116 or 110
end

local function Left(item)
  return item.qty - (Saved().bought[item.id] or 0)
end

local function IsCommodity(itemID)
  local info = C_AuctionHouse.GetItemKeyInfo(C_AuctionHouse.MakeItemKey(itemID))
  if info == nil then
    return nil
  end
  return info.isCommodity
end

-- The items the bar walks at this house; nil isCommodity (key info not
-- loaded yet) counts as a commodity until known.
local function BuildQueue()
  queue = {}
  for _, item in ipairs(list.items) do
    if BuyHouse(item) == house and IsCommodity(item.id) ~= false then
      table.insert(queue, item)
    end
  end
end

-- The first item from position `from` with units left and not skipped; when
-- only skipped ones are left, their skips are cleared and they come round.
local function Find(from)
  local s = Saved()
  for pass = 1, 2 do
    for i = from, #queue do
      local item = queue[i]
      if Left(item) > 0 and not s.skipped[item.id] then
        return i
      end
    end
    for i = 1, from - 1 do
      local item = queue[i]
      if Left(item) > 0 and not s.skipped[item.id] then
        return i
      end
    end
    if pass == 1 then
      local any = false
      for _, item in ipairs(queue) do
        if Left(item) > 0 and s.skipped[item.id] then
          s.skipped[item.id] = nil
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

local function BuyFrame()
  return AuctionatorBuyCommodityFrame
end

-- Units listed at or under the item's limit, from the buy frame's results.
local function UnderLimit(frame, item)
  local n = 0
  for _, r in ipairs(frame.results or {}) do
    if r.price > item.max then
      break
    end
    n = n + r.quantity
  end
  return n
end

local function IsOpen(item)
  local frame = BuyFrame()
  return frame and frame:IsShown() and frame.expectedItemID == item.id
end

local function Remaining()
  local n = 0
  for _, item in ipairs(queue) do
    if Left(item) > 0 then
      n = n + 1
    end
  end
  return n
end

-- What the button does now, and its label.
local function Step()
  local item = Current()
  local frame = BuyFrame()
  if item == nil or frame == nil then
    return nil, "Done"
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
    return nil, "Quoting..."
  end
  if not IsOpen(item) then
    return "open", "Open"
  end
  if frame.results == nil then
    return nil, "Loading..."
  end
  if UnderLimit(frame, item) == 0 then
    return "skip", "None ≤ limit: skip"
  end
  return "buy", "Buy " .. (frame.selectedQuantity or 0)
end

local function Refresh()
  if bar == nil then
    return
  end
  local item = Current()
  local action, label = Step()
  buyButton:SetText(label)
  buyButton:SetEnabled(action ~= nil)
  skipButton:SetEnabled(item ~= nil)
  if item == nil then
    if #queue == 0 then
      text:SetText(list.name .. ": no commodities to buy at " .. (house == 116 and "Booty Bay" or "Stormwind") ..
        " (gear stays on the shopping list)")
    else
      text:SetText(list.name .. ": " .. Colour(GREEN, "every commodity bought or skipped") ..
        " (gear stays on the shopping list)")
    end
    return
  end
  local line = string.format("%s · %d left · %s: %d to buy at ≤ %s", list.name, Remaining(),
    item.name, Left(item), Money(item.max))
  local frame = BuyFrame()
  if IsOpen(item) and frame.results then
    line = line .. string.format(" · %d listed at or under", UnderLimit(frame, item))
  end
  if overLimit then
    line = line .. " · " .. Colour(RED, "quote over the limit: cancel it")
  end
  text:SetText(line)
end

-- Opens the current item in Auctionator's commodity buy view, from the
-- prefetch when it has the listings, and prefetches the next item.
local function Open()
  local item = Current()
  local frame = BuyFrame()
  if item == nil or frame == nil then
    return
  end
  local itemKey = C_AuctionHouse.MakeItemKey(item.id)
  local info = C_AuctionHouse.GetItemKeyInfo(itemKey)
  if info == nil then
    -- Not in the client yet: asking loads it, and the next press opens it.
    Refresh()
    return
  end
  if not info.isCommodity then
    BuildQueue()
    index = Find(1) or 1
    Refresh()
    return
  end
  overLimit = false
  lastResults = nil
  ns.prefetchBuying = frame
  local ok, err = pcall(function()
    Auctionator.EventBus:RegisterSource(bar, "AuctionatorNeutralHousePlanBar")
    Auctionator.EventBus:Fire(bar, Auctionator.Buying.Events.ShowCommodityBuy,
      {itemKey = itemKey, purchaseQuantity = Left(item)}, info)
  end)
  ns.prefetchBuying = nil
  if not ok then
    error(err, 0)
  end
  local nextIndex = #queue > 1 and Find(index % #queue + 1)
  if nextIndex and nextIndex ~= index and ns.PrefetchCommodity then
    ns.PrefetchCommodity(queue[nextIndex].id)
  end
  Refresh()
end

-- Moves to the next item with units left and opens it.
local function Advance(from)
  local i = Find(from)
  if i == nil then
    index = #queue + 1
    local frame = BuyFrame()
    if frame and frame:IsShown() then
      frame:Hide()
    end
    Refresh()
    return
  end
  index = i
  Open()
end

local function Skip()
  local item = Current()
  if item == nil then
    return
  end
  Saved().skipped[item.id] = true
  Advance(index % #queue + 1)
end

local function Press()
  local action = Step()
  local frame = BuyFrame()
  if action == "open" then
    Open()
  elseif action == "skip" then
    Skip()
  elseif action == "buy" then
    frame:BuyClicked()
  elseif action == "continue" then
    frame.WidePriceRangeWarningDialog:StartPurchase()
  elseif action == "accept" then
    frame.FinalConfirmationDialog:ConfirmPurchase()
  end
  Refresh()
end

-- After the buy view's listings come in, the quantity is set once to the
-- units left that are listed at or under the limit.
local function OnUpdateView(frame)
  local item = Current()
  if item == nil or frame.expectedItemID ~= item.id or frame.results == nil or frame.results == lastResults then
    Refresh()
    return
  end
  lastResults = frame.results
  local n = math.min(Left(item), UnderLimit(frame, item))
  if n > 0 and frame.selectedQuantity ~= n then
    frame.selectedQuantity = n
    frame:UpdateView()
  end
  Refresh()
end

-- The quote: a price per unit over the limit is never accepted by the bar.
local function OnQuote(details)
  local item = Current()
  overLimit = item ~= nil and details.itemID == item.id and details.unitPrice > item.max
  Refresh()
end

local function OnPurchased()
  local c = confirming
  confirming = nil
  if c == nil then
    return
  end
  local s = Saved()
  s.bought[c.id] = (s.bought[c.id] or 0) + c.quantity
  local item = Current()
  if item and item.id == c.id and Left(item) <= 0 and bar and bar:IsShown() then
    Advance(index % #queue + 1)
  else
    Refresh()
  end
end

local function Bind()
  if bar and bar:IsShown() then
    SetOverrideBindingClick(bar, true, BUY_KEY, buyButton:GetName())
    SetOverrideBindingClick(bar, true, SKIP_KEY, skipButton:GetName())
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
  text:SetPoint("RIGHT", buyButton, "LEFT", -8, 0)
  text:SetJustifyH("LEFT")
  bar:SetScript("OnShow", function()
    Bind()
    Refresh()
  end)
  bar:SetScript("OnHide", function() ClearOverrideBindings(bar) end)
  return true
end

local hooked = false
local function HookBuyFrame()
  local frame = BuyFrame()
  if hooked or frame == nil then
    return
  end
  hooked = true
  hooksecurefunc(frame, "UpdateView", function(f) pcall(OnUpdateView, f) end)
  hooksecurefunc(frame, "Hide", function() pcall(Refresh) end)
  if frame.FinalConfirmationDialog then
    hooksecurefunc(frame.FinalConfirmationDialog, "SetDetails", function(_, details) pcall(OnQuote, details) end)
    hooksecurefunc(frame.FinalConfirmationDialog, "Hide", function() overLimit = false; pcall(Refresh) end)
  end
  if frame.WidePriceRangeWarningDialog then
    hooksecurefunc(frame.WidePriceRangeWarningDialog, "SetDetails", function() pcall(Refresh) end)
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
  HookBuyFrame()
  BuildQueue()
  index = Find(1) or (#queue + 1)
  overLimit, lastResults = false, nil
  if AuctionatorShoppingFrame:IsShown() then
    bar:Show()
    Bind()
  end
  Refresh()
end

local events = CreateFrame("Frame")
events:RegisterEvent("AUCTION_HOUSE_SHOW")
events:RegisterEvent("COMMODITY_PURCHASE_SUCCEEDED")
events:RegisterEvent("COMMODITY_PURCHASE_FAILED")
events:SetScript("OnEvent", function(_, event)
  if event == "AUCTION_HOUSE_SHOW" then
    -- After Auctionator has built its frames.
    C_Timer.After(0, function() pcall(OnAuctionHouse) end)
  elseif event == "COMMODITY_PURCHASE_SUCCEEDED" then
    pcall(OnPurchased)
  else
    confirming = nil
    pcall(Refresh)
  end
end)

-- Every confirmed purchase of a list item counts against its quantity once
-- the server says it succeeded.
hooksecurefunc(C_AuctionHouse, "ConfirmCommoditiesPurchase", function(itemID, quantity)
  if ns.buyList and ns.buyList[itemID] then
    confirming = {id = itemID, quantity = quantity}
  end
end)

ns.planBar = {Press = Press, Skip = Skip, OnAuctionHouse = OnAuctionHouse}

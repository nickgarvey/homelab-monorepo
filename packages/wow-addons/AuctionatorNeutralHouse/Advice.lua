-- Advice: what to do with each item the bank alt holds, from
-- AuctionatorNeutralHouse_Advice (written by `wow-trade advice --write`
-- through `nix run .#wow-addons -- advice`, hourly and after every plan),
-- with the current buy list (BuyList.lua) for items it doesn't cover yet.
-- Each item is "list" on a house at a price, or "stop" (vendor where a
-- merchant buys it, else hold).
--
-- It shows the advice four ways:
-- - a ring around the item's bag slot: blue to list on Stormwind, orange
--   for Booty Bay, red to stop listing it; only on trading characters:
--   Bankalt Gur unless turned off, any other character once `/trading on`
--   (AUCTIONATOR_NEUTRAL_HOUSE_TRADING, per character);
-- - a tooltip line: "List on <house> at <price>", after an expiry "Relist on
--   <house> at ≤ <price> (step n of 3, sells at <target>)", or "Stop
--   listing";
-- - in Auctionator's Selling tab: a line beside the item's name, the
--   advice's price in the price box for an auction at the right house (a
--   commodity keeps Auctionator's floor price), and the check interval as
--   the duration;
-- - a check when an auction is posted, which warns (red chat line and
--   on-screen error) on a stopped item, the wrong house, an auction relisted
--   after an expiry above the step-down price, or a duration other than the
--   agreed check interval. A first listing is never warned about its price:
--   a high first try is the user's call. The check runs after the post
--   (C_AuctionHouse is hooked, never blocked).

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

-- The houses, as the user calls them, each in its own colour so the two
-- read apart at a glance; and the colour of "stop".
local HOUSES = {
  [110] = {name = "Stormwind", hex = "3fa9ff", rgb = {0.25, 0.66, 1.0}},
  [116] = {name = "Booty Bay", hex = "ff9a2e", rgb = {1.0, 0.6, 0.18}},
}
local STOP = {hex = "ff3333", rgb = {1.0, 0.15, 0.15}}
-- Forever's post durations 1, 2, 3 in hours (as in Deposits.lua).
local DURATION_HOURS = {2, 8, 24}
-- The step-down's steps (wow-trade's StepDownSteps), and the slack over its
-- price before the post check warns.
local STEPS = 3
local PRICE_SLACK = 1.02

local function Money(copper)
  return GetMoneyString(math.floor(copper + 0.5), true)
end

local function Colour(hex, text)
  return "|cff" .. hex .. text .. "|r"
end

local function White(text)
  return WHITE_FONT_COLOR:WrapTextInColorCode(text)
end

-- item id -> advice entry
local byItem = {}
local advice = AUCTIONATOR_NEUTRAL_HOUSE_ADVICE
if type(advice) == "table" and type(advice.items) == "table" then
  for _, item in ipairs(advice.items) do
    byItem[item.id] = item
  end
else
  advice = nil
end
local intervalH = advice and advice.interval_h

-- The advice for an item, else what the buy list says, else nil.
local function Entry(itemID)
  if itemID == nil then
    return nil
  end
  local item = byItem[itemID]
  if item then
    return item
  end
  local listed = ns.buyList and ns.buyList[itemID]
  if listed and HOUSES[listed.house or 0] then
    return {id = itemID, name = listed.name, action = "list", house = listed.house,
      price = listed.list or 0, expiries = 0, target = 0}
  end
  return nil
end

-- The ring colour for an entry, or nil.
local function RingColour(entry)
  if entry == nil then
    return nil
  end
  if entry.action == "stop" then
    return STOP.rgb
  end
  local house = HOUSES[entry.house or 0]
  return house and house.rgb
end

-- Tooltip lines for an entry: {left, right} pairs, or nil. Pieces are
-- coloured one at a time: colour codes don't nest.
local function TipLines(entry)
  if entry == nil then
    return nil
  end
  if entry.action == "stop" then
    local text = (entry.vendor or 0) > 0 and ("vendor " .. Money(entry.vendor) .. " each, or hold") or "hold"
    return {{Colour(STOP.hex, "Stop listing"), White(text)}}
  end
  local house = HOUSES[entry.house or 0]
  if house == nil then
    return nil
  end
  local name = Colour(house.hex, house.name)
  local price = entry.price or 0
  if (entry.expiries or 0) > 0 and price > 0 then
    local step = math.min(entry.expiries, STEPS)
    local detail = "step " .. step .. " of " .. STEPS
    if (entry.target or 0) > 0 then
      detail = detail .. ", sells at " .. Money(entry.target)
    end
    return {{"Relist on", name .. White(" at ≤ " .. Money(price) .. " (" .. detail .. ")")}}
  end
  if price > 0 then
    return {{"List on", name .. White(" at " .. Money(price))}}
  end
  return {{"List on", name}}
end

local function HookTooltip()
  local tip = Auctionator.Tooltip
  if not (tip and tip.ShowTipWithPricingDBKey) then
    return
  end
  local showTip = tip.ShowTipWithPricingDBKey
  tip.ShowTipWithPricingDBKey = function(tooltipFrame, dbKeys, itemLink, ...)
    showTip(tooltipFrame, dbKeys, itemLink, ...)
    local lines = itemLink and TipLines(Entry(C_Item.GetItemInfoInstant(itemLink)))
    for _, line in ipairs(lines or {}) do
      tooltipFrame:AddDoubleLine(line[1], line[2])
    end
  end
end

-- Bag rings. The bags are the game's own (no bag addon is installed): the
-- ContainerFrameN windows, whose item buttons are ContainerFrameNItemM (or,
-- in clients with combined bags, enumerated by the frame). Rings are redrawn
-- when a bag opens, when the game redraws a bag, and when bag contents
-- change. Every copy of an item gets its ring.
local GetItemID = (C_Container and C_Container.GetContainerItemID) or GetContainerItemID

local function ContainerFrames()
  local frames = {}
  for i = 1, NUM_CONTAINER_FRAMES or 13 do
    local frame = _G["ContainerFrame" .. i]
    if frame then
      table.insert(frames, frame)
    end
  end
  if ContainerFrameCombinedBags then
    table.insert(frames, ContainerFrameCombinedBags)
  end
  return frames
end

local function ItemButtons(frame)
  local buttons = {}
  if frame.EnumerateValidItems then
    for _, button in frame:EnumerateValidItems() do
      table.insert(buttons, button)
    end
    return buttons
  end
  local name = frame:GetName()
  for i = 1, frame.size or 0 do
    local button = name and _G[name .. "Item" .. i]
    if button then
      table.insert(buttons, button)
    end
  end
  return buttons
end

-- The ring is the action-button border texture, blended additively, the
-- usual way addons draw a coloured glow around a slot.
local function SetRing(button, rgb)
  local ring = button.neutralHouseRing
  if rgb == nil then
    if ring then
      ring:Hide()
    end
    return
  end
  if ring == nil then
    ring = button:CreateTexture(nil, "OVERLAY")
    ring:SetTexture("Interface\\Buttons\\UI-ActionButton-Border")
    ring:SetBlendMode("ADD")
    ring:SetPoint("CENTER")
    local size = button:GetWidth()
    if not size or size <= 0 then
      size = 37
    end
    ring:SetSize(size * 1.85, size * 1.85)
    button.neutralHouseRing = ring
  end
  ring:SetVertexColor(rgb[1], rgb[2], rgb[3])
  ring:Show()
end

-- The character trading by default: the bank alt, as GetUnitName("player")
-- gives it with spaces or dashes as one dash (Holdings.lua's FullName).
local DEFAULT_TRADER = "Bankalt-Gur"

local function IsDefaultTrader()
  local full = GetUnitName and GetUnitName("player")
  return type(full) == "string" and full:gsub("[%s%-]+", "-") == DEFAULT_TRADER
end

-- Whether this character shows the rings: its /trading setting, else true
-- only for the bank alt. Saved variables load after this file runs, so it is
-- read each time the bags are drawn.
local function Trading()
  local set = AUCTIONATOR_NEUTRAL_HOUSE_TRADING
  if type(set) == "boolean" then
    return set
  end
  return IsDefaultTrader()
end

local function UpdateBag(frame)
  if not (frame and frame:IsShown()) then
    return
  end
  local trading = Trading()
  for _, button in ipairs(ItemButtons(frame)) do
    local bag = button.GetBagID and button:GetBagID() or frame:GetID()
    SetRing(button, trading and RingColour(Entry(GetItemID(bag, button:GetID()))) or nil)
  end
end

local function UpdateBags()
  for _, frame in ipairs(ContainerFrames()) do
    UpdateBag(frame)
  end
end

local function HookBags()
  if GetItemID == nil then
    return
  end
  for _, frame in ipairs(ContainerFrames()) do
    frame:HookScript("OnShow", UpdateBag)
  end
  if type(ContainerFrame_Update) == "function" then
    hooksecurefunc("ContainerFrame_Update", UpdateBag)
  end
  local events = CreateFrame("Frame")
  events:RegisterEvent("BAG_UPDATE_DELAYED")
  events:SetScript("OnEvent", UpdateBags)
end

-- /trading on | off: show or hide the bag rings on this character; with no
-- argument, say whether they are on.
local function TradingCommand(arg)
  arg = (arg or ""):lower():match("^%s*(.-)%s*$")
  if arg == "on" or arg == "off" then
    AUCTIONATOR_NEUTRAL_HOUSE_TRADING = arg == "on"
    UpdateBags()
  elseif arg ~= "" then
    Auctionator.Utilities.Message("Neutral House: /trading on | off")
    return
  end
  local why = type(AUCTIONATOR_NEUTRAL_HOUSE_TRADING) == "boolean" and "set by /trading"
    or (IsDefaultTrader() and "the bank alt, by default" or "by default")
  Auctionator.Utilities.Message(string.format("Neutral House: bag rings %s for this character (%s)",
    Trading() and "on" or "off", why))
end

local function HookCommand()
  SLASH_AUCTIONATORNEUTRALHOUSETRADING1 = "/trading"
  SlashCmdList.AUCTIONATORNEUTRALHOUSETRADING = TradingCommand
end

-- The post check. The house is the open auctioneer's: Blackwater's
-- auctioneers are neither Alliance nor Horde (as NeutralHouse.lua tells).
local currentHouse

local function Warn(text)
  Auctionator.Utilities.Message("Neutral House: " .. Colour(STOP.hex, text))
  if UIErrorsFrame then
    UIErrorsFrame:AddMessage(text, 1.0, 0.15, 0.15)
  end
end

-- The warnings for one post (unit price in copper, duration 1-3), for the
-- tests: a list of strings, empty when the post follows the advice.
local function PostProblems(itemID, unitPrice, duration, house)
  local entry = Entry(itemID)
  local problems = {}
  if entry == nil then
    return problems
  end
  local name = entry.name or ("item " .. itemID)
  if entry.action == "stop" then
    table.insert(problems, name .. ": stop listing it")
    return problems
  end
  local want = HOUSES[entry.house or 0]
  if want and house and house ~= entry.house then
    table.insert(problems, name .. ": list it on " .. want.name .. ", not " .. HOUSES[house].name)
  elseif (entry.expiries or 0) > 0 and (entry.price or 0) > 0 and unitPrice
      and unitPrice > entry.price * PRICE_SLACK then
    table.insert(problems, string.format("%s: expired %d time%s since its first price; relist at ≤ %s, not %s",
      name, entry.expiries, entry.expiries == 1 and "" or "s", Money(entry.price), Money(unitPrice)))
  end
  local hours = DURATION_HOURS[duration]
  if intervalH and hours and hours ~= intervalH then
    table.insert(problems, string.format("%s: posted for %dh; the check interval is %dh", name, hours, intervalH))
  end
  return problems
end
ns.PostProblems = PostProblems

local function ItemIDAt(location)
  local info = C_Container and C_Container.GetContainerItemInfo
    and C_Container.GetContainerItemInfo(location:GetBagAndSlot())
  return info and info.hyperlink and C_Item.GetItemInfoInstant(info.hyperlink)
end

local function CheckPost(location, duration, unitPrice)
  local ok, itemID = pcall(ItemIDAt, location)
  if not ok or itemID == nil then
    return
  end
  for _, text in ipairs(PostProblems(itemID, unitPrice, duration, currentHouse)) do
    Warn(text)
  end
end

local function HookPosts()
  local ah = C_AuctionHouse
  if not (ah and ah.PostItem and ah.PostCommodity) then
    return
  end
  hooksecurefunc(ah, "PostItem", function(location, duration, quantity, bid, buyout)
    CheckPost(location, duration, buyout and quantity and quantity > 0 and buyout / quantity or nil)
  end)
  hooksecurefunc(ah, "PostCommodity", function(location, duration, quantity, unitPrice)
    CheckPost(location, duration, unitPrice)
  end)
  local events = CreateFrame("Frame")
  events:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
  events:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_HIDE")
  events:SetScript("OnEvent", function(_, event, paneType)
    if paneType ~= Enum.PlayerInteractionType.Auctioneer then
      return
    end
    if event == "PLAYER_INTERACTION_MANAGER_FRAME_HIDE" then
      currentHouse = nil
      return
    end
    -- Alliance's house is 110; a Horde auctioneer's house isn't one we
    -- advise on, so it gets no house check.
    local faction = UnitFactionGroup("npc")
    if faction == "Alliance" then
      currentHouse = 110
    elseif faction == "Horde" then
      currentHouse = nil
    else
      currentHouse = 116
    end
  end)
end


-- The Selling tab. Auctionator fills the price box from its price database
-- and then from the cheapest listing its search returns, which for gear with
-- a random suffix can be another suffix's (an Ivycloth Sash of Shadow Wrath
-- bought at 1g 19s was offered 14s). For an auction with a "list" advice at
-- the open house, the advice's price goes in the box instead, after each of
-- the two; a commodity keeps Auctionator's price (the advice for those is
-- the floor, and its search is the fresher one). A line beside the item's
-- name says what the advice is, whatever was filled in. The duration is set
-- to the check interval. Clicking a listing or typing still changes the price.
local DURATION_VALUES = {[2] = 12, [8] = 24, [24] = 48} -- hours -> Auctionator's radio value

-- The Selling tab's line for an item at a house (nil: none), and the price to
-- put in the box (nil: leave Auctionator's).
local function SellAdvice(itemID, isCommodity, house)
  local entry = Entry(itemID)
  local lines = TipLines(entry)
  if lines == nil then
    return nil
  end
  if entry.action == "stop" then
    return lines[1][1] .. ": " .. lines[1][2]
  end
  local want = HOUSES[entry.house]
  local name = Colour(want.hex, want.name)
  if house and house ~= entry.house then
    return Colour(STOP.hex, "Wrong house:") .. " list on " .. name
  end
  if isCommodity then
    return "List on " .. name .. White(" at the floor")
  end
  local price = entry.price or 0
  return lines[1][1] .. " " .. lines[1][2], house == entry.house and price > 0 and price or nil
end
ns.SellAdvice = SellAdvice

local function SellLabel(frame)
  local label = frame.neutralHouseAdvice
  if label == nil and frame.CreateFontString and frame.TitleArea and frame.TitleArea.Text then
    label = frame:CreateFontString(nil, "ARTWORK", "GameFontNormal")
    label:SetPoint("LEFT", frame.TitleArea.Text, "RIGHT", 12, 0)
    frame.neutralHouseAdvice = label
  end
  return label
end

-- Shows the line and fills the price for the frame's item; newItem when the
-- item was just chosen (the duration is set only then).
local function ApplySellAdvice(frame, newItem)
  local info = frame.itemInfo
  local text, price
  if info and info.itemID then
    text, price = SellAdvice(info.itemID, info.isCommodity, currentHouse)
  end
  local label = SellLabel(frame)
  if label then
    label:SetText(text or "")
  end
  if price then
    frame:UpdateSalesPrice(price)
  end
  local duration = DURATION_VALUES[intervalH or 0]
  if newItem and text and duration and Entry(info.itemID).action ~= "stop"
      and frame.Duration and frame.Duration.SetSelectedValue then
    frame.Duration:SetSelectedValue(duration)
  end
end

-- Auctionator's frames copy the mixin's methods when the auction house first
-- opens, after this file has run, so the mixin is what gets wrapped. A
-- failure in our part never stops Auctionator's.
local SELL_METHODS = {"UpdateForNewItem", "UpdateForNoItem", "ProcessItemResults", "UpdateSalesPrice"}

local function HookSelling()
  local mixin = AuctionatorSaleItemMixin
  if type(mixin) ~= "table" then
    return
  end
  for _, method in ipairs(SELL_METHODS) do
    if type(mixin[method]) ~= "function" then
      return
    end
  end
  for _, method in ipairs({"UpdateForNewItem", "UpdateForNoItem", "ProcessItemResults"}) do
    local original = mixin[method]
    mixin[method] = function(self, ...)
      original(self, ...)
      pcall(ApplySellAdvice, self, method == "UpdateForNewItem")
    end
  end
end

if advice ~= nil or ns.buyList ~= nil then
  HookTooltip()
  HookBags()
  HookCommand()
  HookPosts()
  HookSelling()
end

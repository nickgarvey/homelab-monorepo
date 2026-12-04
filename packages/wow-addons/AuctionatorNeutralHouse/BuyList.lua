-- Buy lists: turns the list in AuctionatorNeutralHouse_BuyList (written by
-- `nix run .#wow-addons -- buy-list`) into an Auctionator shopping list the
-- first time an auctioneer opens after a /reload, and adds to the tooltip of
-- every item on it a "Buy list" line (quantity and cap) and a "List on" line
-- naming the house to post it on, in that house's colour, and the price;
-- and rings each such item's bag slot in the same colour.
--
-- Each item becomes an exact-name search with a maximum price and a quantity.
-- Auctionator's Shopping tab hides an item whose cheapest listing is above
-- the maximum, and its commodity buy dialog starts at the quantity. The
-- maximum checks only the cheapest listing: a bigger quantity buys up the
-- ladder, so the dialog's price per unit is what to check against the line.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local CALLER = "AuctionatorNeutralHouse"
-- The houses a plan lists on (the sell house in the list), as the user
-- calls them, each in its own colour so the two read apart at a glance: in
-- the tooltip's text and in the ring around the item's bag slot.
local HOUSES = {
  [110] = {name = "Stormwind", hex = "3fa9ff", rgb = {0.25, 0.66, 1.0}},
  [116] = {name = "Booty Bay", hex = "ff9a2e", rgb = {1.0, 0.6, 0.18}},
}

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

local function Money(copper)
  return GetMoneyString(math.floor(copper + 0.5), true)
end

-- item id -> list entry
local byItem = {}
local list = AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST
if type(list) == "table" and type(list.items) == "table" then
  for _, item in ipairs(list.items) do
    byItem[item.id] = item
  end
else
  list = nil
end

local function SearchTerms()
  local terms = {}
  for _, item in ipairs(list.items) do
    -- Half a copper over the cap: the search string holds the price in gold
    -- as a decimal, and the half copper keeps the parsed value from rounding
    -- below the cap.
    table.insert(terms, Auctionator.API.v1.ConvertToSearchString(CALLER, {
      searchString = item.name,
      isExact = true,
      maxPrice = item.max + 0.5,
      quantity = item.qty,
    }))
  end
  return terms
end

local function Import()
  if list == nil or (AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED or 0) >= list.generated then
    return
  end
  local api = Auctionator.API and Auctionator.API.v1
  if not (api and api.ConvertToSearchString and api.CreateShoppingList) then
    Message("Auctionator's shopping list API not found; buy list not loaded")
    return
  end
  api.CreateShoppingList(CALLER, list.name, SearchTerms())
  AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED = list.generated
  local total = 0
  for _, item in ipairs(list.items) do
    total = total + item.qty * item.max
  end
  Message(string.format("buy list \"%s\": %d items, %s at the caps; check the buy dialog's price per unit",
    list.name, #list.items, Money(total)))
end

-- The tooltip lines for an item on the list: {left, right} pairs, or nil.
-- A list without the sell house (house 0 or missing) gives the price alone.
-- Each piece of the right side is coloured on its own: colour codes are not
-- nested, so the house's colour ends where the white text starts.
local function TipLines(itemID)
  local item = itemID and byItem[itemID]
  if item == nil then
    return nil
  end
  local function White(text)
    return WHITE_FONT_COLOR:WrapTextInColorCode(text)
  end
  local lines = {{"Buy list", White(item.qty .. " at ≤ " .. Money(item.max))}}
  if item.list and item.list > 0 then
    local house = HOUSES[item.house or 0]
    if house then
      local name = "|cff" .. house.hex .. house.name .. "|r"
      table.insert(lines, {"List on", name .. White(" at " .. Money(item.list))})
    else
      table.insert(lines, {"List at", White(Money(item.list))})
    end
  end
  return lines
end

local function HookTooltip()
  local tip = Auctionator.Tooltip
  if not (tip and tip.ShowTipWithPricingDBKey) then
    return
  end
  local showTip = tip.ShowTipWithPricingDBKey
  tip.ShowTipWithPricingDBKey = function(tooltipFrame, dbKeys, itemLink, ...)
    showTip(tooltipFrame, dbKeys, itemLink, ...)
    local lines = itemLink and TipLines(C_Item.GetItemInfoInstant(itemLink))
    for _, line in ipairs(lines or {}) do
      tooltipFrame:AddDoubleLine(line[1], line[2])
    end
  end
end

-- Bag rings: every bag slot holding an item on the list gets a ring in its
-- sell house's colour, so what to post where reads at a glance. The bags are
-- the game's own (no bag addon is installed): the ContainerFrameN windows,
-- whose item buttons are ContainerFrameNItemM (or, in clients with combined
-- bags, enumerated by the frame). Rings are redrawn when a bag opens, when
-- the game redraws a bag, and when bag contents change. Any copy of a listed
-- item gets the ring, whichever plan bought it.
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
local function SetRing(button, house)
  local ring = button.neutralHouseRing
  if house == nil then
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
  ring:SetVertexColor(house.rgb[1], house.rgb[2], house.rgb[3])
  ring:Show()
end

local function UpdateBag(frame)
  if not (frame and frame:IsShown()) then
    return
  end
  for _, button in ipairs(ItemButtons(frame)) do
    local bag = button.GetBagID and button:GetBagID() or frame:GetID()
    local id = GetItemID(bag, button:GetID())
    local item = id and byItem[id]
    SetRing(button, item and HOUSES[item.house or 0])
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

if list ~= nil then
  HookTooltip()
  HookBags()
  local frame = CreateFrame("Frame")
  frame:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
  frame:SetScript("OnEvent", function(_, _, paneType)
    if paneType == Enum.PlayerInteractionType.Auctioneer then
      Import()
    end
  end)
end


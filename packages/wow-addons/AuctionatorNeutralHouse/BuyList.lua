-- Buy lists: turns the list in AuctionatorNeutralHouse_BuyList (written by
-- `nix run .#wow-addons -- buy-list`) into an Auctionator shopping list the
-- first time an auctioneer opens after a /reload, and adds to the tooltip of
-- every item on it a "Buy list" line (quantity and cap) and a "List on" line
-- naming the house to post it on, in that house's colour, and the price.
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
-- calls them, each in its own colour so the two read apart at a glance.
local HOUSES = {
  [110] = "|cff3fa9ffStormwind|r",
  [116] = "|cffff9a2eBooty Bay|r",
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
      table.insert(lines, {"List on", house .. White(" at " .. Money(item.list))})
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

if list ~= nil then
  HookTooltip()
  local frame = CreateFrame("Frame")
  frame:RegisterEvent("PLAYER_INTERACTION_MANAGER_FRAME_SHOW")
  frame:SetScript("OnEvent", function(_, _, paneType)
    if paneType == Enum.PlayerInteractionType.Auctioneer then
      Import()
    end
  end)
end


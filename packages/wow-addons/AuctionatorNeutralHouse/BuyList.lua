-- Buy lists: turns the list in AuctionatorNeutralHouse_BuyList (written by
-- `nix run .#wow-addons -- buy-list`) into an Auctionator shopping list the
-- first time an auctioneer opens after a /reload, and adds a "Buy list" line
-- (quantity and cap) to the tooltip of every item on it. Where to list each
-- item, its bag ring and the post check are Advice.lua's, which reads this
-- list (ns.buyList) for items the advice doesn't cover yet.
--
-- Each item becomes an exact-name search with a maximum price and a quantity,
-- in the list "<name>" when bought on 110 and "<name> (Booty Bay)" on 116.
-- Auctionator's Shopping tab hides an item whose cheapest listing is above
-- the maximum, and its commodity buy dialog starts at the quantity. The
-- maximum checks only the cheapest listing: a bigger quantity buys up the
-- ladder, so the dialog's price per unit is what to check against the line.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local CALLER = "AuctionatorNeutralHouse"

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
  ns.buyList = byItem
else
  list = nil
end

-- The house an item is bought on: 110 (Stormwind) unless the list says 116.
local function BuyHouse(item)
  return item.buy == 116 and 116 or 110
end

-- Items bought on 116 go to a second shopping list, named for Booty Bay.
local function ListName(house)
  if house == 116 then
    return list.name .. " (Booty Bay)"
  end
  return list.name
end

local function SearchTerms(house)
  local terms = {}
  for _, item in ipairs(list.items) do
    if BuyHouse(item) == house then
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
  for _, house in ipairs({ 110, 116 }) do
    local terms = SearchTerms(house)
    if #terms > 0 then
      api.CreateShoppingList(CALLER, ListName(house), terms)
      local total = 0
      for _, item in ipairs(list.items) do
        if BuyHouse(item) == house then
          total = total + item.qty * item.max
        end
      end
      Message(string.format("buy list \"%s\": %d items, %s at the caps; check the buy dialog's price per unit",
        ListName(house), #terms, Money(total)))
    end
  end
  AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED = list.generated
end

local function HookTooltip()
  local tip = Auctionator.Tooltip
  if not (tip and tip.ShowTipWithPricingDBKey) then
    return
  end
  local showTip = tip.ShowTipWithPricingDBKey
  tip.ShowTipWithPricingDBKey = function(tooltipFrame, dbKeys, itemLink, ...)
    showTip(tooltipFrame, dbKeys, itemLink, ...)
    local item = itemLink and byItem[C_Item.GetItemInfoInstant(itemLink)]
    if item then
      local where = BuyHouse(item) == 116 and " in Booty Bay" or ""
      tooltipFrame:AddDoubleLine("Buy list",
        WHITE_FONT_COLOR:WrapTextInColorCode(item.qty .. " at ≤ " .. Money(item.max) .. where))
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

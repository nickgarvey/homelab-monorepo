-- AuctionatorNeutralHouse estimate: an "Estimate (NN)" tooltip line with what
-- the homelab's gear price network (PriceNet.lua, from the data addon
-- AuctionatorNeutralHouse_PriceNet) says a weapon or armor piece sells for on
-- the Alliance house (110) and Blackwater (116), on every character.
--
-- The line shows for uncommon (green) and better gear that can still be sold
-- (not bind on pickup, not soulbound), listed on a house or not. The network
-- prices it from what the game client tells about
-- the link, the inputs nn/addonnet.py trained it on (ItemData.lua records the
-- same calls): required and item level, vendor sell price, the stats of
-- C_Item.GetItemStats (suffix stats and DPS included), quality, equip slot,
-- class and subclass, and the suffix (the suffixed name less the plain one).
-- An item the client has not loaded yet gets no line until the next hover.
-- Each link is priced once and kept.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local GEAR_CLASS = {[2] = true, [4] = true}  -- Enum.ItemClass.Weapon, Armor
local MIN_QUALITY = 2                        -- Enum.ItemQuality.Uncommon
local BIND_ON_PICKUP = 1
local HOUSE_LABEL = {[110] = "Alliance", [116] = "Blackwater"}

-- link -> {copper per house} (false: no line for this link)
local cache = {}

-- The suffix as the training data has it: the suffixed name less the plain
-- name; "" for none, "?" when the names don't line up.
local function Suffix(name, base)
  if name == base then
    return ""
  end
  if name:sub(1, #base) == base then
    return (name:sub(#base + 1):gsub("^%s+", ""):gsub("%s+$", ""))
  end
  return "?"
end

-- The network's inputs for a link: num and cats, false when the link is not
-- gear the line is for, or nil when the client has not loaded it yet.
local function Features(net, link)
  local GetItemInfo = C_Item and C_Item.GetItemInfo or GetItemInfo
  local name, _, quality, ilvl, req, _, _, _, equip, _, sell, class, subclass, bind = GetItemInfo(link)
  if not name then
    return nil
  end
  if not GEAR_CLASS[class] or (quality or 0) < MIN_QUALITY or bind == BIND_ON_PICKUP then
    return false
  end
  local base = GetItemInfo((C_Item.GetItemInfoInstant(link)))
  if not base then
    return nil
  end
  local stats = C_Item.GetItemStats and C_Item.GetItemStats(link) or {}
  local num = {req or 0, ilvl or 0, math.log(math.max(sell or 0, 1))}
  for _, key in ipairs(net.stats) do
    num[#num + 1] = math.log(1 + math.max(tonumber(stats[key]) or 0, 0))
  end
  local values = {
    quality = tostring(quality), equip = equip or "", kind = class .. ":" .. (subclass or -1),
    sfx = Suffix(name, base),
  }
  local cats = {}
  for i, c in ipairs(net.cats) do
    cats[i] = values[c.name] or ""
  end
  return num, cats
end

-- Copper per house in net.houses order, false for no line, nil to try later.
local function Estimate(link)
  local net = AUCTIONATOR_NEUTRAL_HOUSE_PRICENET
  if type(net) ~= "table" or not ns.PriceNetForward then
    return false
  end
  if cache[link] ~= nil then
    return cache[link]
  end
  local num, cats = Features(net, link)
  if num == nil then
    return nil
  end
  local result = false
  if num then
    result = {}
    for i, lp in ipairs(ns.PriceNetForward(net, num, cats)) do
      result[i] = math.exp(lp)
    end
  end
  cache[link] = result
  return result
end
ns.Estimate = Estimate

-- Gold to the silver, under a gold to the copper.
local function Money(copper)
  copper = math.floor(copper + 0.5)
  if copper >= 10000 then
    copper = copper - copper % 100
  end
  return GetMoneyString(copper)
end

local function Soulbound(tooltip, data)
  local text = ITEM_SOULBOUND
  if not text then
    return false
  end
  if data and type(data.lines) == "table" then
    for _, line in ipairs(data.lines) do
      if line.leftText == text then
        return true
      end
    end
    return false
  end
  local tipName = tooltip.GetName and tooltip:GetName()
  for i = 1, (tooltip.NumLines and tooltip:NumLines() or 0) do
    local fs = tipName and _G[tipName .. "TextLeft" .. i]
    if fs and fs:GetText() == text then
      return true
    end
  end
  return false
end

local function AddLine(tooltip, data)
  if not (tooltip and tooltip.GetItem and tooltip.AddDoubleLine) then
    return
  end
  local _, link = tooltip:GetItem()
  if not link or Soulbound(tooltip, data) then
    return
  end
  local prices = Estimate(link)
  if not prices then
    return
  end
  local net = AUCTIONATOR_NEUTRAL_HOUSE_PRICENET
  local parts = {}
  for i, house in ipairs(net.houses) do
    parts[#parts + 1] = Money(prices[i]) .. " " .. (HOUSE_LABEL[house] or house)
  end
  tooltip:AddDoubleLine("Estimate (NN)", WHITE_FONT_COLOR:WrapTextInColorCode(table.concat(parts, " · ")))
end

if TooltipDataProcessor and TooltipDataProcessor.AddTooltipPostCall and Enum and Enum.TooltipDataType then
  TooltipDataProcessor.AddTooltipPostCall(Enum.TooltipDataType.Item, AddLine)
else
  for _, tip in ipairs({GameTooltip, ItemRefTooltip}) do
    if tip and tip.HookScript then
      tip:HookScript("OnTooltipSetItem", function(self) AddLine(self) end)
    end
  end
end

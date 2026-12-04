-- Unit test of AuctionatorNeutralHouse's BuyList.lua against a fake
-- Auctionator API, for the flake check. compat-test.lua checks the real
-- Auctionator's search strings on talos.
--
--   lua buylist-test.lua <AuctionatorNeutralHouse/BuyList.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local handler, messages, created, tooltipLines

local function Reset(api)
  handler, messages, created, tooltipLines = nil, {}, {}, {}
  function CreateFrame()
    return {RegisterEvent = function() end, SetScript = function(_, _, f) handler = f end}
  end
  Enum = {PlayerInteractionType = {Auctioneer = 21, Banker = 8}}
  C_Item = {GetItemInfoInstant = function(link) return tonumber(link:match("item:(%d+)")) end}
  WHITE_FONT_COLOR = {WrapTextInColorCode = function(_, s) return s end}
  function GetMoneyString(c)
    local g, s, cc = math.floor(c / 10000), math.floor(c / 100) % 100, c % 100
    return (g > 0 and g .. "g " or "") .. ((g > 0 or s > 0) and s .. "s " or "") .. cc .. "c"
  end
  Auctionator = {
    Constants = {IsForever = true},
    Utilities = {Message = function(m) table.insert(messages, m) end},
    Tooltip = {ShowTipWithPricingDBKey = function(frame) frame:AddDoubleLine("Auction", "x") end},
    API = {v1 = api and {
      ConvertToSearchString = function(caller, t)
        return string.format("%s|%s|%s|%s|%s", caller, t.searchString, tostring(t.isExact), t.maxPrice, t.quantity)
      end,
      CreateShoppingList = function(caller, name, strings)
        table.insert(created, {caller = caller, name = name, strings = strings})
      end,
    }},
  }
end

local function Tooltip(itemID)
  local lines = {}
  local frame = {AddDoubleLine = function(_, l, r) table.insert(lines, l .. ": " .. r) end}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(frame, {"k"}, "|Hitem:" .. itemID .. "::|h", 1)
  return lines
end

local LIST = {
  generated = 2000, name = "Carry test",
  items = {
    {id = 5996, name = "Draught of Water Breathing", qty = 26, max = 629, list = 1350, house = 116},
    {id = 249409, name = "Cerulean Dye", qty = 7, max = 10849, list = 0, house = 116},
    {id = 5750, name = "Warchief's Girdle", qty = 1, max = 2266, list = 6070, house = 110},
    {id = 40, name = "Recruit's Boots", qty = 1, max = 5619, list = 9599},
  },
}

-- 1. Imports once at an auctioneer, not at other panes, not twice.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = LIST
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED = nil
dofile(path)
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 8)
check(#created == 0, "no import at a banker")
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 1 and created[1].name == "Carry test" and created[1].caller == "AuctionatorNeutralHouse",
  "imported at an auctioneer, under the list's name")
check(created[1] and created[1].strings[1] == "AuctionatorNeutralHouse|Draught of Water Breathing|true|629.5|26",
  "exact name, half a copper over the cap, quantity")
check(#created[1].strings == 4, "one search per item")
check(AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED == 2000, "stamp saved")
check(messages[1] and messages[1]:find('buy list "Carry test": 4 items, 10g 1s 82c at the caps', 1, true) ~= nil,
  "chat line with the total at the caps: " .. tostring(messages[1]))
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 1, "not imported again in the same session")

-- 2. After a reload with the same list: nothing; with a newer one: imported.
Reset(true)
dofile(path)
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 0, "same list after /reload is not imported again")
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 3000, name = "Carry 2", items = LIST.items}
dofile(path)
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 1 and created[1].name == "Carry 2", "a newer list is imported")

-- 3. Tooltips: the buy line, then the house to list on in its colour.
local lines = Tooltip(5996)
check(lines[1] == "Auction: x" and lines[2] == "Buy list: 26 at ≤ 6s 29c",
  "buy line after Auctionator's: " .. tostring(lines[2]))
check(lines[3] == "List on: |cffff9a2eBooty Bay|r at 13s 50c" and #lines == 3,
  "Booty Bay in its colour, then the price: " .. tostring(lines[3]))
lines = Tooltip(5750)
check(lines[3] == "List on: |cff3fa9ffStormwind|r at 60s 70c",
  "a resale on 110 names Stormwind: " .. tostring(lines[3]))
lines = Tooltip(249409)
check(lines[2] == "Buy list: 7 at ≤ 1g 8s 49c" and #lines == 2, "no list price, no list line: " .. tostring(lines[3]))
lines = Tooltip(40)
check(lines[3] == "List at: 95s 99c", "no sell house: the price alone, no house guessed: " .. tostring(lines[3]))
check(#Tooltip(2589) == 1, "no line for an item not on the list")

-- 4. No API: a message, no error.
Reset(false)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 4000, name = "x", items = LIST.items}
dofile(path)
local ok = pcall(handler, nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(ok and messages[1] and messages[1]:find("API not found", 1, true) ~= nil, "missing API: message, no error")
check(AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED == 3000, "missing API: stamp not advanced")

-- 5. No list: no frame, no tooltip hook.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = nil
local show = Auctionator.Tooltip.ShowTipWithPricingDBKey
dofile(path)
check(handler == nil and Auctionator.Tooltip.ShowTipWithPricingDBKey == show, "no list: nothing hooked")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

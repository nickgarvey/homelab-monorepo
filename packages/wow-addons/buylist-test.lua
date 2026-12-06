-- Unit test of AuctionatorNeutralHouse's BuyList.lua against a fake
-- Auctionator API, for the flake check. compat-test.lua checks the real
-- Auctionator's search strings on talos; advice-test.lua the rings, the
-- "List on" line and the post check, which read this list.
--
--   lua buylist-test.lua <AuctionatorNeutralHouse/BuyList.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local handler, messages, created, ns
local lists = {}

local function Reset(api)
  handler, messages, created, ns = nil, {}, {}, {}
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
    Shopping = {ListManager = {
      GetCount = function() return #lists end,
      GetByIndex = function(_, i) return {GetName = function() return lists[i] end} end,
      Delete = function(_, name)
        for i, n in ipairs(lists) do
          if n == name then table.remove(lists, i) return end
        end
        error("List doesn't exist")
      end,
    }},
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

-- Loads the file as WoW does: the addon's name and its private table.
local function Load()
  assert(loadfile(path))("AuctionatorNeutralHouse", ns)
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
  },
}

-- 1. Imports once at an auctioneer, not at other panes, not twice.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = LIST
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED = nil
Load()
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 8)
check(#created == 0, "no import at a banker")
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 1 and created[1].name == "Carry test" and created[1].caller == "AuctionatorNeutralHouse",
  "imported at an auctioneer, under the list's name")
check(created[1] and created[1].strings[1] == "AuctionatorNeutralHouse|Draught of Water Breathing|true|629.5|26",
  "exact name, half a copper over the cap, quantity")
check(#created[1].strings == 2, "one search per item")
check(AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED == 2000, "stamp saved")
check(messages[1] and messages[1]:find('buy list "Carry test": 2 items, 9g 22s 97c at the caps', 1, true) ~= nil,
  "chat line with the total at the caps: " .. tostring(messages[1]))
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 1, "not imported again in the same session")
check(ns.buyList and ns.buyList[5996] and ns.buyList[5996].house == 116, "the list is shared with Advice.lua (ns.buyList)")

-- 2. After a reload with the same list: nothing; with a newer one: imported.
Reset(true)
Load()
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 0, "same list after /reload is not imported again")
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 3000, name = "Carry 2", items = LIST.items}
Load()
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 1 and created[1].name == "Carry 2", "a newer list is imported")

-- 3. Tooltips: the buy line after Auctionator's (where to list is Advice.lua's).
local lines = Tooltip(5996)
check(lines[1] == "Auction: x" and lines[2] == "Buy list: 26 at ≤ 6s 29c" and #lines == 2,
  "buy line after Auctionator's: " .. tostring(lines[2]))
check(#Tooltip(2589) == 1, "no line for an item not on the list")

-- 3b. Items bought on 116 go to a second list, named for Booty Bay.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 3500, name = "Plan: Dec 4, 9:30pm", items = {
  LIST.items[1],
  {id = 17050, name = "Chan's Imperial Robes", qty = 1, max = 90000, list = 337200, house = 110, buy = 116},
}}
Load()
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#created == 2 and created[1].name == "Plan: Dec 4, 9:30pm" and #created[1].strings == 1
  and created[2].name == "Plan: Dec 4, 9:30pm (Booty Bay)" and #created[2].strings == 1
  and created[2].strings[1]:find("Chan's Imperial Robes", 1, true) ~= nil,
  "one list per buy house")
check(messages[2] and messages[2]:find('"Plan: Dec 4, 9:30pm (Booty Bay)": 1 items, 9g 0s 0c', 1, true) ~= nil,
  "chat line per list: " .. tostring(messages[2]))
lines = Tooltip(17050)
check(lines[2] == "Buy list: 1 at ≤ 9g 0s 0c in Booty Bay", "tooltip says where to buy: " .. tostring(lines[2]))

-- 3c. Importing a list deletes the dated lists of other days, not today's
-- earlier lists or undated ones.
lists = {"Plan: Dec 3, 10:45pm", "Plan: Dec 3, 10:45pm (Booty Bay)", "Mats", "Plan: Dec 4, 8:00pm", "Recipes: Dec 3, 8:01pm",
  "Plan: Dec 5, 9:00am", "Plan: Dec 5, 9:00am (Booty Bay)", "Plan for later"}
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 3600, name = "Plan: Dec 5, 9:30pm", items = LIST.items}
Load()
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(table.concat(lists, ";") == "Mats;Plan: Dec 5, 9:00am;Plan: Dec 5, 9:00am (Booty Bay);Plan for later",
  "other days' plan lists deleted: " .. table.concat(lists, ";"))
check(messages[1] == "Neutral House: deleted 4 shopping lists from earlier days", "chat line: " .. tostring(messages[1]))
lists = {"Mats"}
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 3700, name = "Carry 3", items = LIST.items}
Load()
handler(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(#lists == 1 and not messages[1]:find("deleted", 1, true), "an undated list deletes nothing")
lists = {}

-- 4. No API: a message, no error.
Reset(false)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = {generated = 4000, name = "x", items = LIST.items}
Load()
local ok = pcall(handler, nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
check(ok and messages[1] and messages[1]:find("API not found", 1, true) ~= nil, "missing API: message, no error")
check(AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST_IMPORTED == 3700, "missing API: stamp not advanced")

-- 5. No list: no frame, no tooltip hook, nothing shared.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = nil
local show = Auctionator.Tooltip.ShowTipWithPricingDBKey
Load()
check(handler == nil and Auctionator.Tooltip.ShowTipWithPricingDBKey == show and ns.buyList == nil, "no list: nothing hooked")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

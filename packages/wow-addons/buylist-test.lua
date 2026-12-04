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

local handler, bagHandler, messages, created, tooltipLines, bagSlots, onShow

-- A fake bag button: records the ring texture it is given.
local function Button(slot)
  local b = {slot = slot}
  function b:GetID() return self.slot end
  function b:GetWidth() return 37 end
  function b:CreateTexture()
    local t = {shown = false}
    function t:SetTexture(p) self.path = p end
    function t:SetBlendMode(m) self.blend = m end
    function t:SetPoint() end
    function t:SetSize(w, h) self.w, self.h = w, h end
    function t:SetVertexColor(r, g, bl) self.rgb = {r, g, bl} end
    function t:Show() self.shown = true end
    function t:Hide() self.shown = false end
    return t
  end
  return b
end

local function Reset(api)
  handler, bagHandler, messages, created, tooltipLines, onShow = nil, nil, {}, {}, {}, {}
  function CreateFrame()
    local f = {events = {}}
    function f:RegisterEvent(e) self.events[e] = true end
    function f:SetScript(_, fn)
      if self.events.BAG_UPDATE_DELAYED then bagHandler = fn else handler = fn end
    end
    return f
  end
  -- Bag 0 open in ContainerFrame1 with 3 slots; ContainerFrame2 closed.
  bagSlots = {}
  C_Container = {GetContainerItemID = function(bag, slot) return bagSlots[bag .. ":" .. slot] end}
  NUM_CONTAINER_FRAMES = 2
  ContainerFrameCombinedBags = nil
  for i = 1, 2 do
    local frame = {size = 3, bag = i - 1, shown = i == 1, name = "ContainerFrame" .. i}
    function frame:GetName() return self.name end
    function frame:GetID() return self.bag end
    function frame:IsShown() return self.shown end
    function frame:HookScript(script, fn) onShow[self.name] = fn end
    _G[frame.name] = frame
    for slot = 1, 3 do
      _G[frame.name .. "Item" .. slot] = Button(slot)
    end
  end
  ContainerFrame_Update = function() end
  function hooksecurefunc(name, fn)
    local orig = _G[name]
    _G[name] = function(...) orig(...) fn(...) end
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

-- 3b. Bag rings: the sell house's colour around listed items' slots.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = LIST
dofile(path)
bagSlots["0:1"], bagSlots["0:2"], bagSlots["0:3"] = 5750, 5996, 2589
onShow.ContainerFrame1(ContainerFrame1)
local function Ring(frame, slot) return _G[frame .. "Item" .. slot].neutralHouseRing end
check(Ring("ContainerFrame1", 1) and Ring("ContainerFrame1", 1).shown
  and Ring("ContainerFrame1", 1).rgb[3] == 1.0 and Ring("ContainerFrame1", 1).blend == "ADD",
  "Stormwind item: blue ring")
check(Ring("ContainerFrame1", 2) and Ring("ContainerFrame1", 2).shown and Ring("ContainerFrame1", 2).rgb[1] == 1.0
  and Ring("ContainerFrame1", 2).w > 37, "Booty Bay item: orange ring, larger than the slot")
check(Ring("ContainerFrame1", 3) == nil, "item not on the list: no ring")
-- The item moves away: the game redraws the bag, and the ring goes.
bagSlots["0:1"] = nil
ContainerFrame_Update(ContainerFrame1)
check(not Ring("ContainerFrame1", 1).shown, "ring hidden when the slot empties (ContainerFrame_Update)")
-- Bag contents change while open: BAG_UPDATE_DELAYED redraws.
bagSlots["0:3"] = 5750
bagHandler(nil, "BAG_UPDATE_DELAYED")
check(Ring("ContainerFrame1", 3) and Ring("ContainerFrame1", 3).shown, "ring drawn on BAG_UPDATE_DELAYED")
check(Ring("ContainerFrame2", 1) == nil, "closed bag: untouched")
-- An item on the list with no sell house: no ring, no colour guessed.
bagSlots["0:2"] = 40
bagHandler(nil, "BAG_UPDATE_DELAYED")
check(not Ring("ContainerFrame1", 2).shown, "no sell house: no ring")

-- 3c. Combined bags: buttons from the frame, bag from each button.
Reset(true)
AUCTIONATOR_NEUTRAL_HOUSE_BUYLIST = LIST
local combined = {shown = true}
function combined:IsShown() return self.shown end
function combined:HookScript(_, fn) onShow.combined = fn end
local cb = Button(4)
function cb:GetBagID() return 2 end
function combined:EnumerateValidItems()
  local done = false
  return function() if not done then done = true return 1, cb end end
end
ContainerFrameCombinedBags = combined
dofile(path)
bagSlots["2:4"] = 5996
onShow.combined(combined)
check(cb.neutralHouseRing and cb.neutralHouseRing.shown, "combined bags: ring on the enumerated button")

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
check(bagHandler == nil and next(onShow) == nil, "no list: no bag hooks")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

-- Unit test of AuctionatorNeutralHouse's Advice.lua against fake bags, a
-- fake tooltip and a fake C_AuctionHouse, for the flake check.
--
--   lua advice-test.lua <AuctionatorNeutralHouse/Advice.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local ns, handlers, messages, errors, bagSlots, onShow, slotLinks, npcFaction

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

local function Reset()
  ns, handlers, messages, errors, onShow, slotLinks = {}, {}, {}, {}, {}, {}
  npcFaction = "Alliance"
  function CreateFrame()
    local f = {events = {}}
    function f:RegisterEvent(e) self.events[e] = true end
    function f:SetScript(_, fn)
      for e in pairs(self.events) do handlers[e] = fn end
    end
    return f
  end
  Enum = {PlayerInteractionType = {Auctioneer = 21, Banker = 8}}
  C_Item = {GetItemInfoInstant = function(link) return tonumber(link:match("item:(%d+)")) end}
  WHITE_FONT_COLOR = {WrapTextInColorCode = function(_, s) return s end}
  function GetMoneyString(c)
    local g, s, cc = math.floor(c / 10000), math.floor(c / 100) % 100, c % 100
    return (g > 0 and g .. "g " or "") .. ((g > 0 or s > 0) and s .. "s " or "") .. cc .. "c"
  end
  function UnitFactionGroup() return npcFaction end
  function GetUnitName() return "Bankalt Gur" end
  SlashCmdList = {}
  AUCTIONATOR_NEUTRAL_HOUSE_TRADING = nil
  UIErrorsFrame = {AddMessage = function(_, m) table.insert(errors, m) end}
  Auctionator = {
    Constants = {IsForever = true},
    Utilities = {Message = function(m) table.insert(messages, m) end},
    Tooltip = {ShowTipWithPricingDBKey = function(frame) frame:AddDoubleLine("Auction", "x") end},
  }
  -- Bag 0 open in ContainerFrame1 with 3 slots; ContainerFrame2 closed.
  bagSlots = {}
  C_Container = {
    GetContainerItemID = function(bag, slot) return bagSlots[bag .. ":" .. slot] end,
    GetContainerItemInfo = function(bag, slot)
      local id = bagSlots[bag .. ":" .. slot]
      return id and {hyperlink = slotLinks[bag .. ":" .. slot] or ("|Hitem:" .. id .. "::|h")}
    end,
  }
  NUM_CONTAINER_FRAMES = 2
  ContainerFrameCombinedBags = nil
  for i = 1, 2 do
    local frame = {size = 3, bag = i - 1, shown = i == 1, name = "ContainerFrame" .. i}
    function frame:GetName() return self.name end
    function frame:GetID() return self.bag end
    function frame:IsShown() return self.shown end
    function frame:HookScript(_, fn) onShow[self.name] = fn end
    _G[frame.name] = frame
    for slot = 1, 3 do
      _G[frame.name .. "Item" .. slot] = Button(slot)
    end
  end
  ContainerFrame_Update = function() end
  -- Auctionator's Selling tab item frame: each fill of the price box is recorded.
  AuctionatorSaleItemMixin = {
    UpdateForNewItem = function(self) self:UpdateSalesPrice(1500) end,
    UpdateForNoItem = function(self) self:UpdateSalesPrice(0) end,
    ProcessItemResults = function(self) self:UpdateSalesPrice(1400) end,
    UpdateSalesPrice = function(self, price) table.insert(self.prices, price) end,
  }
  C_AuctionHouse = {PostItem = function() end, PostCommodity = function() end}
  function hooksecurefunc(t, name, fn)
    if type(t) == "string" then
      t, name, fn = _G, t, name
    end
    local orig = t[name]
    t[name] = function(...) orig(...) fn(...) end
  end
end

local function Load()
  assert(loadfile(path))("AuctionatorNeutralHouse", ns)
end

local function Tooltip(itemID)
  local lines = {}
  local frame = {AddDoubleLine = function(_, l, r) table.insert(lines, l .. ": " .. r) end}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(frame, {"k"}, "|Hitem:" .. itemID .. "::|h", 1)
  return lines
end

local function Ring(frame, slot) return _G[frame .. "Item" .. slot].neutralHouseRing end

-- A location in bag 0 for the posting API.
local function At(slot)
  return {GetBagAndSlot = function() return 0, slot end}
end

local ADVICE = {
  generated = 5000, interval_h = 8,
  items = {
    {id = 12810, name = "Enchanted Leather", action = "stop", house = 116, price = 0, expiries = 0, target = 0, vendor = 1000},
    {id = 5750, name = "Warchief's Girdle", action = "list", house = 110, price = 6070, expiries = 0, target = 0, vendor = 0},
    {id = 250980, name = "Spellblasting", action = "list", house = 116, price = 73366, expiries = 1, target = 40100, vendor = 0},
    {id = 274971, name = "Briny Seafood Stew", action = "list", house = 116, price = 1600, expiries = 0, target = 0, vendor = 0},
    {id = 254140, name = "Pattern: Bottomless Reagent Bag", action = "stop", house = 116, price = 0, expiries = 0, target = 0, vendor = 0},
    {id = 2592, name = "Wool Cloth", action = "hold", house = 110, price = 500, expiries = 0, target = 0, vendor = 33},
    {id = 18255, name = "Runn Tum Tuber", action = "list", house = 116, price = 1500, expiries = 0, target = 0, vendor = 5, probe = true},
  },
}

-- 1. Tooltips.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
Load()
local lines = Tooltip(12810)
check(lines[2] == "|cffff3333Stop listing|r: vendor 10s 0c each, or hold", "stop: red line with the vendor price: " .. tostring(lines[2]))
lines = Tooltip(254140)
check(lines[2] == "|cffff3333Stop listing|r: hold", "stop with no vendor price (merchants won't buy it): hold only: " .. tostring(lines[2]))
lines = Tooltip(5750)
check(lines[2] == "List on: |cff3fa9ffStormwind|r at 60s 70c", "list on Stormwind in blue: " .. tostring(lines[2]))
lines = Tooltip(250980)
check(lines[2] == "Relist on: |cffff9a2eBooty Bay|r at ≤ 7g 33s 66c (step 1 of 3, sells at 4g 1s 0c)",
  "after an expiry: relist at the step-down price: " .. tostring(lines[2]))
lines = Tooltip(2592)
check(lines[2] == "|cff9d9d9dHold|r: over this check's posts; list it at a later check", "hold: grey line: " .. tostring(lines[2]))
lines = Tooltip(18255)
check(lines[2] == "List on: |cffff9a2eBooty Bay|r at 15s 0c|cffb48cff (probe)|r", "probe: marked in purple: " .. tostring(lines[2]))
check(#Tooltip(2589) == 1, "no line for an item with no advice")

-- 2. The buy list stands in for items the advice doesn't cover; a house-less
-- buy list entry gives nothing.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
ns.buyList = {
  [9367] = {id = 9367, name = "Plans: Golden Scale Gauntlets", list = 119900, house = 116},
  [40] = {id = 40, name = "Recruit's Boots", list = 9599, house = 0},
  [5750] = {id = 5750, name = "Warchief's Girdle", list = 9999, house = 116},
}
Load()
lines = Tooltip(9367)
check(lines[2] == "List on: |cffff9a2eBooty Bay|r at 11g 99s 0c", "buy list fallback: " .. tostring(lines[2]))
check(#Tooltip(40) == 1, "buy list entry without a house: no line")
check(Tooltip(5750)[2] == "List on: |cff3fa9ffStormwind|r at 60s 70c", "the advice wins over the buy list")

-- 2b. A copy bought from a bargain list made since the advice was written
-- lists where the newest list made in the last 24h says, for its exact
-- suffix; it wins over the buy list, and the advice over it.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
Auctionator.Utilities.SuffixBonusIDs = {[12718] = 5, [12759] = 40}
Auctionator.Utilities.SuffixLabels = {[5] = "of the Eagle", [40] = "of Holy Wrath"}
function time() return 200000 end
AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS = {lists = {
  {name = "Bargains: Dec 10, 09:00", created = 200000 - 25 * 3600, house = 110, items = {
    {id = 9783, key = "9783:of Holy Wrath", name = "Raider's Chestpiece", cap = 2000, list = 1, sell = 116},
    {id = 4000, key = "4000", name = "Old Bargain", cap = 100, list = 500, sell = 110},
  }},
  {name = "Bargains: Dec 11, 22:04", created = 200000 - 600, house = 110, items = {
    {id = 9783, key = "9783:of Holy Wrath", name = "Raider's Chestpiece", cap = 2740, list = 6569, sell = 110},
    {id = 11998, key = "11998:of the Eagle", name = "Jet Loop", cap = 5000, list = 19950, sell = 110},
    {id = 5750, key = "5750", name = "Warchief's Girdle", cap = 100, list = 99999, sell = 116},
  }},
  {name = "Bargains: Dec 11, 21:00", created = 200000 - 4000, house = 116, items = {
    {id = 9783, key = "9783:of Holy Wrath", name = "Raider's Chestpiece", cap = 2000, list = 3, sell = 116},
  }},
}}
ns.buyList = {[11998] = {id = 11998, name = "Jet Loop", list = 1, house = 116}}
Load()
local function SuffixLink(id, bonus) return "|Hitem:" .. id .. "::::::::1:1491:::1:" .. bonus .. "::::::|h" end
local function SuffixTip(id, bonus)
  local out = {}
  local frame = {AddDoubleLine = function(_, l, r) table.insert(out, l .. ": " .. r) end}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(frame, {"k"}, SuffixLink(id, bonus), 1)
  return out
end
check(SuffixTip(9783, 12759)[2] == "List on: |cff3fa9ffStormwind|r at 65s 69c",
  "bargain fallback: the newest list's line for the suffix: " .. tostring(SuffixTip(9783, 12759)[2]))
check(#SuffixTip(9783, 12718) == 1, "bargain fallback: another suffix of the item gets nothing")
check(SuffixTip(11998, 12718)[2] == "List on: |cff3fa9ffStormwind|r at 1g 99s 50c", "the bargain list wins over the buy list")
check(Tooltip(5750)[2] == "List on: |cff3fa9ffStormwind|r at 60s 70c", "the advice wins over the bargain list")
check(#Tooltip(4000) == 1, "a bargain list over 24h old gives nothing")
AUCTIONATOR_NEUTRAL_HOUSE_BARGAINS, time = nil, nil

-- 3. Bag rings: blue, orange, red; none for an item without advice.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
Load()
bagSlots["0:1"], bagSlots["0:2"], bagSlots["0:3"] = 5750, 274971, 12810
onShow.ContainerFrame1(ContainerFrame1)
local r1, r2, r3 = Ring("ContainerFrame1", 1), Ring("ContainerFrame1", 2), Ring("ContainerFrame1", 3)
check(r1 and r1.shown and r1.rgb[3] == 1.0 and r1.blend == "ADD", "Stormwind item: blue ring")
check(r2 and r2.shown and r2.rgb[1] == 1.0 and r2.rgb[2] == 0.6 and r2.w > 37, "Booty Bay item: orange ring, larger than the slot")
check(r3 and r3.shown and r3.rgb[1] == 1.0 and r3.rgb[2] == 0.15, "stop item: red ring")
bagSlots["0:3"] = 2592
ContainerFrame_Update(ContainerFrame1)
local r4 = Ring("ContainerFrame1", 3)
check(r4 and r4.shown and r4.rgb[1] == 0.55 and r4.rgb[3] == 0.55, "held-over item: grey ring")
bagSlots["0:3"] = 2589
ContainerFrame_Update(ContainerFrame1)
check(not Ring("ContainerFrame1", 3).shown, "ring hidden when the slot holds an item without advice (ContainerFrame_Update)")
bagSlots["0:1"] = nil
handlers.BAG_UPDATE_DELAYED(nil, "BAG_UPDATE_DELAYED")
check(not Ring("ContainerFrame1", 1).shown, "ring hidden when the slot empties (BAG_UPDATE_DELAYED)")
check(Ring("ContainerFrame2", 1) == nil, "closed bag: untouched")

-- 3b. Rings only on trading characters: Bankalt Gur by default, others after
-- /trading on; /trading off turns them off, Bankalt Gur's too.
local function Trading(arg)
  messages = {}
  SlashCmdList.AUCTIONATORNEUTRALHOUSETRADING(arg)
  return messages[#messages]
end
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
function GetUnitName() return "Fug Gur" end
Load()
check(SLASH_AUCTIONATORNEUTRALHOUSETRADING1 == "/trading", "/trading registered")
bagSlots["0:1"] = 5750
onShow.ContainerFrame1(ContainerFrame1)
check(not (Ring("ContainerFrame1", 1) and Ring("ContainerFrame1", 1).shown), "another character: no ring by default")
local said = Trading("")
check(said and said:find("bag rings off for this character (by default)", 1, true), "/trading: off by default: " .. tostring(said))
said = Trading(" ON ")
check(AUCTIONATOR_NEUTRAL_HOUSE_TRADING == true and Ring("ContainerFrame1", 1).shown, "/trading on: saved, ring drawn at once")
check(said and said:find("bag rings on for this character (set by /trading)", 1, true), "/trading on: says so: " .. tostring(said))
Trading("off")
check(AUCTIONATOR_NEUTRAL_HOUSE_TRADING == false and not Ring("ContainerFrame1", 1).shown, "/trading off: saved, ring hidden")
said = Trading("maybe")
check(said == "Neutral House: /trading on | off" and AUCTIONATOR_NEUTRAL_HOUSE_TRADING == false, "/trading with a bad argument: usage, nothing changed")
function GetUnitName() return "Bankalt-Gur" end
AUCTIONATOR_NEUTRAL_HOUSE_TRADING = nil
said = Trading("")
check(said and said:find("(the bank alt, by default)", 1, true), "Bankalt-Gur spelt with a dash: trading by default: " .. tostring(said))
Trading("off")
check(not Ring("ContainerFrame1", 1).shown, "the bank alt turned off: no ring")

-- 4. Combined bags: buttons from the frame, bag from each button.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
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
Load()
bagSlots["2:4"] = 12810
onShow.combined(combined)
check(cb.neutralHouseRing and cb.neutralHouseRing.shown, "combined bags: ring on the enumerated button")

-- 5. The post check.
local function Post(npc, slot, item, duration, unit, commodity)
  messages, errors = {}, {}
  npcFaction = npc
  handlers.PLAYER_INTERACTION_MANAGER_FRAME_SHOW(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
  bagSlots["0:" .. slot] = item
  if commodity then
    C_AuctionHouse.PostCommodity(At(slot), duration, 5, unit)
  else
    C_AuctionHouse.PostItem(At(slot), duration, 1, nil, unit)
  end
  return errors
end
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
Load()
local e = Post("Alliance", 1, 5750, 2, 7000)
check(#e == 0, "right house, 8h, first listing above the advice: no warning (a high first try is fine)")
e = Post(nil, 1, 5750, 2, 6070)
check(#e == 1 and e[1]:find("list it on Stormwind, not Booty Bay", 1, true), "wrong house: " .. tostring(e[1]))
e = Post(nil, 1, 12810, 2, 29996, true)
check(#e == 1 and e[1]:find("Enchanted Leather: stop listing", 1, true), "stop item: " .. tostring(e[1]))
e = Post("Alliance", 1, 2592, 2, 500, true)
check(#e == 1 and e[1]:find("Wool Cloth: hold it for a later check", 1, true), "held-over item: " .. tostring(e[1]))
e = Post(nil, 1, 250980, 2, 89999)
check(#e == 1 and e[1]:find("relist at ≤ 7g 33s 66c, not 8g 99s 99c", 1, true), "relisted after an expiry without stepping down: " .. tostring(e[1]))
e = Post(nil, 1, 250980, 2, 73000)
check(#e == 0, "relisted at the step-down price: no warning")
e = Post(nil, 1, 274971, 3, 1600, true)
check(#e == 1 and e[1]:find("posted for 24h; the check interval is 8h", 1, true), "wrong duration: " .. tostring(e[1]))
check(messages[1] and messages[1]:find("Neutral House:", 1, true), "warnings also go to chat")
e = Post("Horde", 1, 5750, 2, 6070)
check(#e == 0, "a Horde auctioneer: no house check")
e = Post("Alliance", 1, 2589, 3, 100)
check(#e == 0, "item without advice: no warning")

-- 6. The Selling tab: the advice line, the price and the duration.
local function SaleFrame()
  local f = {prices = {}, TitleArea = {Text = {}}, Duration = {}}
  for k, v in pairs(AuctionatorSaleItemMixin) do f[k] = v end
  function f:CreateFontString()
    local l = {}
    function l:SetPoint() end
    function l:SetText(t) self.text = t end
    return l
  end
  function f.Duration:SetSelectedValue(v) self.value = v end
  return f
end
local function Select(npc, itemID, isCommodity)
  npcFaction = npc
  handlers.PLAYER_INTERACTION_MANAGER_FRAME_SHOW(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
  local f = SaleFrame()
  f.itemInfo = {itemID = itemID, isCommodity = isCommodity}
  f:UpdateForNewItem()
  f:ProcessItemResults()
  return f
end
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
Load()
local f = Select("Alliance", 5750)
check(f.prices[#f.prices] == 6070 and #f.prices == 4,
  "auction at its house: the advice price replaces Auctionator's, after the database price and after the search: " .. table.concat(f.prices, ","))
check(f.neutralHouseAdvice.text == "List on |cff3fa9ffStormwind|r at 60s 70c", "its line: " .. tostring(f.neutralHouseAdvice.text))
check(f.Duration.value == 24, "the duration is set to the 8h check interval")
f = Select(nil, 5750)
check(f.prices[#f.prices] == 1400 and f.neutralHouseAdvice.text == "|cffff3333Wrong house:|r list on |cff3fa9ffStormwind|r",
  "wrong house: Auctionator's price stays, the line warns: " .. tostring(f.neutralHouseAdvice.text))
f = Select(nil, 250980)
check(f.prices[#f.prices] == 73366 and f.neutralHouseAdvice.text:find("Relist on", 1, true),
  "after an expiry: the step-down price: " .. tostring(f.neutralHouseAdvice.text))
f = Select(nil, 274971, true)
check(f.prices[#f.prices] == 1400 and f.neutralHouseAdvice.text == "List on |cffff9a2eBooty Bay|r at the floor",
  "commodity: Auctionator's price stays: " .. tostring(f.neutralHouseAdvice.text))
local PROBE_MARK = "|cffb48cffPROBE|r  ·  "
f = Select(nil, 18255, true)
check(f.neutralHouseAdvice.text == PROBE_MARK .. "List on |cffff9a2eBooty Bay|r at the floor",
  "commodity probe: marked first: " .. tostring(f.neutralHouseAdvice.text))
f = Select(nil, 18255)
check(f.prices[#f.prices] == 1500 and f.neutralHouseAdvice.text == PROBE_MARK .. "List on |cffff9a2eBooty Bay|r at 15s 0c",
  "auction probe: marked first, once: " .. tostring(f.neutralHouseAdvice.text))
f = Select("Alliance", 18255, true)
check(f.neutralHouseAdvice.text == PROBE_MARK .. "|cffff3333Wrong house:|r list on |cffff9a2eBooty Bay|r",
  "probe at the wrong house: still marked: " .. tostring(f.neutralHouseAdvice.text))
f = Select(nil, 12810, true)
check(f.prices[#f.prices] == 1400 and f.neutralHouseAdvice.text:find("Stop listing", 1, true) and f.Duration.value == nil,
  "stop item: the line only: " .. tostring(f.neutralHouseAdvice.text))
f = Select("Alliance", 2592, true)
check(f.neutralHouseAdvice.text:find("Hold", 1, true) and f.Duration.value == nil,
  "held-over item: the line only: " .. tostring(f.neutralHouseAdvice.text))
f = Select("Horde", 5750)
check(f.prices[#f.prices] == 1400 and f.neutralHouseAdvice.text:find("List on", 1, true),
  "a Horde auctioneer: the line, no price")
f = Select("Alliance", 2589)
check(f.prices[#f.prices] == 1400 and f.neutralHouseAdvice.text == "" and f.Duration.value == nil, "item without advice: untouched")
f.itemInfo = nil
f:UpdateForNoItem()
check(f.neutralHouseAdvice.text == "", "no item: the line is cleared")

-- 6b. Random suffixes: the Selling tab counts the live copies of the
-- item's own suffix, and the post check catches another suffix's price.
-- Cobalt Ring of the Monkey on 110, 2026-12-07: advised at 2g, the copies
-- listed all other suffixes from 35s.
local MONKEY = "|cff1eff00|Hitem:11984::::::::1:1491:::1:12721::::::|h[Cobalt Ring of the Monkey]|h|r"
local EAGLE = "|cff1eff00|Hitem:11984::::::::1:1491:::1:12718::::::|h[Cobalt Ring of the Eagle]|h|r"
local results
local function Suffixes()
  Auctionator.Utilities.SuffixBonusIDs = {[12718] = 5, [12721] = 51, [12749] = 30}
  C_AuctionHouse.GetNumItemSearchResults = function() return #results end
  C_AuctionHouse.GetItemSearchResultInfo = function(_, i) return results[i] end
end
local RING = {generated = 5000, interval_h = 8, items = {
  {id = 11984, name = "Cobalt Ring of the Monkey", action = "list", house = 110, price = 20000, expiries = 0, target = 0, vendor = 0},
}}
local function SelectLink(npc, itemID, link)
  npcFaction = npc
  handlers.PLAYER_INTERACTION_MANAGER_FRAME_SHOW(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
  local f = SaleFrame()
  f.itemInfo = {itemID = itemID, itemLink = link}
  f:UpdateForNewItem()
  f:ProcessItemResults({itemID = itemID})
  return f
end
Reset()
Suffixes()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = RING
Load()
check(ns.SuffixOf(MONKEY) == 12721 and ns.SuffixOf(EAGLE) == 12718, "suffix bonus ids from links")
check(ns.SuffixOf(nil) == nil, "no link (an empty bag slot): suffix unknown, no error")
check(ns.SuffixOf("|cff0070dd|Hitem:10331::::::::1:1491::1::1:28:5247:::::|h[Scarlet Gauntlets]|h|r") == 0,
  "no suffix: 0 (modifiers are not bonus ids)")
check(ns.SuffixOf("|cff1eff00|Hitem:10391::::::::1:1491::1:1:12727:1:28:5251:::::|h[x]|h|r") == 0,
  "a bonus id that is not a suffix: 0")
results = {
  {itemLink = EAGLE, buyoutAmount = 3500},
  {itemLink = EAGLE, buyoutAmount = 4000},
  {itemLink = MONKEY, buyoutAmount = 20000, containsOwnerItem = true},
}
local f = SelectLink("Alliance", 11984, MONKEY)
check(f.prices[#f.prices] == 20000, "the advice price still goes in the box")
check(f.neutralHouseAdvice.text == "List on |cff3fa9ffStormwind|r at 2g 0s 0c  ·  this suffix: none listed (other suffixes from 35s 0c)",
  "no other copy of the suffix (ours left out): " .. tostring(f.neutralHouseAdvice.text))
slotLinks["0:1"] = MONKEY
local e = Post("Alliance", 1, 11984, 2, 3465)
check(#e == 1 and e[1]:find("is another suffix's price", 1, true), "posted at another suffix's price: " .. tostring(e[1]))
e = Post("Alliance", 1, 11984, 2, 19999)
check(#e == 0, "posted at the advice: no warning")
-- Copies of the suffix listed: counted, and a price at them is fine.
results = {
  {itemLink = EAGLE, buyoutAmount = 3500},
  {itemLink = MONKEY, buyoutAmount = 3800},
  {itemLink = MONKEY, buyoutAmount = 6000},
}
f = SelectLink("Alliance", 11984, MONKEY)
check(f.neutralHouseAdvice.text:find("this suffix: 2 listed from 38s 0c", 1, true), "copies of the suffix: " .. tostring(f.neutralHouseAdvice.text))
e = Post("Alliance", 1, 11984, 2, 3500)
check(#e == 0, "a copy of the suffix that cheap: no warning")
-- A new item clears the note until its results come in; a plain item gets none.
f.itemInfo = {itemID = 11984, itemLink = MONKEY}
f:UpdateForNewItem()
check(not f.neutralHouseAdvice.text:find("this suffix", 1, true), "new item: the old note is cleared")
results = {{itemLink = "|cff1eff00|Hitem:5750::::::::1:1491::::::::|h[Warchief's Girdle]|h|r", buyoutAmount = 1}}
f = SelectLink("Alliance", 5750, "|cff1eff00|Hitem:5750::::::::1:1491::::::::|h[Warchief's Girdle]|h|r")
check(not (f.neutralHouseAdvice.text or ""):find("this suffix", 1, true), "plain item: no note")
-- Without Forever's suffix table: no note, no suffix warning.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = RING
Load()
results = {{itemLink = EAGLE, buyoutAmount = 3500}}
C_AuctionHouse.GetNumItemSearchResults = function() return #results end
C_AuctionHouse.GetItemSearchResultInfo = function(_, i) return results[i] end
f = SelectLink("Alliance", 11984, MONKEY)
check(f.neutralHouseAdvice.text == "List on |cff3fa9ffStormwind|r at 2g 0s 0c", "no suffix table: the line only: " .. tostring(f.neutralHouseAdvice.text))

-- 6c. Two suffixes of one item, each with its own line: the link's suffix
-- picks the line; without the suffix table, the strongest (first) one.
local WHALE = "|cff1eff00|Hitem:9756::::::::1:1491:::1:12719::::::|h[Nomad Trousers of the Whale]|h|r"
local SORC = "|cff1eff00|Hitem:9756::::::::1:1491:::1:12745::::::|h[Nomad Trousers of the Sorcerer]|h|r"
local NOMAD = {generated = 5000, interval_h = 8, items = {
  {id = 9756, name = "Nomad Trousers of the Sorcerer", action = "stop", house = 116, price = 0, expiries = 0, target = 0, vendor = 120, bonus = "12745"},
  {id = 9756, name = "Nomad Trousers of the Whale", action = "list", house = 116, price = 349, expiries = 0, target = 0, vendor = 120, bonus = "12719"},
}}
local function TipFor(link)
  local out = {}
  local frame = {AddDoubleLine = function(_, l, r) table.insert(out, l .. ": " .. r) end}
  Auctionator.Tooltip.ShowTipWithPricingDBKey(frame, {"k"}, link, 1)
  return out
end
Reset()
Auctionator.Utilities.SuffixBonusIDs = {[12719] = 6, [12745] = 30}
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = NOMAD
Load()
check((TipFor(WHALE)[2] or ""):find("List on", 1, true), "the Whale's own line: " .. tostring(TipFor(WHALE)[2]))
check((TipFor(SORC)[2] or ""):find("Stop listing", 1, true), "the Sorcerer's own line: " .. tostring(TipFor(SORC)[2]))
check(#TipFor("|cff1eff00|Hitem:9756::::::::1:1491:::1:12718::::::|h[Nomad Trousers of the Eagle]|h|r") == 1,
  "a suffix with no line never takes another suffix's")
slotLinks["0:1"] = WHALE
local e = Post(nil, 1, 9756, 2, 349)
check(#e == 0, "posting the Whale: no stop warning")
slotLinks["0:1"] = SORC
e = Post(nil, 1, 9756, 2, 349)
check(#e == 1 and e[1]:find("stop listing", 1, true), "posting the Sorcerer: stop: " .. tostring(e[1]))
f = SelectLink(nil, 9756, WHALE)
check(f.neutralHouseAdvice.text:find("List on", 1, true) and f.prices[#f.prices] == 349, "Selling tab: the Whale's line and price")
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = NOMAD
Load()
check((TipFor(WHALE)[2] or ""):find("Stop listing", 1, true), "no suffix table: the strongest line")
-- Auctionator without the Selling methods: the rest still loads.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = ADVICE
AuctionatorSaleItemMixin.ProcessItemResults = nil
local newItem = AuctionatorSaleItemMixin.UpdateForNewItem
Load()
check(AuctionatorSaleItemMixin.UpdateForNewItem == newItem and #Tooltip(5750) == 2, "a Selling tab without the methods is left alone")

-- 6d. The post-time price. Recipe: Mightfish Steak on 116, 2026-12-15:
-- planned at 4g 27s 50c, bought at 2g 09s 89c; by posting time other
-- sellers asked 2g 50s, 3g 50s and 4g 50s.
local now = 1797312000
time = function() return now end
local MIGHTFISH = {id = 13948, name = "Recipe: Mightfish Steak", action = "list", house = 116, price = 42750,
  expiries = 0, target = 0, vendor = 5000, cost = 20989, deposit = 5000, sale_hours = 60,
  sales = {27500, 30000, 30000, 32000, 35000, 37500, 43500, 45000, 45000, 47600}}
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = {generated = 5000, interval_h = 8, items = {MIGHTFISH}}
AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG = nil
Load()
local asks = {25000, 35000, 45000}
local best, free = ns.PostPrice(MIGHTFISH, asks, asks, 8)
-- 3g 49s 99c: 6 sales at or over it (0.8 per 8h) shared with 1 copy ahead
-- and ours: p 0.4; nets 2g 97s 49c - 2g 09s 89c = 87s 60c; expects
-- 0.4 × 87s 60c - 0.6 × 50s = 5s 04c. The plan's 4g 27s 50c expects a loss
-- behind two copies, and 2g 49s 99c nets 2s 60c, under the 35s floor.
check(best and best.price == 34999 and math.abs(best.p - 0.4) < 1e-9 and best.net == 8760 and math.abs(best.ev - 504) < 1e-6,
  "post-time price: second in line at 3g 49s 99c: " .. tostring(best and best.price))
check(free and free.price == 34999, "the floor doesn't bind: the best without it is the same")
local dear = {}
for k, v in pairs(MIGHTFISH) do dear[k] = v end
dear.cost = 27000
best, free = ns.PostPrice(dear, asks, asks, 8)
check(best and best.price == 42750 and free and free.price == 34999,
  "a dearer copy: the floor keeps it over cost + 35s; the best without it is logged: " .. tostring(best and best.price))
local relist = {}
for k, v in pairs(MIGHTFISH) do relist[k] = v end
relist.expiries, relist.price = 1, 30000
best = ns.PostPrice(relist, asks, asks, 8)
check(best and best.price == 30000, "a relist stays at or under the step-down price: " .. tostring(best and best.price))
local probe = {}
for k, v in pairs(MIGHTFISH) do probe[k] = v end
probe.probe = true
check(ns.PostPrice(probe, asks, asks, 8) == nil, "a probe keeps its plan's price")
check(ns.PostPrice(ADVICE.items[2], asks, asks, 8) == nil, "no sales exported: the advice price stands")
best = ns.PostPrice(MIGHTFISH, {25000, 34000, 35000, 45000}, {25000, 35000, 45000}, 8)
check(best and best.price == 34999 and best.ahead == 2, "our own copy is ahead but no candidate: " .. tostring(best and best.ahead))

-- In the Selling tab: the box takes the post-time price once the search is
-- in, the line says why, and the post is logged.
results = {{buyoutAmount = 25000}, {buyoutAmount = 35000}, {buyoutAmount = 45000}}
C_AuctionHouse.GetNumItemSearchResults = function() return #results end
C_AuctionHouse.GetItemSearchResultInfo = function(_, i) return results[i] end
local LINK = "|cffffffff|Hitem:13948::::::::1:1491::::::::|h[Recipe: Mightfish Steak]|h|r"
f = SelectLink(nil, 13948, LINK)
check(f.prices[#f.prices] == 34999, "Selling tab: the post-time price in the box: " .. tostring(f.prices[#f.prices]))
check(f.neutralHouseAdvice.text:find("post at 3g 49s 99c: 1 ahead, p 0.40, nets 87s 60c, expects 5s 4c", 1, true),
  "Selling tab: the post-time line: " .. tostring(f.neutralHouseAdvice.text))
slotLinks["0:1"] = LINK
Post(nil, 1, 13948, 2, 34000)
local log = AUCTIONATOR_NEUTRAL_HOUSE_POSTLOG
local r = log and log.posts and log.posts[1]
check(r and r.suggested == 34999 and r.posted == 34000 and r.advice == 42750 and r.house == 116 and r.hours == 8
  and r.cost == 20989 and r.posted_ahead == 1 and r.t == now and #r.asks == 3,
  "the post is logged: suggested, posted, the advice, the house and the asks seen")
check(r and math.abs(r.posted_p - 0.4) < 1e-9, "the log has the model's p at the posted price")
Post(nil, 1, 13948, 2, 34000, true)
check(#log.posts == 1, "a commodity post is not logged")
now = now + 16 * 60
Post(nil, 1, 13948, 2, 34000)
check(#log.posts == 1, "a post long after the decision is not logged against it")
now = now - 16 * 60
Post("Alliance", 1, 13948, 2, 34000)
check(#log.posts == 1, "a post at another house than the decision's is not logged")
log.posts[1].t = now - 61 * 24 * 3600
Post(nil, 1, 13948, 2, 34999)
check(#log.posts == 1 and log.posts[1].posted == 34999, "records over 60 days old are dropped")
-- With timers, the advice's price waits for the live search: Auctionator's
-- stays in the box meanwhile and the line says so; the search's post-time
-- price goes in when it lands; with no search after the wait, the advice's
-- price goes in, labelled. A search that lands before our new-item hook
-- stands.
local timers = {}
C_Timer = {After = function(_, fn) timers[#timers + 1] = fn end}
npcFaction = nil
handlers.PLAYER_INTERACTION_MANAGER_FRAME_SHOW(nil, "PLAYER_INTERACTION_MANAGER_FRAME_SHOW", 21)
f = SaleFrame()
f.itemInfo = {itemID = 13948, itemLink = LINK}
f:UpdateForNewItem()
check(f.prices[#f.prices] == 1500 and #timers == 1, "waiting: Auctionator's price stays, a timer is set: " .. table.concat(f.prices, ","))
check(f.neutralHouseAdvice.text:find("waiting for the live listings", 1, true), "waiting: the line says so")
f:ProcessItemResults({itemID = 13948})
check(f.prices[#f.prices] == 34999, "the search lands: the post-time price: " .. tostring(f.prices[#f.prices]))
timers[1]()
check(f.prices[#f.prices] == 34999, "the timer after the search changes nothing")
timers = {}
f = SaleFrame()
f.itemInfo = {itemID = 13948, itemLink = LINK}
f:UpdateForNewItem()
timers[1]()
check(f.prices[#f.prices] == 42750 and f.neutralHouseAdvice.text:find("no live listings came back", 1, true),
  "no search: the advice's price after the wait, labelled: " .. tostring(f.prices[#f.prices]))
timers = {}
f = SaleFrame()
f.itemInfo = {itemID = 13948, itemLink = LINK}
f:ProcessItemResults({itemID = 13948})
f:UpdateForNewItem()
check(f.prices[#f.prices] == 34999 and #timers == 0, "a search before the new-item hook stands: " .. table.concat(f.prices, ","))
C_Timer = nil
time = nil

-- 7. No advice and no buy list: nothing hooked.
Reset()
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = nil
local show, postItem, newItem2 = Auctionator.Tooltip.ShowTipWithPricingDBKey, C_AuctionHouse.PostItem, AuctionatorSaleItemMixin.UpdateForNewItem
Load()
check(Auctionator.Tooltip.ShowTipWithPricingDBKey == show and C_AuctionHouse.PostItem == postItem and AuctionatorSaleItemMixin.UpdateForNewItem == newItem2
  and next(handlers) == nil and next(onShow) == nil and next(SlashCmdList) == nil, "no advice: nothing hooked")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

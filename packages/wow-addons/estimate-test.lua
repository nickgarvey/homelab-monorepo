-- Unit test of AuctionatorNeutralHouse's PriceNet.lua and Estimate.lua against
-- a fake item API and a fake tooltip, with a tiny network made by the gear
-- model's exporter (estimate-fixture.lua), for the flake check.
--
--   lua estimate-test.lua <AuctionatorNeutralHouse dir> <estimate-fixture.lua>

local dir, fixture = arg[1], arg[2]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

-- Items by id: GetItemInfo's returns for the plain item, and per suffix
-- bonus id the suffixed name and stats.
local items, loaded, postCall

local function Link(id, bonus)
  if bonus then
    return "|cff1eff00|Hitem:" .. id .. "::::::::30:::1:" .. bonus .. "|h[x]|h|r"
  end
  return "|cff1eff00|Hitem:" .. id .. "::::::::30::::|h[x]|h|r"
end

local function Parse(link)
  local id = tonumber(link:match("item:(%d+)"))
  local bonus = tonumber(link:match(":1:(%d+)|h"))
  return id, bonus
end

local function Reset()
  loaded, postCall = {}, nil
  items = {
    -- a green cloak, bind on equip, with two suffixes
    [7411] = {name = "Infiltrator Cloak", quality = 2, ilvl = 31, req = 26, equip = "INVTYPE_CLOAK", sell = 129,
      class = 4, subclass = 1, bind = 2, stats = {RESISTANCE0_NAME = 22},
      suffixes = {[12731] = {name = "Infiltrator Cloak of the Bear", stats = {ITEM_MOD_STAMINA_SHORT = 6, RESISTANCE0_NAME = 22}},
        [12719] = {name = "Infiltrator Cloak of the Eagle", stats = {ITEM_MOD_STAMINA_SHORT = 3, RESISTANCE0_NAME = 22}}}},
    [100] = {name = "Plain Wristguards", quality = 1, ilvl = 10, req = 5, equip = "INVTYPE_WRIST", sell = 20,
      class = 4, subclass = 2, bind = 0, stats = {}},
    [200] = {name = "Bound Wristguards", quality = 3, ilvl = 40, req = 35, equip = "INVTYPE_WRIST", sell = 2000,
      class = 4, subclass = 2, bind = 1, stats = {}},
    [300] = {name = "Linen Cloth", quality = 1, ilvl = 5, req = 0, equip = "", sell = 13, class = 7, subclass = 5,
      bind = 0, stats = {}},
  }
  for id in pairs(items) do loaded[id] = true end
  Enum = {TooltipDataType = {Item = 0}}
  TooltipDataProcessor = {AddTooltipPostCall = function(kind, fn) if kind == 0 then postCall = fn end end}
  ITEM_SOULBOUND = "Soulbound"
  WHITE_FONT_COLOR = {WrapTextInColorCode = function(_, s) return s end}
  function GetMoneyString(c)
    local g, s, cc = math.floor(c / 10000), math.floor(c / 100) % 100, c % 100
    return (g > 0 and g .. "g " or "") .. ((g > 0 or s > 0) and s .. "s " or "") .. cc .. "c"
  end
  C_Item = {
    GetItemInfoInstant = function(link) return (Parse(link)) end,
    GetItemInfo = function(q)
      local id, bonus
      if type(q) == "number" then id = q else id, bonus = Parse(q) end
      local it = items[id]
      if not (it and loaded[id]) then return nil end
      local name = bonus and it.suffixes[bonus].name or it.name
      return name, q, it.quality, it.ilvl, it.req, "", "", 1, it.equip, 0, it.sell, it.class, it.subclass, it.bind
    end,
    GetItemStats = function(link)
      local id, bonus = Parse(link)
      return bonus and items[id].suffixes[bonus].stats or items[id].stats
    end,
  }
  Auctionator = {Constants = {IsForever = true}}
  AUCTIONATOR_NEUTRAL_HOUSE_DATA = {houses = {
    [110] = {time = 0, items = {["7411:12719"] = {5000, 1}}},
    [116] = {time = 0, items = {}},
  }}
  AUCTIONATOR_NEUTRAL_HOUSE_PRICENET = nil
  dofile(fixture)
  local ns = {}
  -- NeutralHouse.lua's CollectorKey: the id, or "<id>:<bonus ids>"
  ns.CollectorKey = function(link)
    local id, bonus = Parse(link)
    return bonus and (id .. ":" .. bonus) or id, id
  end
  assert(loadfile(dir .. "/PriceNet.lua"))(nil, ns)
  assert(loadfile(dir .. "/Estimate.lua"))(nil, ns)
  return ns
end

-- A fake tooltip showing a link, with extra left-hand lines; returns the
-- lines the hook added.
local function Hover(link, lines)
  local tip = {added = {}}
  function tip:GetItem() return "x", link end
  function tip:AddDoubleLine(l, r) table.insert(self.added, {l, r}) end
  local data = {lines = {}}
  for _, t in ipairs(lines or {}) do table.insert(data.lines, {leftText = t}) end
  postCall(tip, data)
  return tip.added
end

local ns = Reset()
local net = AUCTIONATOR_NEUTRAL_HOUSE_PRICENET

local ok, worst = ns.PriceNetCheck(net)
check(ok and worst < 1e-5, "the Lua forward pass gives torch's outputs on the fixture's test vectors (worst " .. worst .. ")")
local saved = net.tests[1].out[1]
net.tests[1].out[1] = saved + 0.1
check(not ns.PriceNetCheck(net), "a network whose test vectors disagree fails the check")
net.tests[1].out[1] = saved
check(postCall ~= nil, "hooks item tooltips through TooltipDataProcessor")

local bear = Link(7411, 12731)
local added = Hover(bear)
check(#added == 1 and added[1][1] == "Estimate (NN)", "an unlisted green gets the Estimate line")
check(added[1] and added[1][2]:match("Alliance") and added[1][2]:match("Blackwater"), "the line prices both houses: " .. tostring(added[1] and added[1][2]))

-- the estimate is the network's output on the link's own inputs
local want = ns.PriceNetForward(net,
  {26, 31, math.log(129), math.log(1 + 6), math.log(1 + 22)}, {"2", "INVTYPE_CLOAK", "4:1", "of the Bear"})
local got = ns.Estimate(bear)
check(math.abs(got[1] - math.exp(want[1])) < 1e-6 and math.abs(got[2] - math.exp(want[2])) < 1e-6,
  "features: levels, log sell, log1p stats, quality, slot, class:subclass and the suffix")

check(#Hover(Link(7411, 12719)) == 1, "a suffix the collector lists gets a line too")
check(#Hover(Link(7411)) == 1, "the plain item gets a line")
check(#Hover(bear, {"Infiltrator Cloak of the Bear", "Soulbound"}) == 0, "no line when soulbound")
check(#Hover(Link(200)) == 0, "no line for bind on pickup")
check(#Hover(Link(100)) == 0, "no line below green")
check(#Hover(Link(300)) == 0, "no line for what isn't gear")

ns = Reset()
loaded[7411] = nil
check(#Hover(bear) == 0, "no line while the client hasn't loaded the item")
loaded[7411] = true
check(#Hover(bear) == 1, "the line once it has, not a cached miss")

ns = Reset()
AUCTIONATOR_NEUTRAL_HOUSE_PRICENET = nil
check(#Hover(bear) == 0, "no line without the PriceNet data addon")

ns = Reset()
AUCTIONATOR_NEUTRAL_HOUSE_DATA = nil
check(#Hover(Link(7411, 12719)) == 1, "the line needs no collector data")

-- the fallback hook where TooltipDataProcessor is missing
TooltipDataProcessor = nil
local scripts = {}
GameTooltip = {HookScript = function(_, ev, fn) scripts[ev] = fn end}
ns = {CollectorKey = function(link) local id = Parse(link) return id, id end}
assert(loadfile(dir .. "/PriceNet.lua"))(nil, ns)
assert(loadfile(dir .. "/Estimate.lua"))(nil, ns)
check(scripts.OnTooltipSetItem ~= nil, "falls back to GameTooltip's OnTooltipSetItem")
local tip = {added = {}, NumLines = function() return 0 end, GetName = function() return "GameTooltip" end}
function tip:GetItem() return "x", bear end
function tip:AddDoubleLine(l, r) table.insert(self.added, {l, r}) end
scripts.OnTooltipSetItem(tip)
check(#tip.added == 1, "and adds the line there")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all passed")

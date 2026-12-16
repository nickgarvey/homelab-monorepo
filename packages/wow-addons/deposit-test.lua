-- Unit test of AuctionatorNeutralHouse's deposit columns against a fake
-- C_AuctionHouse and a fake Cancelling-tab mixin, for the flake check
-- (compat-test.lua runs them against Auctionator's own Cancelling tab).
--
--   lua deposit-test.lua <AuctionatorNeutralHouse/Deposits.lua> [missing|no-created-event]

local path, variant = arg[1], arg[2]
local now = 1800000000
function time() return now end
local messages = {}
local eventHandler, moneyHandler
function CreateFrame()
  local event
  return {
    RegisterEvent = function(_, e)
      if variant == "no-created-event" and e ~= "PLAYER_MONEY" then error("unknown event " .. e) end
      event = e
    end,
    SetScript = function(_, _, f)
      if event == "PLAYER_MONEY" then moneyHandler = f else eventHandler = f end
    end,
  }
end
local gold = 1000000
function GetMoney() return gold end
local function spend(c) gold = gold - c; moneyHandler(nil, "PLAYER_MONEY") end
function hooksecurefunc(t, name, hook)
  local orig = t[name]
  t[name] = function(...) local r = {orig(...)}; hook(...); return unpack(r) end
end

-- Bag slot b holds item 1000 + b; deposit is 10c a unit per hour of duration.
local HOURS = {2, 8, 24}
local posted = {}
C_AuctionHouse = {
  PostItem = function() end,
  PostCommodity = function() end,
  CalculateItemDeposit = function(loc, duration, qty) return 10 * qty * HOURS[duration] end,
  CalculateCommodityDeposit = function(_, duration, qty) return 10 * qty * HOURS[duration] end,
}
C_Container = {GetContainerItemInfo = function(bag) return {hyperlink = "item:" .. (1000 + bag)} end}
-- Vendor sell prices; other items' data isn't loaded.
local SELL = {[1003] = 100, [1007] = 0, [1008] = 40, [1010] = 40}
local STACK = {[1010] = 20}
C_Item = {
  GetItemInfoInstant = function(link) return tonumber(link:match("item:(%d+)")) end,
  GetItemInfo = function(id) return "item", nil, nil, nil, nil, nil, nil, STACK[id], nil, nil, SELL[id] end,
}
local npcFaction = "Alliance"
function UnitFactionGroup(unit) if unit == "npc" then return npcFaction end return "Alliance" end
local function loc(bag) return {GetBagAndSlot = function() return bag, 1 end} end

local sortedBy
-- Blizzard's coin string, without the icons.
function GetCoinTextureString(c)
  local g, s, k = math.floor(c / 10000), math.floor(c / 100) % 100, c % 100
  local out = {}
  if g > 0 then out[#out + 1] = g .. "g" end
  if s > 0 then out[#out + 1] = s .. "s" end
  if k > 0 or #out == 0 then out[#out + 1] = k .. "c" end
  return table.concat(out, " ")
end
local BASE_LAYOUT = {{headerText = "Name"}}
AuctionatorCancellingDataProviderMixin = {
  GetTableLayout = function() return BASE_LAYOUT end,
  AppendEntries = function(self, entries) self.results = entries end,
  Sort = function(_, field) sortedBy = field end,
  SetDirty = function() end,
}
if variant == "missing" then C_AuctionHouse.CalculateCommodityDeposit = nil end

Auctionator = {
  Constants = {IsForever = true},
  -- Auctionator's default duration: 24 (8h in Forever).
  Config = {Options = {AUCTION_DURATION = "ad"}, Get = function(o) if o == "ad" then return 24 end end},
  Utilities = {
    StringComparator = function(order, field)
      return function(l, r)
        if order == 1 then return (l[field] or "") < (r[field] or "") end
        return (l[field] or "") > (r[field] or "")
      end
    end,
    Message = function(m) messages[#messages + 1] = m end,
    NumberComparator = function(order, field)
      return function(l, r)
        if order == 1 then return (l[field] or 0) < (r[field] or 0) end
        return (l[field] or 0) > (r[field] or 0)
      end
    end,
  },
}

dofile(path)
local P = AuctionatorCancellingDataProviderMixin

if variant == "missing" then
  assert(P.GetTableLayout(P)[2] == nil, "a disabled addon adds no columns")
  assert(messages[1] and messages[1]:find("not found"), "a disabled addon must say so")
  print("missing ok")
  return
end
assert(#messages == 0, messages[1])

-- Saved variables arrive after the file has run.
AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS = nil

local layout = P:GetTableLayout()
assert(#layout == 2 and layout[2].headerText == "Deposit")
assert(layout[2].cellParameters[1] == "depositText" and layout[2].headerParameters[1] == "depositUnused")
assert(P:GetTableLayout() == layout, "layout cached")

local function row(id, bag, qty, timeLeft)
  return {id = id, itemKey = {itemID = 1000 + bag}, quantity = qty, timeLeft = timeLeft}
end
local function show(rows) P:AppendEntries(rows, true); return rows end

-- Item, 24h: full deposit; 6h in, a quarter used.
C_AuctionHouse.PostItem(loc(1), 3, 1, 0, 500)
now = now + 6 * 3600
local r = show({row(11, 1, 1, 18 * 3600)})[1]
assert(r.depositLost == 240 and r.depositUnused == 180, r.depositLost .. " " .. tostring(r.depositUnused))
assert(r.depositSource == "post" and r.depositText == "1s 80c (75%)", r.depositText)
-- Recorded by ID: later lists need no time match.
r = show({row(11, 1, 1, 999)})[1]
assert(r.depositLost == 240 and r.depositUnused == 180)

-- Commodity, 2h and 8h, posted together: each goes to the auction whose
-- time left fits.
C_AuctionHouse.PostCommodity(loc(2), 1, 5, 7)
C_AuctionHouse.PostCommodity(loc(2), 2, 5, 7)
now = now + 3600
local rows = show({row(22, 2, 5, 7 * 3600), row(21, 2, 5, 3600)})
assert(rows[1].depositLost == 400 and rows[1].depositUnused == 350, "8h: " .. tostring(rows[1].depositUnused))
assert(rows[2].depositLost == 100 and rows[2].depositUnused == 50, "2h: " .. tostring(rows[2].depositUnused))

-- Partly sold: deposit for the units still listed.
r = show({row(22, 2, 2, 7 * 3600)})[1]
assert(r.depositLost == 160 and r.depositUnused == 140, r.depositLost)

-- No recorded post (none, or time left that fits no post): estimated from
-- the vendor sell price, at Auctionator's default 8h when the time left fits.
C_AuctionHouse.PostItem(loc(3), 2, 1, 0, 500)
rows = show({row(31, 3, 1, 3 * 3600), row(99, 9, 1, 3600)})
assert(rows[1].depositLost == 20 and rows[1].depositUnused == 8 and rows[1].depositSource == "estimate",
  "faction 8h estimate: " .. tostring(rows[1].depositLost) .. " " .. tostring(rows[1].depositUnused))
assert(rows[1].depositText == "~8c (38%)", rows[1].depositText)
assert(rows[2].depositLost == nil and rows[2].depositText == nil, "no sell price: blank")
-- At Booty Bay, 20h left: must be 24h, at 300%. Sell price 0: the 1c minimum.
npcFaction = nil
rows = show({row(81, 8, 3, 20 * 3600), row(71, 7, 5, 600)})
assert(rows[1].depositLost == 360 and rows[1].depositUnused == 300, "neutral 24h estimate: " .. tostring(rows[1].depositLost))
assert(rows[2].depositLost == 1 and rows[2].depositSource == "estimate")
-- A commodity there is charged the faction rate: 60% for 24h, and a fifth of
-- the quote (10c x 5 units x 8h) when its post was seen.
r = show({row(101, 10, 5, 20 * 3600)})[1]
assert(r.depositLost == 120, "neutral commodity estimate: " .. tostring(r.depositLost))
C_AuctionHouse.PostCommodity(loc(6), 2, 5, 7)
r = show({row(61, 6, 5, 8 * 3600)})[1]
assert(r.depositLost == 80 and r.depositSource == "post", "neutral commodity post: " .. tostring(r.depositLost))
npcFaction = "Alliance"
-- ... and the pending post still matches its auction later.
r = show({row(32, 3, 1, 8 * 3600)})[1]
assert(r.depositLost == 80 and r.depositUnused == 80 and r.depositSource == "post")

-- Sorting by the unused deposit; others go to Auctionator's Sort.
P.results = {{depositUnused = 5}, {depositUnused = 50}, {}}
P:Sort("depositUnused", 0)
assert(P.results[1].depositUnused == 50 and P.results[3].depositUnused == nil)
P:Sort("price", 0)
assert(sortedBy == "price")

-- Expired posts are dropped.
now = now + 25 * 3600
show({})
local store = AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS
assert(next(store.auctions) == nil and #store.pending == 0, "expired records pruned")

if variant == "no-created-event" then
  assert(eventHandler == nil)
  print("no-created-event ok")
  return
end

-- AUCTION_HOUSE_AUCTION_CREATED ties the post to its ID, skipping a refused
-- older post.
C_AuctionHouse.PostItem(loc(4), 1, 1, 0, 500) -- refused
now = now + 60
C_AuctionHouse.PostItem(loc(5), 3, 2, 0, 500)
eventHandler(nil, "AUCTION_HOUSE_AUCTION_CREATED", 51)
assert(store.auctions[51] and store.auctions[51].itemID == 1005 and #store.pending == 0)
r = show({row(51, 5, 2, 1)})[1]
assert(r.depositLost == 480 and r.depositUnused == 480)

-- The charge watch: a Blackwater commodity post (8h, 5 units: quoted 400c)
-- normally takes a fifth.
local function post() C_AuctionHouse.PostCommodity(loc(6), 2, 5, 7) end
npcFaction = nil
messages = {}
post()
spend(80)
assert(store.charge.fifth.charged == 80 and #messages == 0, "a fifth is expected")
post()
spend(1234) -- a purchase in between isn't a deposit
spend(400)
assert(store.charge.whole.charged == 400 and #messages == 0, "one whole quote is not said yet")
post()
spend(80)
post()
spend(400)
assert(#messages == 0, "a fifth in between starts the count over")
post()
spend(400)
assert(#messages == 1 and messages[1]:find("FULL commodity deposit"), tostring(messages[1]))
post()
spend(400)
assert(#messages == 1, "said once")
npcFaction = "Alliance"
post()
spend(400)
assert(store.charge.wholeInARow == 3, "the faction house isn't watched")

-- The quote lowered to the charge instead (item 1010: 40c x 60% x 5 = 120c).
dofile(path)
npcFaction = nil
messages = {}
local quote = C_AuctionHouse.CalculateCommodityDeposit
C_AuctionHouse.CalculateCommodityDeposit = function() return 120 end
C_AuctionHouse.PostCommodity(loc(10), 3, 5, 7)
spend(120)
assert(#messages == 1 and messages[1]:find("charge itself is unchanged"), tostring(messages[1]))
C_AuctionHouse.CalculateCommodityDeposit = quote

print("all ok")

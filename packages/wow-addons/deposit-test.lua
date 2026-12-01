-- Unit test of AuctionatorNeutralHouse's deposit columns against a fake
-- C_AuctionHouse and a fake Cancelling-tab mixin, for the flake check
-- (compat-test.lua runs them against Auctionator's own Cancelling tab).
--
--   lua deposit-test.lua <AuctionatorNeutralHouse/Deposits.lua> [missing|no-created-event]

local path, variant = arg[1], arg[2]
local now = 1800000000
function time() return now end
local messages = {}
local eventHandler
function CreateFrame()
  return {
    RegisterEvent = function(_, e)
      if variant == "no-created-event" then error("unknown event " .. e) end
    end,
    SetScript = function(_, _, f) eventHandler = f end,
  }
end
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
C_Item = {GetItemInfoInstant = function(link) return tonumber(link:match("item:(%d+)")) end}
local function loc(bag) return {GetBagAndSlot = function() return bag, 1 end} end

local sortedBy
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
  Utilities = {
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
assert(#layout == 3 and layout[2].headerText == "Deposit" and layout[3].headerText == "Unused")
assert(layout[2].cellParameters[1] == "depositLost" and layout[3].headerParameters[1] == "depositUnused")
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

-- Unknown auction, or time left that fits no post: blank.
C_AuctionHouse.PostItem(loc(3), 2, 1, 0, 500)
rows = show({row(31, 3, 1, 3 * 3600), row(99, 9, 1, 3600)})
assert(rows[1].depositLost == nil and rows[2].depositLost == nil)
-- ... and the pending post still matches its auction later.
r = show({row(32, 3, 1, 8 * 3600)})[1]
assert(r.depositLost == 80 and r.depositUnused == 80)

-- Sorting by our fields; others go to Auctionator's Sort.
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

print("all ok")

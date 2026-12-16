-- Unit test of AuctionatorNeutralHouse's cancel advice (Cancel.lua) against
-- fake Cancelling-tab mixins, for the flake check (compat-test.lua runs it
-- against Auctionator's own Cancelling tab).
--
--   lua cancel-test.lua <AuctionatorNeutralHouse/Cancel.lua> [missing]

local path, variant = arg[1], arg[2]
local now = 1800000000
function time() return now end
local messages = {}
function GetCoinTextureString(c)
  local g, s, k = math.floor(c / 10000), math.floor(c / 100) % 100, c % 100
  local out = {}
  if g > 0 then out[#out + 1] = g .. "g" end
  if s > 0 then out[#out + 1] = s .. "s" end
  if k > 0 or #out == 0 then out[#out + 1] = k .. "c" end
  return table.concat(out, " ")
end

local BASE_LAYOUT = {{headerText = "Name"}}
local hideStates = {["Undercut?"] = false, ["Items Ahead"] = false, Name = false}
AUCTIONATOR_L_IS_UNDERCUT, AUCTIONATOR_L_ITEMS_AHEAD = "Undercut?", "Items Ahead"
local sortedBy
local refreshes, queries = 0, 0
AuctionatorCancellingDataProviderMixin = {
  GetTableLayout = function() return BASE_LAYOUT end,
  AppendEntries = function(self, entries) self.results = entries end,
  Sort = function(_, field) sortedBy = field end,
  SetDirty = function() end,
  GetColumnHideStates = function() return hideStates end,
  -- As Auctionator's: a confirmed cancel's id waits until a reload.
  ReceiveEvent = function(self, eventName, id)
    if eventName == "cancel_confirmed" then
      table.insert(self.waitingforCancellation, id)
    end
  end,
  NoQueryRefresh = function() refreshes = refreshes + 1 end,
}

-- A clock, timers, one event frame, and the owned auctions.
local clock, timers, eventFrame = 0, {}, nil
function GetTime() return clock end
C_Timer = {After = function(d, fn) timers[#timers + 1] = {at = clock + d, fn = fn} end}
local function advance(seconds)
  clock = clock + seconds
  local due, rest = {}, {}
  for _, t in ipairs(timers) do
    if t.at <= clock then due[#due + 1] = t else rest[#rest + 1] = t end
  end
  timers = rest
  for _, t in ipairs(due) do t.fn() end
end
function CreateFrame()
  local f = {events = {}}
  function f:RegisterEvent(e) self.events[e] = true end
  function f:SetScript(_, fn) self.onEvent = fn end
  eventFrame = f
  return f
end
local function fire(event, ...)
  assert(eventFrame.events[event], "not registered: " .. event)
  eventFrame.onEvent(eventFrame, event, ...)
end
local owned = {}
C_AuctionHouse = {
  GetNumOwnedAuctions = function() return #owned end,
  GetOwnedAuctionInfo = function(i) return owned[i] end,
}
local populated
AuctionatorCancellingListResultsRowMixin = {
  Populate = function(self, rowData) populated = rowData end,
}
if variant == "missing" then AuctionatorCancellingListResultsRowMixin = nil end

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
  Cancelling = {Events = {CancelConfirmed = "cancel_confirmed"}},
  AH = {QueryOwnedAuctions = function() queries = queries + 1 end},
}

dofile(path)
local P = AuctionatorCancellingDataProviderMixin

if variant == "missing" then
  assert(P.GetTableLayout(P)[2] == nil, "a disabled addon adds no column")
  assert(messages[1] and messages[1]:find("not found"), "a disabled addon must say so")
  print("missing ok")
  return
end
assert(#messages == 0, messages[1])

local layout = P:GetTableLayout()
assert(#layout == 2 and layout[2].headerText == "Cancel?", "Cancel? column added")
assert(layout[2].cellParameters[1] == "nhCancelText" and layout[2].headerParameters[1] == "nhCancelGain")
assert(P:GetTableLayout() == layout, "layout cached")

-- The data addon loads after this file.
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = {
  generated = now - 600,
  items = {},
  cancel = {
    [11] = {item = 250065, action = "reprice", house = 116, price = 1959, gain = 10385, why = "274 units ahead"},
    [12] = {item = 9172, action = "repost", house = 116, price = 22396, gain = 10366, why = "34 units ahead"},
    [13] = {item = 16051, action = "move", house = 110, price = 29400, gain = 0, why = "move to 110"},
    [14] = {item = 250067, action = "stop", house = 0, price = 0, gain = 0, why = "stop listing"},
  },
}

local function show(rows) P:AppendEntries(rows, true); return rows end
local rows = show({{id = 11}, {id = 12}, {id = 13}, {id = 14}, {id = 99}})
assert(rows[1].nhCancelText == "+1g 3s 85c", tostring(rows[1].nhCancelText))
assert(rows[2].nhCancelText == "+1g 3s 66c" and rows[3].nhCancelText == "To Stormwind" and rows[4].nhCancelText == "Stop")
assert(rows[5].nhCancelText == nil and rows[5].nhCancel == nil, "an auction with no advice has no text")
assert(#messages == 1 and messages[1]:find("4 auctions to cancel") and messages[1]:find("2g 7s 51c"), messages[1])
show({{id = 11}, {id = 12}, {id = 13}, {id = 14}})
assert(#messages == 1, "the same count is not said twice")

-- Sorting by the gain; others go to Auctionator's Sort.
P.results = rows
P:Sort("nhCancelGain", 0)
assert(P.results[1].id == 11 and P.results[#P.results].id == 99, "sorts by gain, no advice last")
P:Sort("price", 0)
assert(sortedBy == "price")

-- Rows: a tint on advised rows, none on others or once cancelled.
local function frame()
  local f = {}
  function f:CreateTexture()
    local t = {shown = false}
    function t:SetAllPoints() end
    function t:SetColorTexture(r, g, b, a) self.rgba = {r, g, b, a} end
    function t:SetShown(s) self.shown = s end
    return t
  end
  for k, v in pairs(AuctionatorCancellingListResultsRowMixin) do f[k] = v end
  return f
end
local byID = {}
for _, e in ipairs(rows) do byID[e.id] = e end
local r = frame()
r:Populate(byID[11])
assert(populated == byID[11], "Auctionator's Populate still runs")
assert(r.nhCancelHighlight.shown and r.nhCancelHighlight.rgba[2] == 0.85, "reprice: green")
r:Populate(byID[13])
assert(r.nhCancelHighlight.shown and r.nhCancelHighlight.rgba[1] == 0.25, "move to 110: Stormwind blue")
r:Populate(byID[99])
assert(not r.nhCancelHighlight.shown, "no advice: no tint")
byID[14].cancelled = true
r:Populate(byID[14])
assert(not r.nhCancelHighlight.shown, "cancelled: no tint")
local plain = frame()
plain:Populate(byID[99])
assert(plain.nhCancelHighlight == nil, "no texture made for rows never advised")

-- The undercut-scan columns are hidden once; the user's choice after stays.
AUCTIONATOR_NEUTRAL_HOUSE_CANCEL = nil
local states = P:GetColumnHideStates()
assert(states["Undercut?"] == true and states["Items Ahead"] == true and states.Name == false, "undercut columns hidden")
assert(AUCTIONATOR_NEUTRAL_HOUSE_CANCEL.hidUndercutColumns, "remembered")
states["Undercut?"] = false
assert(P:GetColumnHideStates()["Undercut?"] == false, "shown again by the user: stays shown")

-- Stale advice is not shown.
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE.generated = now - 4 * 3600
rows = show({{id = 11}})
assert(rows[1].nhCancelText == nil, "stale advice hidden")
-- No cancel table (an older advice file): nothing.
AUCTIONATOR_NEUTRAL_HOUSE_ADVICE = {generated = now, items = {}}
rows = show({{id = 11}})
assert(rows[1].nhCancelText == nil)

-- Stuck cancels.
messages = {}
local tab = setmetatable({waitingforCancellation = {}}, {__index = P})
local function confirm(id) tab:ReceiveEvent("cancel_confirmed", id) end
owned = {
  {auctionID = 21, status = 0, itemLink = "[Linen Cloth]"},
  {auctionID = 22, status = 0, itemLink = "[Copper Ore]"},
}

-- Answered: Auctionator's own path, nothing done.
confirm(21)
fire("AUCTION_CANCELED", 21)
advance(5)
assert(#tab.waitingforCancellation == 1 and refreshes == 0 and queries == 0 and #messages == 0, "answered cancel left alone")
tab.waitingforCancellation = {}

-- No answer, an error since the click, still listed: unstuck and said.
confirm(22)
advance(1)
fire("UI_ERROR_MESSAGE", 3, "Auction house is busy")
advance(4)
assert(#tab.waitingforCancellation == 0, "id taken off the waiting list")
assert(refreshes == 1 and queries == 1, "tab redrawn and owned list asked again")
assert(#messages == 0, "said only once the owned list is back")
fire("OWNED_AUCTIONS_UPDATED")
assert(#messages == 1 and messages[1]:find("Copper Ore") and messages[1]:find("Auction house is busy"), messages[1])
advance(5)
assert(#messages == 1, "said once")

-- No answer, gone from the list when it comes back: it went through, nothing said.
confirm(21)
advance(5)
owned = {owned[2]}
fire("OWNED_AUCTIONS_UPDATED")
assert(#messages == 1, "a cancel that went through is not reported")

-- No answer and no owned list: said after another wait, with no error since the click.
confirm(22)
advance(5)
advance(5)
assert(#messages == 2 and messages[2]:find("no answer from the server"), tostring(messages[2]))

-- Clicked again before the wait ends: only the last click's timer acts.
local q = queries
confirm(22)
advance(3)
confirm(22)
advance(2)
assert(queries == q, "first click's timer superseded")
advance(3)
assert(queries == q + 1, "second click's timer acts")
fire("OWNED_AUCTIONS_UPDATED")
assert(#messages == 3 and messages[3]:find("no answer from the server"), tostring(messages[3]))

-- A blocked call is named; one before the click is not.
fire("ADDON_ACTION_BLOCKED", "OtherAddon", "PickupItem")
advance(1)
confirm(22)
advance(5)
fire("OWNED_AUCTIONS_UPDATED")
assert(#messages == 4 and messages[4]:find("no answer from the server"), tostring(messages[4]))
confirm(22)
fire("ADDON_ACTION_BLOCKED", "SomeAddon", "CancelAuction")
advance(5)
fire("OWNED_AUCTIONS_UPDATED")
assert(messages[#messages]:find("SomeAddon blocked CancelAuction%(%)"), messages[#messages])

print("all ok")

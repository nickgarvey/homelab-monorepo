-- Unit test of AuctionatorNeutralHouse's Holdings.lua against a fake game
-- client (bags, bank, mailbox, owned auctions), for the flake check.
--
--   lua holdings-test.lua <AuctionatorNeutralHouse/Holdings.lua> [missing]

local path, variant = arg[1], arg[2]
local now = 1800000000
function time() return now end
local messages, timers, frame = {}, {}, nil
function CreateFrame()
  frame = {events = {}}
  function frame:RegisterEvent(e)
    if variant == "missing" and e == "OWNED_AUCTIONS_UPDATED" then error("unknown event " .. e) end
    self.events[e] = true
  end
  function frame:SetScript(_, f) self.handler = f end
  return frame
end
local function fire(event, ...) frame.handler(frame, event, ...) end
C_Timer = {After = function(_, f) timers[#timers + 1] = f end}
local function runTimers() local t = timers; timers = {}; for _, f in ipairs(t) do f() end end

function UnitName() return "Fug" end
function GetNormalizedRealmName() return "Gur" end
local npcFaction = "Alliance"
function UnitFactionGroup(unit) if unit == "npc" then return npcFaction end return "Alliance" end
local money = 123456
function GetMoney() return money end

local function link(id, name, bonus)
  if bonus then
    return string.format("|cff1eff00|Hitem:%d::::::::30:::1:1:%d::::::|h[%s]|h|r", id, bonus, name)
  end
  return string.format("|cffffffff|Hitem:%d::::::::30::::::::::|h[%s]|h|r", id, name)
end
local LINEN = link(2589, "Linen Cloth")
local WHALE = link(9756, "Nomad Trousers of the Whale", 12719)
local SWORD = link(2488, "Gladius")

-- Classic-era globals: no Enum.BagIndex, no NUM_BANKBAGSLOTS, so the
-- fallbacks (bags 0-4, bank -1 and 5-11) are used.
NUM_BAG_SLOTS = 4
-- bag -> slot -> {link, count, bound}
local containers = {
  [0] = {{LINEN, 20, false}, {LINEN, 7, false}, {SWORD, 1, true}},
  [1] = {[3] = {WHALE, 1, false}},
  [-1] = {{LINEN, 200, false}},
  [6] = {{WHALE, 1, false}, {SWORD, 1, false}},
}
local SLOTS = {[0] = 16, [1] = 6, [-1] = 24, [6] = 4}
local bankOpen = false
C_Item = {GetItemMaxStackSize = function(id) if id == 2589 then return 20 end return 1 end}
C_Container = {
  GetContainerNumSlots = function(bag)
    if (bag == -1 or bag > 4) and not bankOpen then return 0 end
    return SLOTS[bag] or 0
  end,
  GetContainerItemInfo = function(bag, slot)
    local s = containers[bag] and containers[bag][slot]
    if not s then return nil end
    return {hyperlink = s[1], stackCount = s[2], isBound = s[3], itemID = tonumber(s[1]:match("item:(%d+)"))}
  end,
}

-- Mail: letter 1 has 50s and two linen stacks (3 days left), letter 2 is COD
-- 1g with the trousers (1 day left), letter 3 is linen with 5 days left.
local letters = {
  {money = 5000, cod = 0, days = 3.2, items = {{LINEN, 2589, 10}, {LINEN, 2589, 5}}},
  {money = 0, cod = 10000, days = 1.1, items = {{WHALE, 9756, 1}}},
  {money = 0, cod = 0, days = 5, items = {{LINEN, 2589, 1}}, invoice = {"buyer", "Linen Cloth", "Seller", 480}},
}
-- Letter 1's invoice is a sale (the 50s), letter 3's a purchase of its linen.
function GetInboxInvoiceInfo(i)
  if i == 1 then return "seller", "Linen Cloth", "Buyer", 5000 end
  local inv = letters[i].invoice
  if inv then return inv[1], inv[2], inv[3], inv[4], nil, nil, nil, nil, nil, nil, 1 end
end
-- waiting: letters on the server behind a full inbox.
local waiting = 0
function GetInboxNumItems() return #letters, #letters + waiting end
function GetInboxHeaderInfo(i)
  local l = letters[i]
  return nil, nil, "Sender", "Subject", l.money, l.cod, l.days, #l.items > 0
end
function GetInboxItem(i, a)
  local it = letters[i].items[a]
  if it then return "name", it[2], nil, it[3] end
end
function GetInboxItemLink(i, a)
  local it = letters[i].items[a]
  return it and it[1]
end

-- Owned auctions; status 0 active, 1 sold.
local owned = {}
local queries = {}
C_AuctionHouse = {
  QueryOwnedAuctions = function(sorts) queries[#queries + 1] = sorts end,
  GetNumOwnedAuctions = function() return #owned end,
  GetOwnedAuctionInfo = function(i) return owned[i] end,
}

if variant == "missing" then
  C_Container = nil
  GetInboxNumItems = nil
end

Auctionator = {
  Constants = {IsForever = true},
  Utilities = {Message = function(m) messages[#messages + 1] = m end},
}

local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

dofile(path)
-- Saved variables arrive after the file has run.
AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS = nil
local postedAt = now - 3600
AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS = {pending = {}, auctions = {
  [501] = {itemID = 2589, quantity = 20, deposit = 240, duration = 8 * 3600, posted = postedAt},
}}

fire("PLAYER_LOGIN")

if variant == "missing" then
  check(#messages == 1, "one chat line")
  check(messages[1] and messages[1]:find("C_Container") and messages[1]:find("inbox")
    and messages[1]:find("OWNED_AUCTIONS_UPDATED"), "names what is missing: " .. tostring(messages[1]))
  fire("BAG_UPDATE_DELAYED"); runTimers()
  fire("BANKFRAME_OPENED")
  fire("MAIL_INBOX_UPDATE")
  local c = AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Fug-Gur"]
  check(c.gold.copper == 123456, "gold still recorded")
  check(c.bags == nil and c.bank == nil and c.mail == nil, "nothing else")
  check(#messages == 1, "no more chat")
  if failures > 0 then os.exit(1) end
  print("missing ok")
  return
end

check(#messages == 0, "no chat when everything is there: " .. tostring(messages[1]))
local c = AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Fug-Gur"]
check(c ~= nil and c.faction == "Alliance", "character key and faction")
check(c.gold.copper == 123456 and c.gold.updated == now, "gold")

local function find(items, key, bound)
  for _, it in ipairs(items) do
    if it.key == key and it.bound == bound then return it end
  end
end

-- Bags: linen stacks summed, the bound sword apart, the suffixed trousers
-- keyed by bonus id; bank not readable while closed.
check(#c.bags.items == 3, "three bag entries")
local linen = find(c.bags.items, "2589:", false)
check(linen and linen.count == 27 and linen.itemID == 2589 and linen.name == "Linen Cloth", "linen summed")
check(find(c.bags.items, "2488:", true) ~= nil, "bound sword")
local whale = find(c.bags.items, "9756:12719", false)
check(whale and whale.count == 1 and whale.name == "Nomad Trousers of the Whale", "suffix key and name")
check(linen.slots == 2 and linen.stack == 20 and whale.slots == 1 and whale.stack == 1, "slots taken and stack sizes")
check(c.bags.slots == 22 and c.bags.free == 18, "bag slots in all and free: " .. tostring(c.bags.slots) .. "/" .. tostring(c.bags.free))
check(c.bank == nil, "no bank before a visit")

-- Bag changes are debounced: two events, one rescan.
containers[0][4] = {LINEN, 3, false}
now = now + 10
fire("BAG_UPDATE_DELAYED")
fire("BAG_UPDATE_DELAYED")
check(#timers == 1, "one rescan scheduled")
check(c.bags.updated == now - 10, "not yet rescanned")
runTimers()
check(find(c.bags.items, "2589:", false).count == 30 and c.bags.updated == now, "rescanned")

-- Bank: read when opened, again on slot changes and bag updates while open.
bankOpen = true
fire("BANKFRAME_OPENED")
check(c.bank and c.bank.updated == now, "bank read")
check(find(c.bank.items, "2589:", false).count == 200, "bank linen")
check(find(c.bank.items, "9756:12719", false) and find(c.bank.items, "2488:", false), "bank bag 6")
containers[-1][2] = {LINEN, 50, false}
fire("PLAYERBANKSLOTS_CHANGED")
check(find(c.bank.items, "2589:", false).count == 250, "bank slot change")
containers[6][3] = {LINEN, 1, false}
fire("BAG_UPDATE_DELAYED"); runTimers()
check(find(c.bank.items, "2589:", false).count == 251, "bank bag change while open")
fire("BANKFRAME_CLOSED")
bankOpen = false
fire("BAG_UPDATE_DELAYED"); runTimers()
fire("PLAYERBANKSLOTS_CHANGED")
check(find(c.bank.items, "2589:", false).count == 251, "bank kept after closing")

-- Mail.
GetUnitName = function() return "Bankalt Gur" end
fire("MAIL_INBOX_UPDATE")
GetUnitName = nil
local pu = c.mail.purchases
check(#pu == 1 and pu[1].itemID == 2589 and pu[1].count == 1 and pu[1].value == 480 and pu[1].daysLeft == 5
  and pu[1].seller == "Seller" and pu[1].link == LINEN and pu[1].character == "Bankalt Gur",
  "one purchase letter: its item, count, price, days left and the character as Journalator names it")
check(c.mail.money == 5000 and c.mail.cod == 10000 and c.mail.letters == 3 and c.mail.lettersTotal == 3,
  "mail money, COD, letters")
waiting = 4
fire("MAIL_INBOX_UPDATE")
check(c.mail.letters == 3 and c.mail.lettersTotal == 7, "letters waiting behind a full inbox counted in lettersTotal")
waiting = 0
fire("MAIL_INBOX_UPDATE")
local ml = find(c.mail.items, "2589:", false)
check(ml and ml.count == 16 and ml.daysLeft == 3.2 and ml.cod == nil, "mail linen, soonest days left")
local mw = find(c.mail.items, "9756:12719", false)
check(mw and mw.cod == 10000 and mw.daysLeft == 1.1, "COD attachment")
letters = {}
fire("MAIL_INBOX_UPDATE")
check(#c.mail.items == 0 and c.mail.money == 0 and #c.mail.purchases == 0, "emptied inbox")

-- Auctions: faction house, then neutral; each house's list is replaced.
fire("AUCTION_HOUSE_SHOW")
check(#queries == 1 and next(queries[1]) == nil, "owned auctions queried with an empty sort")
owned = {
  {auctionID = 501, itemKey = {itemID = 2589}, itemLink = LINEN, quantity = 20, buyoutAmount = 150,
    bidAmount = nil, status = 0, timeLeftSeconds = 7 * 3600},
  {auctionID = 502, itemKey = {itemID = 9756}, itemLink = WHALE, quantity = 1, buyoutAmount = 30000,
    status = 1, timeLeftSeconds = nil},
}
fire("OWNED_AUCTIONS_UPDATED")
local fa = c.auctions.faction
check(fa and fa.updated == now and #fa.auctions == 2, "faction auctions")
local a = fa.auctions[1]
check(a.id == 501 and a.key == "2589:" and a.quantity == 20 and a.unitBuyout == 150 and a.status == "active"
  and a.timeLeft == 7 * 3600, "active auction")
check(a.deposit == 240 and a.postedQuantity == 20 and a.duration == 8 * 3600 and a.posted == postedAt,
  "deposit from Deposits.lua")
local s = fa.auctions[2]
check(s.status == "sold" and s.key == "9756:12719" and s.deposit == nil, "sold auction, no recorded post")
fire("AUCTION_HOUSE_CLOSED")
owned = {}
fire("OWNED_AUCTIONS_UPDATED")
check(#c.auctions.faction.auctions == 2, "updates after closing are ignored")

npcFaction = nil
now = now + 60
fire("AUCTION_HOUSE_SHOW")
owned = {{auctionID = 601, itemKey = {itemID = 2488}, itemLink = SWORD, quantity = 1, buyoutAmount = 999,
  status = 0, timeLeftSeconds = 100}}
fire("OWNED_AUCTIONS_UPDATED")
check(#c.auctions.neutral.auctions == 1 and c.auctions.neutral.auctions[1].id == 601, "neutral house")
check(#c.auctions.faction.auctions == 2, "faction house kept")
owned = {}
fire("OWNED_AUCTIONS_UPDATED")
check(#c.auctions.neutral.auctions == 0, "sold or cancelled auctions disappear")
fire("AUCTION_HOUSE_CLOSED")

-- An empty sort that errors is retried with Auctionator's sort.
C_AuctionHouse.QueryOwnedAuctions = function(sorts)
  if next(sorts) == nil then error("bad sort") end
  queries[#queries + 1] = sorts
end
fire("AUCTION_HOUSE_SHOW")
check(#queries == 3 and queries[3][1].sortOrder == 1, "fallback sort")
fire("AUCTION_HOUSE_CLOSED")

-- Logout refreshes gold and bags.
money = 99
containers[1] = {}
now = now + 5
fire("PLAYER_LOGOUT")
check(c.gold.copper == 99 and find(c.bags.items, "9756:12719", false) == nil and c.bags.updated == now, "logout")

-- A 0 read at login or logout (the balance not loaded yet) keeps the last
-- gold; a PLAYER_MONEY event of 0 is a real empty purse.
money = 0
fire("PLAYER_LOGOUT")
check(c.gold.copper == 99, "logout read of 0 ignored")
fire("PLAYER_LOGIN")
check(c.gold.copper == 99, "login read of 0 ignored")
fire("PLAYER_MONEY")
check(c.gold.copper == 0, "money event of 0 believed")
-- A stored 0 (saved by an earlier version's logout read) is corrected by
-- the next non-zero read on any event.
money = 99
fire("BAG_UPDATE_DELAYED"); runTimers()
check(c.gold.copper == 99, "bag event corrects a stored 0")

-- A second character is kept apart.
UnitName = function() return "Bankalt" end
dofile(path)
fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Bankalt-Gur"] and AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Fug-Gur"].gold.copper == 99,
  "two characters")

-- A client without isBound or C_Item.IsBound: bound unknown, said once.
C_Container.GetContainerItemInfo = function(bag, slot)
  local s = containers[bag] and containers[bag][slot]
  if s then return {hyperlink = s[1], stackCount = s[2]} end
end
fire("BAG_UPDATE_DELAYED"); runTimers()
fire("BAG_UPDATE_DELAYED"); runTimers()
check(find(AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Bankalt-Gur"].bags.items, "2589:", nil) ~= nil, "bound unknown")
check(#messages == 1 and messages[1]:find("soulbound"), "said once: " .. tostring(messages[1]))

-- A realm not known yet ("" early in loading) saves under "Name-"; once
-- the realm is known that snapshot moves to "Name-Realm".
UnitName = function() return "Early" end
GetNormalizedRealmName = function() return "" end
GetRealmName = function() return "" end
dofile(path)
fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Early-"] and AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Early-"].gold.copper == 99,
  "realm unknown")
GetNormalizedRealmName = function() return "Gur" end
fire("PLAYER_MONEY")
check(AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Early-"] == nil and AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Early-Gur"]
  and AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Early-Gur"].gold.copper == 99, "realm known later")
GetNormalizedRealmName = function() return nil end
GetRealmName = function() return "Gur Realm" end
UnitName = function() return "Late" end
dofile(path)
fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Late-GurRealm"], "GetRealmName fallback")

-- WoW Forever: no realm, a region-wide unique name from GetUnitName. An
-- earlier "Name-" snapshot moves to it.
UnitName = function() return "Uniq" end
GetNormalizedRealmName = function() return "" end
GetRealmName = function() return "" end
AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Uniq-"] = {gold = {copper = 7}}
GetUnitName = function() return "Uniq Gur" end
dofile(path)
fire("PLAYER_LOGIN")
check(AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Uniq-"] == nil and AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Uniq-Gur"]
  and AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS["Uniq-Gur"].gold.copper == 99, "unique name")

if failures > 0 then
  print(failures .. " failed")
  os.exit(1)
end
print("all ok")

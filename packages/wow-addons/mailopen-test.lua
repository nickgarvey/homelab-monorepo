-- Unit test of AuctionatorNeutralHouse's MailOpen.lua against a fake inbox,
-- for the flake check.
--
--   lua mailopen-test.lua <AuctionatorNeutralHouse/MailOpen.lua>

local path = arg[1]
local failures = 0
local function check(cond, what)
  print((cond and "ok    " or "FAIL  ") .. what)
  if not cond then failures = failures + 1 end
end

local ns, handler, timers, frames, messages, inbox, money, freeSlots, map, taken, stuck

-- Advice: 1 lists on Stormwind, 2 on Booty Bay, 3 is held, 4 stopped; 5 has
-- advice for suffix 7 only (on Stormwind); others have none.
local ADVICE = {
  [1] = {action = "list", house = 110},
  [2] = {action = "list", house = 116},
  [3] = {action = "hold"},
  [4] = {action = "stop"},
}

local function Frame(name)
  local f = {name = name, scripts = {}, shown = true}
  function f:SetSize() end
  function f:SetPoint(...) self.point = {...} end
  function f:SetText(t) self.text = t end
  function f:SetScript(k, fn) self.scripts[k] = fn end
  function f:RegisterEvent() end
  function f:IsShown() return self.shown end
  if name then frames[name] = f end
  return f
end

-- A letter: {sender, subject, money, cod, invoice, items = {link, ...}}.
local function Letter(t)
  t.money, t.cod, t.items = t.money or 0, t.cod or 0, t.items or {}
  return t
end

local function Reset()
  ns, timers, frames, messages, taken, stuck = {}, {}, {}, {}, {}, false
  money, freeSlots, map = 1000, 10, 1453
  inbox = {}
  Auctionator = {Constants = {IsForever = true}, Utilities = {Message = function(m) table.insert(messages, m) end}}
  AUCTION_EXPIRED_MAIL_SUBJECT = "Auction expired: %s"
  AUCTION_REMOVED_MAIL_SUBJECT = "Auction cancelled: %s"
  C_Map = {GetBestMapForUnit = function() return map end}
  C_Item = {GetItemInfoInstant = function(link) return tonumber(link:match("item:(%d+)")) end}
  C_Timer = {After = function(_, fn) table.insert(timers, fn) end}
  C_Container = {GetContainerNumFreeSlots = function(bag) return bag == 0 and freeSlots or 0, 0 end}
  function CreateFrame(_, name)
    local f = Frame(name)
    if not name then
      f.SetScript = function(self, k, fn) if k == "OnEvent" then handler = fn end end
    end
    return f
  end
  InboxFrame = Frame("InboxFrame")
  MailItem1 = Frame("MailItem1")
  MailFrame = Frame("MailFrame")
  GameTooltip = {SetOwner = function() end, AddLine = function() end, Show = function() end, Hide = function() end}
  function GetMoney() return money end
  function GetMoneyString(c) return c .. "c" end
  function CheckInbox() end
  function GetInboxNumItems() return #inbox end
  function GetInboxHeaderInfo(i)
    local l = inbox[i]
    return nil, nil, l.sender, l.subject, l.money, l.cod, 30, #l.items > 0 and #l.items or nil
  end
  function GetInboxInvoiceInfo(i) return inbox[i].invoice end
  function GetInboxItemLink(i, a) return inbox[i].items[a] end
  -- Taking empties the attachment; an auction letter left empty is deleted.
  local function Tidy(i)
    local l = inbox[i]
    if l.money == 0 and #l.items == 0 and l.sender == "Auction House" then table.remove(inbox, i) end
  end
  function TakeInboxMoney(i)
    if stuck then return end
    table.insert(taken, "money " .. inbox[i].money)
    money = money + inbox[i].money
    inbox[i].money = 0
    Tidy(i)
  end
  function TakeInboxItem(i, a)
    if stuck then return end
    table.insert(taken, inbox[i].items[a])
    table.remove(inbox[i].items, a)
    freeSlots = freeSlots - 1
    Tidy(i)
  end
  ns.SuffixOf = function(link) return tonumber(link:match(":s(%d+)")) or 0 end
  ns.AdviceEntry = function(id, suffix)
    if id == 5 then return suffix == 7 and {action = "list", house = 110} or nil end
    return ADVICE[id]
  end
  assert(loadfile(path))("AuctionatorNeutralHouse", ns)
  handler(nil, "MAIL_SHOW")
end

local function Run()
  frames.AuctionatorNeutralHouseMailOpen.scripts.OnClick()
  for _ = 1, 100 do
    if #timers == 0 then break end
    local t = timers
    timers = {}
    for _, fn in ipairs(t) do fn() end
  end
end

local function Has(list, x)
  for _, v in ipairs(list) do if v == x then return true end end
  return false
end

-- Stormwind: money, and auction items for Stormwind only.
Reset()
check(frames.AuctionatorNeutralHouseMailOpen.point[2] == MailItem1, "button sits above the first letter")
check(frames.AuctionatorNeutralHouseMailOpen.text == "Open here", "button label")
inbox = {
  Letter{sender = "Auction House", subject = "Auction successful: Tea", money = 500, invoice = "seller"},
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction expired: Gloves", items = {"item:2"}},
  Letter{sender = "Auction House", subject = "Auction won: Elixir", items = {"item:1"}, invoice = "buyer"},
  Letter{sender = "Auction House", subject = "Auction cancelled: Elixir (3)", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction expired: Held", items = {"item:3"}},
  Letter{sender = "Auction House", subject = "Auction expired: Stopped", items = {"item:4"}},
  Letter{sender = "Auction House", subject = "Auction expired: Unknown", items = {"item:9"}},
  Letter{sender = "Fug Gur", subject = "stuff", items = {"item:1"}, money = 300},
  Letter{sender = "Fug Gur", subject = "pay me", items = {"item:1"}, cod = 100},
  Letter{sender = "Auction House", subject = "Auction expired: Kilt", items = {"item:5:s7"}},
  Letter{sender = "Auction House", subject = "Auction expired: Kilt", items = {"item:5:s8"}},
}
Run()
check(money == 1800, "took the sale's and the player's money, not the COD: " .. money)
local items = 0
for _, t in ipairs(taken) do if t:match("^item") then items = items + 1 end end
check(items == 4, "took 4 items: " .. items)
check(Has(taken, "item:5:s7") and not Has(taken, "item:5:s8"), "gear by its exact suffix")
check(not Has(taken, "item:2") and not Has(taken, "item:3") and not Has(taken, "item:4") and not Has(taken, "item:9"),
  "left Booty Bay's, held, stopped and unknown items")
check(#inbox == 7, "7 letters stay: " .. #inbox)
check(inbox[#inbox].items[1] == "item:5:s8", "the other suffix stays")
check(messages[#messages]:match("opened 800c, 4 items %(Stormwind%); the rest stays"), "summary: " .. tostring(messages[#messages]))
check(frames.AuctionatorNeutralHouseMailOpen.text == "Open here", "label back after the run")

-- Booty Bay takes Booty Bay's.
Reset()
map = 1434
inbox = {
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction expired: Gloves", items = {"item:2"}},
}
Run()
check(#taken == 1 and taken[1] == "item:2", "Booty Bay: only its own item")

-- Elsewhere: money only.
Reset()
map = 1429
inbox = {
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction successful: Tea", money = 50, invoice = "seller"},
}
Run()
check(#taken == 1 and taken[1] == "money 50", "no house here: money only")
check(messages[#messages]:match("money only"), "summary says money only")

-- Full bags: stop, but still take money.
Reset()
freeSlots = 1
inbox = {
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction successful: Tea", money = 50, invoice = "seller"},
}
Run()
check(#taken == 2 and money == 1050, "one item and the money with one free slot")
check(messages[#messages]:match("bags full"), "summary: bags full")

-- A take that never happens: give up, don't loop.
Reset()
stuck = true
inbox = {Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}}}
Run()
check(messages[#messages] and messages[#messages]:match("won't open"), "stuck letter: gives up")
check(#timers == 0, "no timer left after giving up")

-- A second click stops; closing the mailbox stops.
Reset()
inbox = {
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
  Letter{sender = "Auction House", subject = "Auction expired: Elixir", items = {"item:1"}},
}
frames.AuctionatorNeutralHouseMailOpen.scripts.OnClick()
check(frames.AuctionatorNeutralHouseMailOpen.text == "Stop", "label Stop while running")
frames.AuctionatorNeutralHouseMailOpen.scripts.OnClick()
timers[1]()
check(#taken == 1 and messages[#messages]:match("stopped"), "second click stops after one take")
frames.AuctionatorNeutralHouseMailOpen.scripts.OnClick()
handler(nil, "MAIL_CLOSED")
check(messages[#messages]:match("the mailbox closed"), "closing stops")

if failures > 0 then
  print(failures .. " failure(s)")
  os.exit(1)
end

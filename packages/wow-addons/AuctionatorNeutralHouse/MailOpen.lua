-- MailOpen: an "Open here" button on the mailbox, above the letters (the
-- game's "Open All" stays as it is), that opens only what belongs at the auction
-- house where the mailbox is:
-- - money: sales, refunds and gold sent (a COD letter is never paid);
-- - auction mail (expired, cancelled or won) whose item the advice
--   (Advice.lua: the advice, the newest bargain list, the buy list) lists on
--   this mailbox's house.
-- Everything else stays in the mailbox: items for the other house, items to
-- hold or stop, items the advice doesn't know, and letters from players.
--
-- The house is the mailbox's city: Stormwind, Ironforge or Darnassus is 110,
-- Stranglethorn Vale (Booty Bay) 116; anywhere else only money is taken.
-- One attachment or money is taken at a time, then the inbox is read again
-- (indices shift as emptied letters are deleted), as the game's own Open All
-- does; it stops when nothing is left to take, when the bags are full, or
-- on a second click. The game deletes emptied auction letters itself, so
-- Journalator logs them as with Open All.

local _, ns = ...
ns = ns or {}

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local HOUSE_BY_MAP = {
  [1453] = 110, -- Stormwind City
  [1455] = 110, -- Ironforge
  [1457] = 110, -- Darnassus
  [1434] = 116, -- Stranglethorn Vale: the Booty Bay mailbox
}
local HOUSE_NAMES = {[110] = "Stormwind", [116] = "Booty Bay"}
-- Seconds between takes (the game's Open All waits about as long), and how
-- many times one take may be tried before giving up on it.
local STEP_DELAY = 0.3
local MAX_TRIES = 8
local ATTACHMENTS = ATTACHMENTS_MAX_RECEIVE or 16

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

-- The house of the mailbox the player stands at, or nil.
local function HouseHere()
  local map = C_Map and C_Map.GetBestMapForUnit and C_Map.GetBestMapForUnit("player")
  return map and HOUSE_BY_MAP[map]
end

-- A Lua pattern for a mail subject format such as "Auction expired: %s".
local function SubjectPattern(format)
  if type(format) ~= "string" then
    return nil
  end
  local p = format:gsub("([%(%)%.%%%+%-%*%?%[%]%^%$])", "%%%1"):gsub("%%%%s", ".+")
  return "^" .. p .. "$"
end
local RETURNED = {SubjectPattern(AUCTION_EXPIRED_MAIL_SUBJECT), SubjectPattern(AUCTION_REMOVED_MAIL_SUBJECT)}

-- Whether letter i is an auction house letter carrying items: a won auction
-- (a buyer's invoice), or an expired or cancelled one (by its subject).
local function AuctionItems(i, subject)
  if type(GetInboxInvoiceInfo) == "function" and GetInboxInvoiceInfo(i) == "buyer" then
    return true
  end
  for _, p in ipairs(RETURNED) do
    if type(subject) == "string" and subject:match(p) then
      return true
    end
  end
  return false
end

-- What to take from letter i at house: {money = bool, items = {attachment
-- indices}}, or nil for nothing.
local function Wanted(i, house)
  local _, _, _, subject, money, cod, _, hasItem = GetInboxHeaderInfo(i)
  if (cod or 0) > 0 then
    return nil
  end
  local take = {money = (money or 0) > 0, items = {}}
  if hasItem and house and ns.AdviceEntry and AuctionItems(i, subject) then
    for a = 1, ATTACHMENTS do
      local link = GetInboxItemLink(i, a)
      if link then
        local id = C_Item.GetItemInfoInstant(link)
        local entry = ns.AdviceEntry(id, ns.SuffixOf and ns.SuffixOf(link))
        if entry and entry.action == "list" and entry.house == house then
          table.insert(take.items, a)
        end
      end
    end
  end
  if take.money or #take.items > 0 then
    return take
  end
  return nil
end
ns.MailWanted = Wanted -- for the test

-- Free slots in the bags that take any item (not profession bags).
local function FreeSlots()
  local free = 0
  local get = (C_Container and C_Container.GetContainerNumFreeSlots) or GetContainerNumFreeSlots
  for bag = 0, NUM_BAG_SLOTS or 4 do
    local n, family = get(bag)
    if (family or 0) == 0 then
      free = free + (n or 0)
    end
  end
  return free
end

local button
local run -- {house, money (copper at the start), items, pending, tries, heldItems, heldMoney} while running

local function SetLabel()
  if button then
    button:SetText(run and "Stop" or "Open here")
  end
end

-- Ends a run and says what it took and why it stopped.
local function Stop(why)
  if run == nil then
    return
  end
  local gold = GetMoney() - run.money
  local parts = {}
  if gold > 0 then
    table.insert(parts, GetMoneyString(gold, true))
  end
  if run.items > 0 then
    table.insert(parts, run.items .. (run.items == 1 and " item" or " items"))
  end
  local where = HOUSE_NAMES[run.house] or "no auction house here, money only"
  Message(string.format("opened %s (%s); %s", #parts > 0 and table.concat(parts, ", ") or "nothing", where, why))
  run = nil
  SetLabel()
end

-- What the inbox holds: attachments and money in all. A take worked when it
-- went down (a letter sliding into the same index looks like the last one).
local function Contents()
  local items, copper = 0, 0
  for i = 1, GetInboxNumItems() or 0 do
    local _, _, _, _, m, _, _, n = GetInboxHeaderInfo(i)
    items, copper = items + (n or 0), copper + (m or 0)
  end
  return items, copper
end

local function Step()
  if run == nil then
    return
  end
  if not (MailFrame and MailFrame:IsShown()) then
    Stop("the mailbox closed")
    return
  end
  local items, copper = Contents()
  if run.pending then
    if items < run.heldItems or copper < run.heldMoney then
      if run.pending == "item" then
        run.items = run.items + 1
      end
      run.tries = 0
    elseif run.tries >= MAX_TRIES then
      Stop("a letter won't open")
      return
    end
  end
  run.heldItems, run.heldMoney = items, copper
  local blocked = false
  for i = 1, GetInboxNumItems() or 0 do
    local take = Wanted(i, run.house)
    if take and not take.money and FreeSlots() == 0 then
      blocked = true
    elseif take then
      run.tries = run.tries + 1
      if take.money then
        run.pending = "money"
        TakeInboxMoney(i)
      else
        run.pending = "item"
        TakeInboxItem(i, take.items[1])
      end
      C_Timer.After(STEP_DELAY, Step)
      return
    end
  end
  Stop(blocked and "bags full" or "the rest stays")
end

local function Start()
  if type(CheckInbox) == "function" then
    CheckInbox()
  end
  run = {house = HouseHere(), money = GetMoney(), items = 0, tries = 0}
  SetLabel()
  Step()
end

local function ShowTip(self)
  local house = HouseHere()
  GameTooltip:SetOwner(self, "ANCHOR_RIGHT")
  GameTooltip:AddLine("Open here")
  if house then
    GameTooltip:AddLine("Takes the money, and expired, cancelled or won auctions the advice lists on "
      .. HOUSE_NAMES[house] .. ". Leaves the rest.", 1, 1, 1, true)
  else
    GameTooltip:AddLine("No auction house here: takes the money only.", 1, 1, 1, true)
  end
  GameTooltip:Show()
end

local function MakeButton()
  if button or not InboxFrame then
    return
  end
  button = CreateFrame("Button", "AuctionatorNeutralHouseMailOpen", InboxFrame, "UIPanelButtonTemplate")
  button:SetSize(96, 22)
  -- In the empty band above the first letter, at its right: the bottom row
  -- (Prev, Open All, Next) has no room.
  if MailItem1 then
    button:SetPoint("BOTTOMRIGHT", MailItem1, "TOPRIGHT", 0, 12)
  else
    button:SetPoint("TOPRIGHT", InboxFrame, "TOPRIGHT", -40, -48)
  end
  button:SetScript("OnClick", function()
    if run then
      Stop("stopped")
    else
      Start()
    end
  end)
  button:SetScript("OnEnter", ShowTip)
  button:SetScript("OnLeave", function() GameTooltip:Hide() end)
  SetLabel()
end

local events = CreateFrame("Frame")
events:RegisterEvent("MAIL_SHOW")
events:RegisterEvent("MAIL_CLOSED")
events:SetScript("OnEvent", function(_, event)
  if event == "MAIL_SHOW" then
    MakeButton()
  else
    Stop("the mailbox closed")
  end
end)

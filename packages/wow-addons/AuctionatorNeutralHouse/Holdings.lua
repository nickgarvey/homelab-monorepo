-- AuctionatorNeutralHouse holdings: a snapshot of what each character owns
-- (gold, bags, bank, mailbox, auctions on both houses) in
-- AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS (account-wide), read by
-- `nix run .#wow-addons -- holdings`.
--
--   [character "Name-Realm"] = {
--     faction  = "Alliance",
--     gold     = {copper, updated},
--     bags     = {updated, items, slots, free}: backpack and equipped bags
--                                   (slots in all, and free); refreshed at
--                                   login, after bag changes (debounced) and
--                                   at logout
--     bank     = {updated, items},  bank and bank bags, refreshed while the bank
--                                   is open; kept from the last visit otherwise
--     mail     = {updated, money, cod, letters, items, purchases}: inbox
--                                   money and COD totals, letter count, and
--                                   attachments (items also carry daysLeft,
--                                   the soonest of their letters, and cod, the
--                                   COD of the letters they are in); kept from
--                                   the last visit otherwise. purchases is one
--                                   entry per auction house purchase letter
--                                   still in the inbox: {character (as
--                                   Journalator names it, GetUnitName),
--                                   itemID, link, name, count, value (copper
--                                   paid for the letter's units), seller,
--                                   daysLeft}. Journalator logs a purchase
--                                   only when its item is taken, so `journalator
--                                   ledger` counts these as buys until then.
--     auctions = {faction = {updated, auctions}, neutral = {updated, auctions}}:
--                each house's owned auctions as of the last OWNED_AUCTIONS_UPDATED
--                there, replaced whole on each update. An auction is {id,
--                itemID, key, name, link, quantity, unitBuyout, unitBid,
--                status ("active" or "sold"), timeLeft (seconds)}, plus
--                deposit (copper, for the whole post), postedQuantity, duration
--                (seconds) and posted (epoch) when Deposits.lua recorded the
--                post in AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS. unitBuyout and
--                unitBid are the owned-auction info's buyoutAmount and
--                bidAmount, which Auctionator's Cancelling tab treats as per
--                unit.
--   }
--
-- An item is {itemID, key, name, link, count, bound}, and in bags and bank
-- also slots (how many it takes) and stack (how many fit in one, nil when the
-- client can't say): key is
-- "<itemID>:<bonus ids, comma-separated>" as in ItemData.lua, and bound says
-- it is soulbound (nil when the client can't tell). Identical keys are summed
-- per location, bound and unbound apart. Every time is epoch seconds.
--
-- Forever runs a Classic-era game on the modern client, so every API is
-- looked up before use; whatever is missing is named in one chat line at
-- login and that part of the snapshot is not recorded.

if not (Auctionator and Auctionator.Constants and Auctionator.Constants.IsForever) then
  return
end

local BAG_DEBOUNCE = 1 -- seconds after the last bag change before a rescan
local STATUS_SOLD = 1  -- Enum.AuctionStatus.Sold

local function Message(text)
  Auctionator.Utilities.Message("Neutral House: " .. text)
end

-- APIs this client lacks, named in one line at login; one found missing later
-- gets its own line, once.
local missing, loggedIn = {}, false
local function Missing(name)
  for _, m in ipairs(missing) do
    if m == name then
      return
    end
  end
  missing[#missing + 1] = name
  if loggedIn then
    Message("holdings: not in this client, so not recorded: " .. name)
  end
end

local function Has(t, ...)
  if type(t) ~= "table" then
    return false
  end
  for i = 1, select("#", ...) do
    if type(t[select(i, ...)]) ~= "function" then
      return false
    end
  end
  return true
end

local canBags = Has(C_Container, "GetContainerNumSlots", "GetContainerItemInfo")
local canMail = type(GetInboxNumItems) == "function" and type(GetInboxHeaderInfo) == "function"
  and type(GetInboxItem) == "function" and type(GetInboxItemLink) == "function"
local canAuctions = Has(C_AuctionHouse, "QueryOwnedAuctions", "GetNumOwnedAuctions", "GetOwnedAuctionInfo")
if not canBags then Missing("C_Container (bags, bank)") end
if not canMail then Missing("inbox functions (mail)") end
if not canAuctions then Missing("C_AuctionHouse owned auctions") end
if type(GetMoney) ~= "function" then Missing("GetMoney") end

-- The same "<itemID>:<bonus ids>" key as ItemData.lua's ParseLink and Key.
-- Fields after "item:": 1 id, 2-8 enchant/gems/suffix/unique, 9 level,
-- 10 spec, 11 modifier mask, 12 context, 13 number of bonus ids, then those.
local function ParseLink(link)
  local body = type(link) == "string" and link:match("item:([%-%d:]*)")
  if not body then
    return nil
  end
  local fields = {}
  for field in (body .. ":"):gmatch("([^:]*):") do
    fields[#fields + 1] = field
  end
  local id = tonumber(fields[1])
  if not id then
    return nil
  end
  local bonuses = {}
  for i = 1, tonumber(fields[13]) or 0 do
    local b = tonumber(fields[13 + i])
    if b then
      bonuses[#bonuses + 1] = b
    end
  end
  return id, id .. ":" .. table.concat(bonuses, ",")
end

local function LinkName(link)
  return type(link) == "string" and link:match("|h%[(.-)%]|h") or nil
end

-- Saved variables load after this file runs, so read the global on each use.
local function Store()
  local store = AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS
  if type(store) ~= "table" then
    store = {}
    AUCTIONATOR_NEUTRAL_HOUSE_HOLDINGS = store
  end
  return store
end

-- The realm, or nil when the client gives none: early in loading
-- GetNormalizedRealmName returns "" rather than nil.
local function Realm()
  local realm = GetNormalizedRealmName and GetNormalizedRealmName()
  if realm == nil or realm == "" then
    realm = GetRealmName and (GetRealmName() or ""):gsub("[%s%-]", "")
  end
  if realm == nil or realm == "" then
    return nil
  end
  return realm
end

-- "Name-Realm", or nil while neither is known. WoW Forever has region-wide
-- unique names and no realm: GetUnitName("player") (what Journalator records)
-- is "Bankalt Gur", which becomes "Bankalt-Gur" as in the WTF folder.
local function FullName()
  local full = GetUnitName and GetUnitName("player")
  if type(full) == "string" and full:find("[%s%-]") then
    return (full:gsub("%s+", "-"))
  end
  local name, realm = UnitName("player")
  if realm == nil or realm == "" then
    realm = Realm()
  end
  if name and realm then
    return name .. "-" .. realm
  end
end

local characterKey
local function Character()
  local store = Store()
  if characterKey == nil then
    characterKey = FullName()
    if characterKey then
      -- A snapshot saved before the full name was known sits under "Name-".
      local early = (UnitName("player") or "?") .. "-"
      if early ~= characterKey then
        if type(store[early]) == "table" and store[characterKey] == nil then
          store[characterKey] = store[early]
        end
        store[early] = nil
      end
    end
  end
  local key = characterKey or ((UnitName("player") or "?") .. "-")
  local c = store[key]
  if type(c) ~= "table" then
    c = {}
    store[key] = c
  end
  c.faction = UnitFactionGroup("player")
  return c
end

-- Sums items into a list, one entry per key and bound state.
local function Aggregator()
  local list, index = {}, {}
  return list, function(link, itemID, count, bound, extra)
    local id, key = ParseLink(link)
    id = id or itemID
    if not id then
      return
    end
    key = key or (id .. ":")
    local slot = key .. "|" .. tostring(bound)
    local entry = index[slot]
    if entry == nil then
      entry = {itemID = id, key = key, name = LinkName(link), link = link, count = 0, bound = bound}
      index[slot] = entry
      list[#list + 1] = entry
    end
    entry.count = entry.count + (count or 1)
    if extra then
      extra(entry)
    end
  end
end

local function SlotBound(info, bag, slot)
  if info.isBound ~= nil then
    return info.isBound and true or false
  end
  if C_Item and C_Item.IsBound and ItemLocation and ItemLocation.CreateFromBagAndSlot then
    local ok, bound = pcall(C_Item.IsBound, ItemLocation:CreateFromBagAndSlot(bag, slot))
    if ok and bound ~= nil then
      return bound and true or false
    end
  end
  Missing("soulbound state of bag items")
  return nil
end

-- How many of an item fit in one slot; nil when the client can't say yet.
local function MaxStack(itemID)
  if not itemID then
    return nil
  end
  if C_Item and C_Item.GetItemMaxStackSize then
    local ok, n = pcall(C_Item.GetItemMaxStackSize, itemID)
    if ok and type(n) == "number" and n > 0 then
      return n
    end
  end
  local info = (C_Item and C_Item.GetItemInfo) or GetItemInfo
  if info then
    local n = select(8, info(itemID))
    if type(n) == "number" and n > 0 then
      return n
    end
  end
  return nil
end

-- The items in the containers, each with the slots it takes and its stack
-- size, and the containers' slots in all and free.
local function ReadContainers(bags)
  local list, add = Aggregator()
  local slots, used = 0, 0
  for _, bag in ipairs(bags) do
    local n = C_Container.GetContainerNumSlots(bag) or 0
    slots = slots + n
    for slot = 1, n do
      local info = C_Container.GetContainerItemInfo(bag, slot)
      if info and (info.hyperlink or info.itemID) then
        used = used + 1
        add(info.hyperlink, info.itemID, info.stackCount, SlotBound(info, bag, slot), function(entry)
          entry.slots = (entry.slots or 0) + 1
          entry.stack = entry.stack or MaxStack(entry.itemID)
        end)
      end
    end
  end
  return {updated = time(), items = list, slots = slots, free = slots - used}
end

local function LastBag()
  return NUM_TOTAL_EQUIPPED_BAG_SLOTS or NUM_BAG_SLOTS or 4
end

local function BagIDs()
  local ids = {}
  for bag = 0, LastBag() do
    ids[#ids + 1] = bag
  end
  return ids
end

-- The bank's containers, from Enum.BagIndex where the client has it.
local function BankIDs()
  local ids = {}
  local e = Enum and Enum.BagIndex
  if e and e.Bank then
    ids[1] = e.Bank
    if e.Reagentbank then
      ids[#ids + 1] = e.Reagentbank
    end
    if e.BankBag_1 then
      for i = 1, 12 do
        local bag = e["BankBag_" .. i]
        if bag == nil then
          break
        end
        ids[#ids + 1] = bag
      end
      return ids
    end
  else
    ids[1] = BANK_CONTAINER or -1
  end
  for bag = LastBag() + 1, LastBag() + (NUM_BANKBAGSLOTS or 7) do
    ids[#ids + 1] = bag
  end
  return ids
end

-- fromMoneyEvent: PLAYER_MONEY reported a change. At login and logout
-- GetMoney can read 0 before the client has the balance (Bankalt Gur, at
-- about 48g, was saved as 0 on 2026-12-04), so a 0 from those reads keeps
-- the last non-zero balance; a PLAYER_MONEY event of 0 is believed.
local function UpdateGold(fromMoneyEvent)
  if type(GetMoney) ~= "function" then
    return
  end
  local c = Character()
  local copper = GetMoney()
  if copper == 0 and not fromMoneyEvent and c.gold and (c.gold.copper or 0) > 0 then
    return
  end
  c.gold = {copper = copper, updated = time()}
end

local function UpdateBags()
  if canBags then
    Character().bags = ReadContainers(BagIDs())
  end
end

local function UpdateBank()
  if canBags then
    Character().bank = ReadContainers(BankIDs())
  end
end

local function UpdateMail()
  if not canMail then
    return
  end
  local list, add = Aggregator()
  local purchases = {}
  local character = GetUnitName and GetUnitName("player")
  -- The inbox shows a limited number of letters; the rest wait on the
  -- server, unread here, until letters are taken. lettersTotal counts both.
  local shown, total = GetInboxNumItems()
  local money, cod, letters = 0, 0, shown or 0
  local maxAttachments = ATTACHMENTS_MAX_RECEIVE or 16
  for i = 1, letters do
    local _, _, _, _, letterMoney, letterCOD, daysLeft, hasItem = GetInboxHeaderInfo(i)
    money = money + (letterMoney or 0)
    cod = cod + (letterCOD or 0)
    if hasItem then
      for a = 1, maxAttachments do
        local _, itemID, _, count = GetInboxItem(i, a)
        if itemID then
          add(GetInboxItemLink(i, a), itemID, count, false, function(entry)
            if daysLeft and (entry.daysLeft == nil or daysLeft < entry.daysLeft) then
              entry.daysLeft = daysLeft
            end
            if letterCOD and letterCOD > 0 then
              entry.cod = (entry.cod or 0) + letterCOD
            end
          end)
        end
      end
      if type(GetInboxInvoiceInfo) == "function" then
        local invoiceType, itemName, seller, value, _, _, _, _, _, _, count = GetInboxInvoiceInfo(i)
        local _, itemID = GetInboxItem(i, 1)
        if invoiceType == "buyer" and itemID and type(value) == "number" then
          table.insert(purchases, {character = character, itemID = itemID, link = GetInboxItemLink(i, 1),
            name = itemName, count = count or 1, value = value, seller = seller, daysLeft = daysLeft})
        end
      end
    end
  end
  Character().mail = {updated = time(), money = money, cod = cod, letters = letters,
    lettersTotal = math.max(total or letters, letters), items = list, purchases = purchases}
end

-- "faction" or "neutral", set while an auctioneer is open.
local house

local function UpdateAuctions()
  if not (canAuctions and house) then
    return
  end
  local deposits = type(AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS) == "table"
    and type(AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS.auctions) == "table"
    and AUCTIONATOR_NEUTRAL_HOUSE_DEPOSITS.auctions or {}
  local list = {}
  for i = 1, C_AuctionHouse.GetNumOwnedAuctions() or 0 do
    local info = C_AuctionHouse.GetOwnedAuctionInfo(i)
    if info then
      local link = info.itemLink
      local id, key = ParseLink(link)
      id = id or (info.itemKey and info.itemKey.itemID)
      local auction = {
        id = info.auctionID, itemID = id, key = key or (id and (id .. ":")), name = LinkName(link), link = link,
        quantity = info.quantity, unitBuyout = info.buyoutAmount, unitBid = info.bidAmount,
        status = info.status == STATUS_SOLD and "sold" or "active", timeLeft = info.timeLeftSeconds,
      }
      local post = info.auctionID ~= nil and deposits[info.auctionID]
      if type(post) == "table" then
        auction.deposit, auction.postedQuantity = post.deposit, post.quantity
        auction.duration, auction.posted = post.duration, post.posted
      end
      list[#list + 1] = auction
    end
  end
  local c = Character()
  if type(c.auctions) ~= "table" then
    c.auctions = {}
  end
  c.auctions[house] = {updated = time(), auctions = list}
end

local function QueryAuctions()
  if not canAuctions then
    return
  end
  if not pcall(C_AuctionHouse.QueryOwnedAuctions, {}) then
    pcall(C_AuctionHouse.QueryOwnedAuctions, {{sortOrder = 1, reverseSort = false}})
  end
end

local bankOpen, bagsPending = false, false
local function OnBagsChanged()
  bagsPending = false
  UpdateBags()
  if bankOpen then
    UpdateBank()
  end
end

local function ScheduleBags()
  if bagsPending then
    return
  end
  if C_Timer and C_Timer.After then
    bagsPending = true
    C_Timer.After(BAG_DEBOUNCE, OnBagsChanged)
  else
    OnBagsChanged()
  end
end

local frame = CreateFrame("Frame")
for _, event in ipairs({
  "PLAYER_LOGIN", "PLAYER_LOGOUT", "PLAYER_MONEY", "BAG_UPDATE_DELAYED",
  "BANKFRAME_OPENED", "BANKFRAME_CLOSED", "PLAYERBANKSLOTS_CHANGED",
  "MAIL_INBOX_UPDATE", "AUCTION_HOUSE_SHOW", "AUCTION_HOUSE_CLOSED", "OWNED_AUCTIONS_UPDATED",
}) do
  -- Registering an event this client doesn't have is an error.
  if not pcall(frame.RegisterEvent, frame, event) then
    Missing(event)
  end
end

frame:SetScript("OnEvent", function(_, event)
  -- Every event re-reads gold: a 0 read at login or logout is ignored once
  -- a balance is known, and any later non-zero read corrects a stored 0.
  if event ~= "PLAYER_MONEY" and event ~= "PLAYER_LOGIN" and event ~= "PLAYER_LOGOUT" then
    UpdateGold()
  end
  if event == "PLAYER_LOGIN" then
    UpdateGold()
    UpdateBags()
    if #missing > 0 then
      Message("holdings: not in this client, so not recorded: " .. table.concat(missing, ", "))
    end
    loggedIn = true
  elseif event == "PLAYER_LOGOUT" then
    UpdateGold()
    UpdateBags()
  elseif event == "PLAYER_MONEY" then
    UpdateGold(true)
  elseif event == "BAG_UPDATE_DELAYED" then
    ScheduleBags()
  elseif event == "BANKFRAME_OPENED" then
    bankOpen = true
    UpdateBank()
  elseif event == "BANKFRAME_CLOSED" then
    bankOpen = false
  elseif event == "PLAYERBANKSLOTS_CHANGED" then
    if bankOpen then
      UpdateBank()
    end
  elseif event == "MAIL_INBOX_UPDATE" then
    UpdateMail()
  elseif event == "AUCTION_HOUSE_SHOW" then
    local npc = UnitFactionGroup("npc")
    house = (npc == "Alliance" or npc == "Horde") and "faction" or "neutral"
    QueryAuctions()
  elseif event == "AUCTION_HOUSE_CLOSED" then
    house = nil
  elseif event == "OWNED_AUCTIONS_UPDATED" then
    UpdateAuctions()
  end
end)
